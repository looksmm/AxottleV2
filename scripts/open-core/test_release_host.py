"""Crash recovery on an ordinary temporary filesystem. No host commands or root access."""
from contextlib import redirect_stdout
import importlib.util
import io
import os
from pathlib import Path
import shutil
import stat
import subprocess
import sys
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import Mock, patch

SOURCE = Path(__file__).with_name("release_host.py")
SPEC = importlib.util.spec_from_file_location("release_host", SOURCE)
host = importlib.util.module_from_spec(SPEC)
with patch.object(sys, "dont_write_bytecode", True):
    SPEC.loader.exec_module(host)

CONFIG = (b"AXOTTLE_DB_URL=postgresql://axottlev2@/panel?host=/run/axottle-test-pg&sslmode=disable\n"
          b"AXOTTLE_HOST=127.0.0.1\nAXOTTLE_PORT=18080\n")
HEALTH = b'{"status":"ok","component":"axottle","native_engine":true}'
FIXTURE_KEY = b"1" * 64 + b"\n"
NONCE = "a" * 16


class PowerLoss(BaseException):
    """Simulate process loss without running the ordinary exception rollback."""


class ReleaseHostTests(unittest.TestCase):
    def intercept(self, obj, name, **kwargs):
        proxy = patch.object(obj, name, **kwargs)
        self.addCleanup(proxy.stop)
        return proxy.start()

    def setUp(self):
        work = tempfile.TemporaryDirectory()
        self.addCleanup(work.cleanup)
        self.work = Path(work.name)
        self.process = self.intercept(host.subprocess, "run", side_effect=self.command)
        self.intercept(host.secrets, "token_hex", return_value=NONCE)
        self.intercept(host.time, "sleep")
        account = SimpleNamespace(pw_uid=os.geteuid(), pw_gid=os.getegid())
        self.intercept(host.pwd, "getpwnam", return_value=account)
        self.intercept(host.os, "chown")
        self.same = self.intercept(Path, "samefile", return_value=True)
        self.intercept(host.Host, "check_runtime")
        quiet = redirect_stdout(io.StringIO())
        quiet.__enter__()
        self.addCleanup(quiet.__exit__, None, None, None)
        self.stage = self.work / "stage"
        self.security = self.stage / "packaging/security"
        self.security.mkdir(parents=True)
        (self.stage / "axottle").write_bytes(b"candidate")
        self.active = host.release_info(SimpleNamespace(sequence=1, commit="1" * 40, arch="amd64"),
                                        self.stage, b"public", b"archive one")
        self.active["core"] = host.digest(b"previous")
        self.target = host.release_info(SimpleNamespace(sequence=2, commit="2" * 40, arch="amd64"),
                                        self.stage, b"public", b"archive two")
        self.fresh()

    def fresh(self):
        self.h = host.Host(Path(tempfile.mkdtemp(dir=self.work)))
        self.h.config.mkdir(parents=True, mode=0o700)
        host.atomic(self.h.env, CONFIG)
        self.h.dropins.mkdir(parents=True)
        for unit in (host.CORE, *host.TIMERS, "axottle-ssh.service", "axottlev2-guard.service"):
            raw = b"ExecStart=/usr/local/bin/axottle " + unit.encode()
            (self.security / unit).write_bytes(raw)
            (self.h.units / unit).write_bytes(raw.replace(b"/usr/local/bin/axottle ",
                                                         b"/usr/local/lib/axottlev2/axottle "))
        self.h.binary.parent.mkdir(parents=True)
        host.atomic(self.h.binary, b"previous", 0o755)
        self.h.data.mkdir(parents=True, mode=0o700)
        host.atomic(self.h.data / "secret.key", FIXTURE_KEY)
        self.inode = self.h.data.stat().st_ino
        self.backup = self.h.config / ("backup-" + NONCE)
        self.h.save(self.active)
        self.status = HEALTH
        self.rc = 0
        self.started = []
        self.process.reset_mock()

    def command(self, cmd, **kwargs):
        self.assertEqual(kwargs["cwd"], "/")
        self.assertEqual(kwargs["stdin"], subprocess.DEVNULL)
        stdout = b""
        if cmd[0] == "/usr/bin/python3":
            self.assertEqual(cmd[1:], ["-I", self.security / "install_local.py", "--local"])
            self.assertEqual(self.h.read()[1]["phase"], "installing")
            self.assert_lock(kwargs)
            host.atomic(self.h.binary, b"candidate", 0o755)
            return subprocess.CompletedProcess(cmd, self.rc)
        if cmd[0] == "/usr/bin/systemctl":
            if cmd[1] == "show":
                stdout = b"yes" if "--property=PrivateNetwork" in cmd else b"42"
            elif cmd[1] == "start":
                self.assertFalse(self.h.block.exists())
                self.started.append(self.h.binary.read_bytes())
            else:
                self.assertIn(cmd[1], ("is-active", "is-enabled", "daemon-reload", "stop"))
        elif cmd[0] == "/usr/bin/nsenter":
            self.assertEqual(cmd[-1], "http://127.0.0.1:18080/health")
            stdout = self.status
        elif cmd[0] == "/usr/sbin/runuser":
            self.assert_lock(kwargs)
            if cmd[4] == "/usr/bin/createdb":
                self.assertEqual(cmd[2], "postgres")
                self.assertEqual(cmd[-3:], ("--template", "panel", "axottle_upgrade_" + NONCE))
            else:
                self.assertEqual((cmd[2], cmd[4]), ("axottlev2", "/usr/bin/cp"))
                self.assertIn("--no-preserve=ownership", cmd)
                shutil.copy2(self.h.data / "secret.key", cmd[-1] / "secret.key")
        elif cmd[0] == "/usr/bin/sync":
            self.assert_lock(kwargs)
            self.assertEqual(cmd[1], "-f")
            self.assertTrue((cmd[2] / "secret.key").is_file())
        else:
            self.fail(f"unexpected command {cmd[0]}")
        return subprocess.CompletedProcess(cmd, 0, stdout)

    def assert_lock(self, kwargs):
        fd, = kwargs["pass_fds"]
        self.assertEqual(os.fstat(fd).st_ino, self.h.config.stat().st_ino)
        with self.assertRaises(BlockingIOError), self.h.locked():
            self.fail("concurrent installation entered the same configuration directory")

    def update(self):
        self.h.update(self.stage, self.target)

    def interrupted(self, step):
        save, sync = self.h.save, host.sync
        renames = 0

        def journal(active, pending=None):
            if step == "commit" and pending is None and active == self.target:
                raise PowerLoss()
            save(active, pending)
            if pending and step == pending["phase"]:
                raise PowerLoss()

        def flush(directory):
            nonlocal renames
            sync(directory)
            if directory == self.h.data.parent:
                renames += 1
                if step == renames:
                    raise PowerLoss()

        with patch.object(self.h, "save", side_effect=journal), patch.object(host, "sync", side_effect=flush):
            with self.assertRaises(PowerLoss):
                self.update()
        self.h = host.Host(self.h.root)
        active, pending = self.h.read()
        self.assertEqual((active, pending["target"]), (self.active, self.target))
        return pending

    def assert_restored(self):
        self.assertEqual(self.h.read(), (self.active, None))
        self.assertEqual(self.h.binary.read_bytes(), b"previous")
        self.assertEqual(self.h.env.read_bytes(), CONFIG)
        self.assertEqual(self.h.data.stat().st_ino, self.inode)
        self.assertEqual((self.h.data / "secret.key").read_bytes(), FIXTURE_KEY)
        self.assertFalse(self.h.block.exists())

    def test_interrupted_before_between_and_after_directory_renames(self):
        for step in ("preparing", "switching", 1, 2, "starting"):
            with self.subTest(step=step):
                self.fresh()
                pending = self.interrupted(step)
                if step in ("switching", 1, 2, "starting"):
                    self.assertTrue(self.h.block.is_file())
                if step == 1:
                    self.assertFalse(self.h.data.exists())
                if step in (2, "starting"):
                    (self.h.data / "candidate-only").touch()
                self.assertEqual(pending["phase"], "switching" if step in (1, 2) else step)
                with self.assertRaisesRegex(ValueError, "unfinished"):
                    self.update()
                self.h.recover()
                self.assert_restored()
                self.assertFalse((self.h.data / "candidate-only").exists())
                self.assertEqual(self.started[-1], b"previous")
                self.h.recover()
                self.assert_restored()
                self.assertEqual(self.started.count(b"previous"), 1)

    def test_running_candidate_survives_crash_before_commit(self):
        self.interrupted("commit")
        self.assertFalse(self.h.block.exists())
        self.assertEqual(self.h.read()[1]["phase"], "starting")
        (self.h.data / "after-start").write_bytes(b"preserve")
        self.h.recover()
        self.h.recover()
        self.assertEqual(self.h.read(), (self.target, None))
        self.assertEqual(self.started, [b"candidate"])
        self.assertEqual((self.h.data / "after-start").read_bytes(), b"preserve")

    def test_interruption_after_rollback_restart_cannot_confirm_the_wrong_release(self):
        self.interrupted("starting")
        with patch.object(self.h, "save", side_effect=PowerLoss), self.assertRaises(PowerLoss):
            self.h.recover()
        self.assertEqual(self.started, [b"previous"])
        self.assertFalse(self.h.block.exists())
        host.Host(self.h.root).recover()
        self.assert_restored()

    def test_preparing_refuses_unrelated_configuration_or_data(self):
        for resource in ("config", "directory"):
            with self.subTest(resource=resource):
                self.fresh()
                self.interrupted("preparing")
                if resource == "config":
                    host.atomic(self.h.env, CONFIG.replace(b"/panel?", b"/other?"))
                else:
                    self.h.data.rename(self.work / "retained")
                    self.h.data.mkdir()
                    host.atomic(self.h.data / "secret.key", FIXTURE_KEY)
                with self.assertRaises(ValueError):
                    self.h.recover()
                self.assertFalse(self.started)
                self.assertIsNotNone(self.h.read()[1])

    def test_bad_health_during_upgrade_restores_previous_release(self):
        def healthy(release):
            if release == self.target:
                raise ValueError("unhealthy candidate")

        with patch.object(self.h, "healthy", side_effect=healthy), self.assertRaisesRegex(ValueError, "unhealthy"):
            self.update()
        self.assert_restored()
        self.assertEqual(self.started, [b"candidate", b"previous"])

    def test_rate_limited_rollback_waits_once_then_verifies_previous_release(self):
        self.interrupted("switching")
        control = self.h.control
        starts = []

        def limited(*args):
            if args[0] == "start":
                starts.append(self.h.binary.read_bytes())
                if len(starts) == 1:
                    raise subprocess.CalledProcessError(1, args)
            if args == ("show", host.CORE, "--property=Result", "--value"):
                return b"start-limit-hit"
            return control(*args)

        with patch.object(self.h, "control", side_effect=limited):
            self.h.recover()
        host.time.sleep.assert_called_once_with(11)
        self.assertEqual(starts, [b"previous", b"previous"])
        self.assert_restored()

    def test_start_retries_are_bounded_and_only_for_systemd_rate_limit(self):
        failure = subprocess.CalledProcessError(1, ["systemctl", "start"])
        for result, attempts in ((b"exit-code", 1), (b"start-limit-hit", 2)):
            with self.subTest(result=result), patch.object(
                    self.h, "control", side_effect=[failure, result, failure]) as control:
                with self.assertRaises(subprocess.CalledProcessError):
                    self.h.start(self.active)
                self.assertEqual(control.call_count, attempts + 1)
                self.assertEqual(control.call_args_list[1].args,
                                 ("show", host.CORE, "--property=Result", "--value"))

    def test_missing_or_untrusted_installation_key_stops_before_shutdown(self):
        for problem in ("missing", "permissions", "malformed", "symlink"):
            with self.subTest(problem=problem):
                self.fresh()
                secret = self.h.data / "secret.key"
                if problem in ("missing", "symlink"):
                    secret.unlink()
                    if problem == "symlink":
                        secret.symlink_to(self.h.env)
                elif problem == "permissions":
                    secret.chmod(0o644)
                else:
                    secret.write_bytes(b"invalid")
                with patch.object(self.h, "stop") as stop, self.assertRaises((ValueError, OSError)):
                    self.update()
                stop.assert_not_called()
                self.assertEqual(self.h.read(), (self.active, None))
                self.assertFalse(self.h.block.exists())

    def test_copy_with_a_different_key_never_replaces_live_data(self):
        copy = self.h.clone

        def clone(source, socket, new, temp, fd):
            copy(source, socket, new, temp, fd)
            host.atomic(temp / "secret.key", b"2" * 64)

        with patch.object(self.h, "clone", side_effect=clone), self.assertRaisesRegex(ValueError, "copy mismatch"):
            self.update()
        self.assert_restored()
        self.assertEqual(self.started, [b"previous"])
        self.assertFalse(self.h.data.with_name("axottlev2-previous-" + NONCE).exists())

    def test_no_silent_rollback_if_running_candidate_cannot_be_confirmed(self):
        self.interrupted("commit")
        host.atomic(self.h.data / "secret.key", b"2" * 64)
        with self.assertRaisesRegex(ValueError, "candidate state"):
            self.h.recover()
        self.assertEqual(self.h.read()[1]["phase"], "starting")
        self.assertEqual(self.started, [b"candidate"])
        self.assertEqual(self.h.binary.read_bytes(), b"candidate")

    def test_recovery_refuses_changed_backups_or_substituted_data(self):
        for name in ("core.env", "axottle", "data"):
            with self.subTest(name=name):
                self.fresh()
                self.interrupted("starting")
                if name == "data":
                    old = self.h.data.with_name("axottlev2-previous-" + NONCE)
                    old.rename(self.work / "original")
                    old.mkdir()
                else:
                    (self.backup / name).write_bytes(b"corrupt")
                with self.assertRaisesRegex(ValueError, "manual recovery"):
                    self.h.recover()
                self.assertTrue(self.h.block.exists())
                self.assertEqual(self.h.read()[1]["phase"], "starting")
                self.assertFalse(self.started)

    def test_success_and_replay(self):
        self.update()
        self.assertEqual(self.h.read(), (self.target, None))
        self.assertEqual(self.started, [b"candidate"])
        self.assertIn(b"axottle_upgrade_" + NONCE.encode(), self.h.env.read_bytes())
        self.assertEqual((self.backup / "core.env").read_bytes(), CONFIG)
        self.assertEqual((self.backup / "axottle").read_bytes(), b"previous")
        self.assertEqual((self.h.dropins / "90-axottle-update.conf").read_bytes(), host.UNIT_GUARD)
        self.assertEqual(self.h.journal.stat().st_mode & 0o777, 0o600)
        self.assertEqual(self.h.binary.stat().st_mode & 0o777, 0o755)
        with self.assertRaisesRegex(ValueError, "newer"):
            self.update()
        self.h.recover()
        self.assertEqual(self.started, [b"candidate"])

    def test_preflight_guards(self):
        for key, value in (("sequence", 1), ("sequence", 0), ("key", "0" * 64), ("arch", "arm64")):
            with self.subTest(key=key):
                bad = dict(self.target, **{key: value})
                with self.assertRaises(ValueError):
                    self.h.update(self.stage, bad)
        self.h.block.touch()
        with self.assertRaisesRegex(ValueError, "marker"):
            self.update()
        self.assertFalse(self.backup.exists())
        self.process.assert_not_called()

    def test_installer_failure_cannot_be_promoted_on_recovery(self):
        self.h.journal.unlink()
        self.rc = 2
        preflight = Mock()
        self.assertEqual(self.h.first_install(self.stage, self.target, preflight), 2)
        preflight.assert_called_once_with(self.h.root)
        with self.assertRaisesRegex(ValueError, "installer did not confirm"):
            self.h.recover()
        with self.assertRaisesRegex(ValueError, "existing installation"):
            self.h.first_install(self.stage, self.target, preflight)
        self.assertEqual(self.h.read()[1]["phase"], "installing")
        self.assertEqual(self.process.call_count, 1)

    def test_installer_success_is_recoverable_after_unhealthy_start(self):
        self.h.journal.unlink()
        self.status = b'{"status":"ok","component":"axottle","native_engine":false}'
        with self.assertRaisesRegex(ValueError, "health check"):
            self.h.first_install(self.stage, self.target, Mock())
        self.assertEqual(self.h.read()[1]["phase"], "installed")
        self.status = HEALTH
        self.h.recover()
        self.assertEqual(self.h.read(), (self.target, None))

    def test_file_fsync_precedes_replace_and_parent_fsync(self):
        events = []
        fsync, replace = os.fsync, os.replace

        def flush(fd):
            events.append("dir" if stat.S_ISDIR(os.fstat(fd).st_mode) else "file")
            fsync(fd)

        def publish(src, dst):
            events.append("replace")
            replace(src, dst)

        with patch.object(host.os, "fsync", side_effect=flush), patch.object(host.os, "replace", side_effect=publish):
            host.atomic(self.h.journal, b"entry")
        self.assertEqual(events, ["file", "replace", "dir"])

    def test_lost_final_directory_sync_never_rolls_back_a_committed_target(self):
        sync = host.sync

        def fail(directory):
            if directory == self.h.config and self.h.read() == (self.target, None):
                raise OSError("journal sync failed")
            sync(directory)

        with patch.object(host, "sync", side_effect=fail), self.assertRaisesRegex(OSError, "journal sync"):
            self.update()
        self.assertEqual(self.h.read(), (self.target, None))
        self.assertEqual(self.started, [b"candidate"])
        self.h.recover()
        self.assertEqual(self.h.binary.read_bytes(), b"candidate")


if __name__ == "__main__":
    unittest.main()
