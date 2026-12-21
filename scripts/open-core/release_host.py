"""Root-owned release journal for the offline, single-host systemd installer.

A committed release always describes a verified, running Core. During an
upgrade the old database remains intact. Only the clone sees migrations.
"""
from contextlib import contextmanager
import fcntl
import hashlib
import json
import os
from pathlib import Path
import pwd
import re
import secrets
import stat
import subprocess
import tempfile
import time

ENV = {"PATH": "/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL": "C"}
CORE = "axottlev2.service"
TIMERS = ("axottle-ssh.timer", "axottlev2-guard.timer")
BINARY = "usr/local/lib/axottlev2/axottle"
UNIT_GUARD = b"[Unit]\nConditionPathExists=!/etc/axottlev2/switching\n"


def require(condition, reason):
    if not condition:
        raise ValueError(reason)


def digest(data):
    return hashlib.sha256(data).hexdigest()


def trusted(path, private=False):
    info = path.lstat()
    require(stat.S_ISREG(info.st_mode) and info.st_uid == os.geteuid()
            and not info.st_mode & (0o077 if private else 0o022), f"untrusted file: {path}")
    return path.read_bytes()


def sync(directory):
    fd = os.open(directory, os.O_DIRECTORY | os.O_NOFOLLOW)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


def atomic(path, data, mode=0o600):
    with tempfile.NamedTemporaryFile(dir=path.parent, delete=False) as out:
        temp = Path(out.name)
        try:
            out.write(data)
            out.flush()
            os.fchmod(out.fileno(), mode)
            os.fsync(out.fileno())
            os.replace(temp, path)
            sync(path.parent)
        finally:
            temp.unlink(missing_ok=True)


def run(*args, timeout=60, lock=None):
    output = subprocess.run(args, cwd="/", env=ENV, stdin=subprocess.DEVNULL,
                            pass_fds=(lock,) if lock is not None else (),
                            check=True, capture_output=True, timeout=timeout)
    return output.stdout.strip()


def release_info(args, stage, key, archive):
    return dict(sequence=args.sequence, commit=args.commit, arch=args.arch,
                key=digest(key), archive=digest(archive), core=digest((stage / "axottle").read_bytes()))


def valid_release(entry):
    return (type(entry) is dict and entry.keys() == {"sequence", "commit", "arch", "key", "archive", "core"}
            and type(entry["sequence"]) is int and 0 < entry["sequence"] <= 999999
            and entry["arch"] in ("amd64", "arm64")
            and all(type(entry[name]) is str and re.fullmatch("[0-9a-f]{%d}" % size, entry[name])
                    for name, size in (("commit", 40), ("key", 64), ("archive", 64), ("core", 64))))


class Host:
    def __init__(self, root=Path("/")):
        self.root = root
        self.config = root / "etc/axottlev2"
        self.env = self.config / "core.env"
        self.journal = self.config / "release.json"
        self.binary = root / BINARY
        self.data = root / "var/lib/axottlev2-core"
        self.block = self.config / "switching"
        self.units = root / "etc/systemd/system"
        self.dropins = self.units / (CORE + ".d")

    @contextmanager
    def locked(self):
        fd = os.open(self.config, os.O_DIRECTORY | os.O_NOFOLLOW)
        try:
            info = os.fstat(fd)
            require(info.st_uid == os.geteuid() and not info.st_mode & 0o022,
                    "expected a root-controlled /etc/axottlev2")
            fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
            yield fd
        finally:
            os.close(fd)

    def save(self, active, pending=None):
        state = {"active": active, "pending": pending}
        atomic(self.journal, json.dumps(state, sort_keys=True).encode() + b"\n")

    def read(self):
        state = json.loads(trusted(self.journal, private=True))
        require(type(state) is dict and state.keys() == {"active", "pending"}, "invalid release journal")
        active, pending = state["active"], state["pending"]
        require(active is None or valid_release(active), "invalid installed release")
        if pending is None:
            require(active is not None, "missing installed release")
        else:
            require(type(pending) is dict and valid_release(pending.get("target")), "invalid pending release")
            if active is None:
                require(pending.get("phase") in ("installing", "installed"), "invalid initial installation")
            else:
                require(type(pending.get("id")) is str and re.fullmatch(r"[a-f0-9]{16}", pending["id"]) and
                        pending.get("phase") in ("preparing", "switching", "starting") and
                        pending["target"]["sequence"] > active["sequence"], "invalid pending update")
        return active, pending

    def control(self, *args):
        return run("/usr/bin/systemctl", *args, timeout=100)

    def verify_files(self, release):
        require(digest(trusted(self.binary)) == release["core"], "installed Core has changed")

    def healthy(self, release):
        self.verify_files(release)
        env = trusted(self.env, private=True).decode()
        ports = re.findall(r"^AXOTTLE_PORT=(.*)$", env, re.M) or ["8080"]
        require(len(ports) == 1 and ports[0].isdigit() and 0 < int(ports[0]) <= 65535, "invalid AXOTTLE_PORT")
        for unit in (CORE, *TIMERS):
            self.control("is-enabled", "--quiet", unit)
            self.control("is-active", "--quiet", unit)
        pid = self.control("show", CORE, "--property=MainPID", "--value")
        require(pid.isdigit() and int(pid) > 1, "missing Core PID")
        exe = Path("/proc") / pid.decode() / "exe"
        require(exe.samefile(self.binary), "unexpected Core process")
        url = f"http://127.0.0.1:{ports[0]}/health"
        for attempt in range(25):
            try:
                reply = json.loads(run("/usr/bin/nsenter", "--net", "-t", pid.decode(),
                                       "/usr/bin/curl", "-q", "--noproxy", "*", "-fsS", "--max-time", "2",
                                       "--max-filesize", "65536", url, timeout=4))
                if (isinstance(reply, dict) and reply.get("component") == "axottle" and
                        reply.get("status") == "ok" and reply.get("native_engine") is True):
                    break
            except (subprocess.SubprocessError, ValueError):
                pass
            if attempt == 24:
                raise ValueError("Core did not pass its health check")
            time.sleep(0.5)
        require(pid == self.control("show", CORE, "--property=MainPID", "--value")
                and exe.samefile(self.binary), "Core restarted during confirmation")

    def first_install(self, stage, release, preflight):
        with self.locked() as fd:
            require(not os.path.lexists(self.journal), "existing installation or service: release journal")
            preflight(self.root)
            self.save(None, {"target": release, "phase": "installing"})
            result = subprocess.run(["/usr/bin/python3", "-I", stage / "packaging/security/install_local.py",
                                     "--local"], cwd="/", env=ENV, stdin=subprocess.DEVNULL, pass_fds=(fd,))
            if result.returncode:
                return max(1, result.returncode)
            self.save(None, {"target": release, "phase": "installed"})
            self.healthy(release)
            self.save(release)
            return 0

    def isolated(self):
        require(self.control("show", CORE, "--property=PrivateNetwork", "--value") == b"yes",
                "offline update requires a private systemd network")
        require(not self.dropins.is_symlink() and self.dropins.is_dir(), "missing private service settings")
        for unit in (CORE, "axottle-ssh.service", "axottlev2-guard.service"):
            directory = self.units / (unit + ".d")
            directory.mkdir(mode=0o755, exist_ok=True)
            info = directory.lstat()
            require(stat.S_ISDIR(info.st_mode) and info.st_uid == os.geteuid()
                    and not info.st_mode & 0o022, "untrusted systemd settings")
            guard = directory / "90-axottle-update.conf"
            if os.path.lexists(guard):
                require(trusted(guard) == UNIT_GUARD, "unexpected update guard")
            else:
                atomic(guard, UNIT_GUARD, 0o644)
                sync(self.units)
        self.control("daemon-reload")
        require(self.control("show", CORE, "--property=PrivateNetwork", "--value") == b"yes",
                "service lost isolation")

    def key_digest(self, directory):
        fd = os.open(directory, os.O_DIRECTORY | os.O_NOFOLLOW)
        try:
            with os.fdopen(os.open("secret.key", os.O_RDONLY | os.O_NONBLOCK | os.O_NOFOLLOW,
                                   dir_fd=fd), "rb") as stream:
                info = os.fstat(stream.fileno())
                require(stat.S_ISREG(info.st_mode) and not info.st_mode & 0o077 and
                        info.st_uid == pwd.getpwnam("axottlev2").pw_uid, "invalid installation key file")
                key = stream.read(66)
                require(re.fullmatch(b"[a-f0-9]{64}\\n?", key), "invalid installation key")
                return digest(key)
        finally:
            os.close(fd)

    def check_runtime(self, config):
        pid = self.control("show", CORE, "--property=MainPID", "--value")
        require(pid.isdigit() and int(pid) > 1, "missing Core PID")
        environ = (Path("/proc") / pid.decode() / "environ").read_bytes().split(b"\0")
        urls = [v for v in environ if v.startswith(b"AXOTTLE_DB_URL=")]
        require(len(urls) == 1 and urls[0] in config.splitlines() and
                not any(v.startswith((b"AXOTTLE_LOCAL_DB_ENDPOINT=", b"AXOTTLE_SECRET_KEY=")) for v in environ),
                "running database or key settings differ from offline configuration")

    def preflight(self, active, target, stage):
        require(active["key"] == target["key"] and active["arch"] == target["arch"],
                "update key or architecture differs from installed release")
        require(target["sequence"] > active["sequence"], "expected a newer release sequence")
        require(not os.path.lexists(self.block), "unexpected maintenance marker")
        for unit in (CORE, *TIMERS, "axottle-ssh.service", "axottlev2-guard.service"):
            expected = (stage / "packaging/security" / unit).read_bytes().replace(
                b"/usr/local/bin/axottle ", b"/usr/local/lib/axottlev2/axottle ")
            require(trusted(self.units / unit) == expected, "changes to service definitions require manual review")
        self.healthy(active)
        self.isolated()
        config = trusted(self.env, private=True)
        self.check_runtime(config)
        urls = re.findall(rb"^AXOTTLE_DB_URL=(.*)$", config, re.M)
        # Allow only the peer-authenticated, socket-only lab configuration.
        match = re.fullmatch(rb"postgresql://axottlev2@/([a-z][a-z0-9_]{0,62})\?host=(/run/[a-zA-Z0-9_/-]+)&sslmode=disable",
                             urls[0] if len(urls) == 1 else b"")
        require(match and not re.search(rb"^(?:PG\w+|AXOTTLE_(?:LOCAL_DB_ENDPOINT|DATA_DIR|SECRET_KEY))=", config, re.M),
                "expected dedicated local PostgreSQL socket and axottlev2 database role")
        source, socket = (value.decode() for value in match.groups())
        require(source not in ("postgres", "template0", "template1"), "dedicated database required")
        return config, source, socket

    def stop(self):
        self.control("stop", *TIMERS)
        self.control("stop", CORE, "axottle-ssh.service", "axottlev2-guard.service")

    def start(self, release):
        self.block.unlink(missing_ok=True)
        sync(self.config)
        try:
            self.control("start", CORE, *TIMERS)
        except subprocess.CalledProcessError:
            # A failed upgrade and a quick rollback share the Core start
            # counter. Respect systemd's rate limit and retry only once.
            if self.control("show", CORE, "--property=Result", "--value") != b"start-limit-hit":
                raise
            time.sleep(11)
            self.control("start", CORE, *TIMERS)
        self.healthy(release)

    def clone(self, source, socket, new, temp, fd):
        # No shell, SQL interpolation or destructive database operations.
        run("/usr/sbin/runuser", "-u", "postgres", "--", "/usr/bin/createdb",
            "--no-password", "--host", socket, "--owner=axottlev2", "--template", source, new,
            timeout=600, lock=fd)
        user = pwd.getpwnam("axottlev2")
        require(user.pw_uid != 0 and self.data.lstat().st_uid == user.pw_uid, "unexpected data owner")
        temp.mkdir(mode=0o700)
        os.chown(temp, user.pw_uid, user.pw_gid)
        # Files under the service account's control are copied only as that account.
        run("/usr/sbin/runuser", "-u", "axottlev2", "--", "/usr/bin/cp", "-a",
            "--no-preserve=ownership", "--", str(self.data) + "/.", temp, timeout=600, lock=fd)
        run("/usr/bin/sync", "-f", temp, timeout=120, lock=fd)

    def update(self, stage, target):
        with self.locked() as fd:
            active, pending = self.read()
            require(not pending, "unfinished operation, use recover-set")
            config, source, socket = self.preflight(active, target, stage)
            nonce = secrets.token_hex(8)
            new = "axottle_upgrade_" + nonce
            new_config = re.sub(rb"^AXOTTLE_DB_URL=postgresql://axottlev2@/" + source.encode() + rb"\?host=",
                                b"AXOTTLE_DB_URL=postgresql://axottlev2@/" + new.encode() + b"?host=", config, flags=re.M)
            require(config != new_config, "missing database setting")
            info = self.data.lstat()
            require(stat.S_ISDIR(info.st_mode), "unexpected data directory")
            backup = self.config / ("backup-" + nonce)
            backup.mkdir(mode=0o700)
            atomic(backup / "core.env", config)
            atomic(backup / "axottle", trusted(self.binary))
            require(digest(trusted(backup / "axottle", True)) == active["core"], "backup does not match Core")
            pending = dict(phase="preparing", id=nonce, target=target, config=digest(config),
                           secret=self.key_digest(self.data), next_config=digest(new_config),
                           original=[info.st_dev, info.st_ino])
            self.save(active, pending)
            try:
                atomic(self.block, b"maintenance\n")
                self.stop()
                temp = self.data.with_name("axottlev2-stage-" + nonce)
                self.clone(source, socket, new, temp, fd)
                require(trusted(self.env, True) == config, "configuration changed during update")
                require(self.key_digest(temp) == pending["secret"], "installation key copy mismatch")
                copied = temp.lstat()
                pending["next_data"] = [copied.st_dev, copied.st_ino]
                pending["phase"] = "switching"
                self.save(active, pending)
                self.data.rename(self.data.with_name("axottlev2-previous-" + nonce))
                sync(self.data.parent)
                temp.rename(self.data)
                sync(self.data.parent)
                atomic(self.env, new_config)
                atomic(self.binary, (stage / "axottle").read_bytes(), 0o755)
                pending["phase"] = "starting"
                self.save(active, pending)
                self.start(target)
                self.confirm_candidate(pending)
                self.save(target)
            except Exception:
                # A failed directory fsync can follow a successful rename.
                # Reread the durable decision before attempting a rollback.
                previous, unfinished = self.read()
                if unfinished:
                    self.rollback(previous, unfinished)
                raise
            print(f"Committed sequence={target['sequence']} backup={backup} previous_db={source}")

    def confirm_candidate(self, pending):
        info = self.data.lstat()
        config = trusted(self.env, True)
        require(pending["next_data"] == [info.st_dev, info.st_ino] and digest(config) == pending["next_config"]
                and self.key_digest(self.data) == pending["secret"], "candidate state changed")
        self.check_runtime(config)

    def rollback(self, active, pending):
        nonce = pending["id"]
        self.isolated()
        atomic(self.block, b"maintenance\n")
        self.stop()
        if pending["phase"] != "preparing":
            backup = self.config / ("backup-" + nonce)
            binary = trusted(backup / "axottle", True)
            config = trusted(backup / "core.env", True)
            require(digest(binary) == active["core"] and digest(config) == pending["config"],
                    "backup changed, manual recovery required")
            old = self.data.with_name("axottlev2-previous-" + nonce)
            original = old if os.path.lexists(old) else self.data
            info = original.lstat()
            require([info.st_dev, info.st_ino] == pending["original"] and stat.S_ISDIR(info.st_mode),
                    "original data unavailable, manual recovery required")
            if original == old:
                if os.path.lexists(self.data):
                    self.data.rename(self.data.with_name("axottlev2-failed-" + nonce))
                    sync(self.data.parent)
                old.rename(self.data)
                sync(self.data.parent)
            atomic(self.env, config)
            atomic(self.binary, binary, 0o755)
        info = self.data.lstat()
        require([info.st_dev, info.st_ino] == pending["original"] and
                digest(trusted(self.env, True)) == pending["config"] and
                self.key_digest(self.data) == pending["secret"], "original state changed, inspect host manually")
        self.verify_files(active)
        self.start(active)
        self.check_runtime(trusted(self.env, True))
        self.save(active)
        print(f"Restored sequence={active['sequence']} retained_id={nonce}")

    def recover(self):
        with self.locked():
            active, pending = self.read()
            if pending is None:
                require(not os.path.lexists(self.block), "unexpected maintenance marker")
                self.healthy(active)
                print(f"Already confirmed sequence={active['sequence']}")
            elif active is None:
                require(pending["phase"] == "installed", "installer did not confirm completion, inspect host manually")
                self.healthy(pending["target"])
                self.save(pending["target"])
                print("Initial installation confirmed")
            elif (pending["phase"] == "starting" and not os.path.lexists(self.block)
                  and os.path.lexists(self.data.with_name("axottlev2-previous-" + pending["id"]))):
                # The candidate could already be serving requests. Do not silently
                # discard writes by switching back to the old database.
                self.healthy(pending["target"])
                self.confirm_candidate(pending)
                self.save(pending["target"])
                print("Running update confirmed")
            else:
                self.rollback(active, pending)
