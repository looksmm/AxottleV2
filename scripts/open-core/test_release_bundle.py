"""Offline release checks. All keys and outputs live in temporary directories."""
import argparse
import contextlib
import gzip
import hashlib
import importlib.util
import io
import json
import os
from pathlib import Path
import subprocess
import sys
import tarfile
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import patch
import zlib

SCRIPT = Path(__file__).with_name("release_bundle.py").resolve()
ROOT = SCRIPT.parents[2]
SPEC = importlib.util.spec_from_file_location("release_bundle", SCRIPT)
bundle = importlib.util.module_from_spec(SPEC)
with patch.object(sys, "dont_write_bytecode", True):
    SPEC.loader.exec_module(bundle)

COMMIT = "abcd" * 10


def archive(arch="arm64", mutate=None, rehash=False):
    """Synthesize the fixed tar profile without any runnable program."""
    files = []
    sha = bytearray()
    for name in bundle.FILES:
        item = tarfile.TarInfo(name)
        item.mode = 0o644
        payload = name.encode()
        if name == "BUILD.txt":
            payload = (f"AxottleV2-dev-linux-{arch}\nhttps://github.com/looksmm/AxottleV2\n"
                       f"Source commit {COMMIT}\n\nTest fixture\n").encode()
        elif name == "SHA256SUMS":
            payload = bytes(sha)
        elif name in bundle.PROGRAMS:
            item.mode = 0o755
            payload = (b"\x7fELF\x02\x01\x01" + bytes(11)
                       + bundle.MACHINES[arch].to_bytes(2, "little") + bytes(44))
        elif name == "install.sh":
            item.mode = 0o755
        sha.extend(f"{hashlib.sha256(payload).hexdigest()}  {name}\n".encode())
        files.append([item, payload])
    if mutate:
        mutate(files)
    if rehash:
        files[-1][1] = b"".join(
            f"{hashlib.sha256(data).hexdigest()}  {info.name}\n".encode() for info, data in files[:-1])
    raw = io.BytesIO()
    with tarfile.open(fileobj=raw, mode="w") as tar:
        for item, payload in files:
            item.size = len(payload)
            tar.addfile(item, io.BytesIO(payload))
    return gzip.compress(raw.getvalue(), mtime=0)


class OfflineBundles(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        keys = tempfile.TemporaryDirectory()
        cls.addClassCleanup(keys.cleanup)
        cls.private = Path(keys.name) / "temporary.key"
        cls.public = Path(keys.name) / "temporary.pub"
        subprocess.run(["openssl", "genrsa", "-out", cls.private, "2048"], check=True, capture_output=True)
        subprocess.run(["openssl", "rsa", "-in", cls.private, "-pubout", "-out", cls.public],
                       check=True, capture_output=True)

    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.work = Path(temp.name)
        self.source = self.work / "input.tar.gz"
        self.signature = self.work / "input.sig"
        self.output = self.work / "verified"

    def run_cli(self, command, source, signature, *extra, success=True):
        key = self.private if command == "sign" else self.public
        result = subprocess.run([sys.executable, "-I", SCRIPT, command, "--archive", source,
                                 "--key", key, "--signature", signature, *extra], capture_output=True)
        self.assertEqual(result.returncode == 0, success, result.stderr)
        self.assertNotIn(b"Traceback", result.stderr)
        return result.stdout

    def sign_fixture(self, data):
        # Sign deliberately malformed fixtures outside the tool so verification
        # must independently validate even a correctly signed archive.
        self.source.write_bytes(data)
        subprocess.run(["openssl", "dgst", "-sha256", "-sign", self.private,
                        "-out", self.signature, self.source], check=True, capture_output=True)

    def verify(self, arch="arm64", commit=COMMIT):
        args = argparse.Namespace(command="verify", arch=arch, commit=commit, archive=self.source,
                                  signature=self.signature, key=self.public, output=self.output)
        with contextlib.redirect_stdout(io.StringIO()):
            bundle.run(args)

    def assert_rejected(self, data, **options):
        self.sign_fixture(data)
        with self.assertRaises((ValueError, tarfile.TarError, zlib.error)):
            self.verify(**options)
        self.assertFalse(os.path.lexists(self.output))
        self.assertEqual(set(self.work.iterdir()), {self.source, self.signature})

    def prepare(self):
        for arch in bundle.MACHINES:
            (self.work / f"AxottleV2-dev-linux-{arch}.tar.gz").write_bytes(archive(arch))
        args = argparse.Namespace(command="prepare", archives=self.work, output=self.work / "index",
                                  key=self.private, sequence=42, commit=COMMIT)
        bundle.prepare_index(args)
        return argparse.Namespace(command="verify-set", archive=self.work / "AxottleV2-dev-linux-arm64.tar.gz",
                                  arch="arm64", installed_sequence=41, index=args.output, key=self.public,
                                  commit=COMMIT, output=self.output)

    def test_paired_release_cli_and_non_replacing_destination(self):
        args = self.prepare()
        for arch in bundle.MACHINES:
            subprocess.run([sys.executable, "-I", SCRIPT, "verify-set", "--index", args.index,
                            "--archive", self.work / f"AxottleV2-dev-linux-{arch}.tar.gz",
                            "--arch", arch, "--installed-sequence", "41", "--commit", COMMIT,
                            "--key", self.public, "--output", self.work / arch], check=True, capture_output=True)
            self.assertTrue((self.work / arch / "axottle").is_file())
        with self.assertRaises(FileExistsError):
            bundle.prepare_index(argparse.Namespace(archives=self.work, output=args.index,
                                                  key=self.private, sequence=43, commit=COMMIT))

    def test_install_set_cli_only_verifies_by_default(self):
        args = self.prepare()
        scratch = self.work / "runner tmp"
        scratch.mkdir()
        command = [sys.executable, "-I", SCRIPT, "install-set", "--index", "index",
                   "--archive", args.archive.name, "--key", self.public, "--sequence", "42",
                   "--arch", "arm64", "--commit", COMMIT]

        def invoke(argv):
            return subprocess.run(argv, cwd=self.work, env=dict(os.environ, TMPDIR=str(scratch)),
                                  capture_output=True)

        result = invoke(command)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn(b"Check only", result.stdout)
        self.assertIn(b"sequence=42", result.stdout)
        for flag, value in (("--sequence", "41"), ("--sequence", "43"), ("--arch", "amd64"),
                            ("--commit", "a" * 40), ("--commit", COMMIT[:7]), ("--key", self.source)):
            with self.subTest(flag=flag, value=value):
                bad = command.copy()
                bad[bad.index(flag) + 1] = value
                self.assertNotEqual(invoke(bad).returncode, 0)
        self.assertEqual(invoke(command + ["--app"]).returncode, 2)
        self.assertFalse(self.output.exists())
        self.assertEqual(list(scratch.iterdir()), [])

    def test_update_cli_checks_signed_sequence_without_operating_on_host(self):
        args = self.prepare()
        command = [sys.executable, "-I", SCRIPT, "update-set", "--index", args.index,
                   "--archive", args.archive, "--key", self.public, "--arch", "arm64", "--commit", COMMIT]
        result = subprocess.run(command + ["--sequence", "42"], capture_output=True)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn(b"Check only", result.stdout)
        for options in (["--sequence", "41"], ["--sequence", "43"],
                        ["--sequence", "42", "--installed-sequence", "0"]):
            rejected = subprocess.run(command + options, capture_output=True)
            self.assertNotEqual(rejected.returncode, 0)
        self.assertEqual(subprocess.run([sys.executable, "-I", SCRIPT, "recover-set"],
                                        capture_output=True).returncode, 2)

    def test_install_set_pins_the_key_and_executes_only_the_verified_private_copy(self):
        args = self.prepare()
        args.command, args.sequence, args.apply, args.installed_sequence = "install-set", 42, True, 0
        args.key = self.work / "trusted.pem"
        args.key.write_bytes(self.public.read_bytes())
        original = bundle.dgst
        original_data = args.archive.read_bytes()
        temporary = tempfile.TemporaryDirectory
        seen = []

        def verify(*values):
            result = original(*values)
            args.key.write_bytes(b"replaced")
            args.archive.write_bytes(b"replaced")
            return result

        def install(stage, release):
            self.assertEqual(release["sequence"], 42)
            self.assertEqual(release["key"], hashlib.sha256(self.public.read_bytes()).hexdigest())
            self.assertEqual(release["archive"], hashlib.sha256(original_data).hexdigest())
            seen.append(stage)
            self.assertEqual(stage.stat().st_mode & 0o777, 0o700)
            self.assertEqual((stage / "LICENSE").read_bytes(), b"LICENSE")
            self.assertEqual((stage / "packaging/security/install_local.py").read_bytes(),
                             b"packaging/security/install_local.py")
            return 2

        def private_stage(prefix, dir):
            self.assertEqual(dir, "/var/tmp")
            return temporary(prefix=prefix, dir=self.work)

        # No privileged commands run. Use the normal local OpenSSL for fixture signatures.
        with patch.object(bundle, "host_module", return_value=bundle.host_module()), \
                patch.object(bundle.sys, "platform", "linux"), \
                patch.object(bundle.sys, "flags", SimpleNamespace(isolated=1)), \
                patch.object(bundle.os, "geteuid", return_value=0), \
                patch.object(bundle.os, "uname", return_value=SimpleNamespace(machine="aarch64")), \
                patch.object(Path, "is_dir", return_value=True), \
                patch.object(tempfile, "TemporaryDirectory", side_effect=private_stage), \
                patch.object(bundle, "HOST_ENV", {"PATH": os.environ["PATH"]}), \
                patch.object(bundle, "first_install", side_effect=install) as installer, \
                contextlib.redirect_stdout(io.StringIO()):
            with patch.object(bundle.os, "uname", return_value=SimpleNamespace(machine="x86_64")):
                with self.assertRaisesRegex(ValueError, "host architecture"):
                    bundle.install_set(args)
            args.archive.write_bytes(archive("amd64"))
            with self.assertRaisesRegex(ValueError, "index mismatch"):
                bundle.install_set(args)
            installer.assert_not_called()
            args.archive.write_bytes(original_data)
            with patch.object(bundle, "dgst", side_effect=verify):
                self.assertEqual(bundle.install_set(args), 2)
        self.assertEqual(len(seen), 1)
        self.assertFalse(seen[0].parent.exists())

    release = dict(sequence=42, arch="arm64", commit=COMMIT, archive="1" * 64, core="2" * 64, key="3" * 64)

    def fresh_host(self):
        root = self.work / "host"
        client = root / "usr/bin/fail2ban-client"
        client.parent.mkdir(parents=True)
        client.touch()
        settings = root / "etc/axottlev2/core.env"
        settings.parent.mkdir(mode=0o700, parents=True)
        settings.write_text("AXOTTLE_DB_URL=postgresql://axottlev2@/panel?host=/run/axottle-test-pg&sslmode=disable\n"
                            "AXOTTLE_HOST=127.0.0.1\nAXOTTLE_PORT=18080\n")
        settings.chmod(0o600)
        isolation = root / "etc/systemd/system/axottlev2.service.d/test.conf"
        isolation.parent.mkdir(parents=True)
        isolation.write_text("[Service]\nPrivateNetwork=yes\n")
        return root

    def test_first_install_checks_the_socket_database_before_invoking_python(self):
        root = self.fresh_host()
        stage = self.work / "bundle"
        outputs = [subprocess.CompletedProcess([], 0, b""), subprocess.CompletedProcess([], 0, b"t\n"),
                   subprocess.CompletedProcess([], 2)]
        with patch.object(bundle.subprocess, "run", side_effect=outputs) as run:
            self.assertEqual(bundle.first_install(stage, self.release, root), 2)
        state = bundle.host_module().Host(root).read()
        self.assertIsNone(state[0])
        self.assertEqual(state[1]["phase"], "installing")
        system, database, install = run.call_args_list
        self.assertEqual(len(install.kwargs["pass_fds"]), 1)
        self.assertEqual(system.args[0][:2], ["/usr/bin/systemctl", "list-units"])
        self.assertEqual(database.args[0][:5], ["/usr/sbin/runuser", "-u", "postgres", "--", "/usr/bin/psql"])
        self.assertIn("/run/axottle-test-pg", database.args[0])
        self.assertIn("panel", database.args[0])
        self.assertIn("default_transaction_read_only=on", database.kwargs["env"]["PGOPTIONS"])
        self.assertEqual(install.args[0], ["/usr/bin/python3", "-I", stage / "packaging/security/install_local.py",
                                           "--local"])
        self.assertEqual(install.kwargs["cwd"], "/")
        self.assertNotIn("TMPDIR", install.kwargs["env"])

    def test_first_install_refuses_existing_service_files_and_data(self):
        root = self.fresh_host()
        with patch.object(bundle.subprocess, "run", side_effect=AssertionError("unexpected command")):
            for name in ("var/lib/axottlev2-core", "usr/local/lib/axottlev2", "etc/axottle",
                         "usr/lib/systemd/system/axottlev2.service", "etc/systemd/system/axottle-ssh.timer",
                         "etc/systemd/system/axottlev2.service.d/other.conf"):
                path = root / name
                path.parent.mkdir(parents=True, exist_ok=True)
                path.write_bytes(b"preserve")
                with self.subTest(path=name), self.assertRaises(ValueError):
                    bundle.first_install(self.work, self.release, root)
                self.assertEqual(path.read_bytes(), b"preserve")
                path.unlink()
            (root / "var/lib/axottlev2-core").symlink_to(root / "absent")
            with self.assertRaises(ValueError):
                bundle.first_install(self.work, self.release, root)

    def test_first_install_fails_closed_on_unknown_service_or_database_state(self):
        root = self.fresh_host()
        for outputs in (((0, b"active"),), ((1, b""),), ((0, b""), (1, b"t\n")),
                        ((0, b""), (0, b"f\n")), ((0, b""), (0, b""))):
            results = [subprocess.CompletedProcess([], code, stdout) for code, stdout in outputs]
            with self.subTest(outputs=outputs), patch.object(bundle.subprocess, "run", side_effect=results) as run:
                with self.assertRaises(ValueError):
                    bundle.first_install(self.work, self.release, root)
                self.assertEqual(run.call_count, len(outputs))

    def test_first_install_does_not_expose_loopback_password_in_commands_or_errors(self):
        entry = "AXOTTLE_DB_URL=postgres://panel:s3cr%40t@127.0.0.1:5433/test?sslmode=disable"
        cmd, env = bundle.database_check(entry)
        self.assertEqual(cmd[0], "/usr/bin/psql")
        self.assertIn("5433", cmd)
        self.assertEqual(env["PGPASSWORD"], "s3cr@t")
        self.assertNotIn("s3cr", " ".join(cmd))
        for invalid in (entry + "&host=/run/pg", entry + "&dbname=other", entry + "\n" + entry,
                        entry + "\nAXOTTLE_LOCAL_DB_ENDPOINT=other", entry.replace("127.0.0.1", "other"),
                        entry.replace(":5433", ":invalid")):
            with self.assertRaises(ValueError) as err:
                bundle.database_check(invalid)
            self.assertNotIn("s3cr", str(err.exception))

    def test_mixed_architectures_or_commits_cannot_create_an_index(self):
        for data in (archive("amd64"), archive(mutate=lambda files: files[0].__setitem__(
                1, files[0][1].replace(COMMIT.encode(), b"b" * 40)), rehash=True)):
            (self.work / "AxottleV2-dev-linux-amd64.tar.gz").write_bytes(archive("amd64"))
            (self.work / "AxottleV2-dev-linux-arm64.tar.gz").write_bytes(data)
            with self.assertRaisesRegex(ValueError, "commit mismatch"):
                bundle.prepare_index(argparse.Namespace(archives=self.work, output=self.output,
                                                       key=self.private, sequence=42, commit=COMMIT))
            self.assertFalse(self.output.exists())

    def test_index_commit_sequence_clock_and_schema_are_checked_before_unpacking(self):
        args = self.prepare()
        path = args.index / "index.json"
        original = json.loads(path.read_bytes())
        with patch.object(bundle, "inspect", side_effect=AssertionError("premature unpacking")):
            for now in (original["issued"] - 1, original["expires"], original["expires"] + 1):
                with patch.object(bundle.time, "time", return_value=now), self.assertRaises(ValueError):
                    bundle.run(args)
            for field, value in (("sequence", 41), ("sequence", 39), ("sequence", 42.0),
                                 ("purpose", "stable"), ("commit", "a" * 40), ("extra", True),
                                 ("linux", {"arm64": original["linux"]["arm64"]}),
                                 ("expires", original["expires"] + 1)):
                raw = (json.dumps({**original, field: value}, sort_keys=True, separators=(",", ":")) + "\n").encode()
                path.write_bytes(raw)
                (args.index / "index.sig").write_bytes(bundle.dgst(raw, self.private))
                with self.subTest(field=field), self.assertRaises(ValueError):
                    bundle.run(args)
        self.assertFalse(self.output.exists())

    def test_index_and_archive_must_both_be_authentic_and_match_each_other(self):
        args = self.prepare()
        sig = args.index / "index.sig"
        original = sig.read_bytes()
        package_sig = args.index / (args.archive.name + ".sig")
        with patch.object(bundle, "inspect", side_effect=AssertionError("premature unpacking")):
            sig.write_bytes(package_sig.read_bytes())
            with self.assertRaisesRegex(ValueError, "verification failed"):
                bundle.run(args)
            sig.write_bytes(original)
            package_sig.write_bytes(original)
            with self.assertRaisesRegex(ValueError, "verification failed"):
                bundle.run(args)
            other = archive(mutate=lambda files: files[1].__setitem__(1, b"another build"), rehash=True)
            args.archive.write_bytes(other)
            package_sig.write_bytes(bundle.dgst(other, self.private))
            with self.assertRaisesRegex(ValueError, "index mismatch"):
                bundle.run(args)
        self.assertFalse(self.output.exists())

    def test_existing_dev_packages_and_independent_openssl_verification(self):
        root = ROOT / "bin/dev"
        expected = os.environ.get("AXOTTLE_TEST_RELEASE_COMMIT")
        if expected is not None:
            self.assertRegex(expected, r"^[0-9a-f]{40}$")
        elif not root.is_dir():
            self.skipTest("development archives were not built")
        for arch in bundle.MACHINES:
            with self.subTest(arch=arch):
                source = root / f"AxottleV2-dev-linux-{arch}.tar.gz"
                signature, output = self.work / (arch + ".sig"), self.work / arch
                signed = self.run_cli("sign", source, signature)
                commit = expected or signed.decode().split("commit=")[1].split()[0]
                subprocess.run(["openssl", "dgst", "-sha256", "-verify", self.public,
                                "-signature", signature, source], check=True, capture_output=True)
                verified = self.run_cli("verify", source, signature, "--arch", arch, "--commit", commit,
                                        "--output", output)
                self.assertEqual(signed.split()[1:], verified.split()[1:])
                self.assertIn(f"arch={arch} commit={commit}".encode(), verified)
                paths = {str(f.relative_to(output)) for f in output.rglob("*") if f.is_file()}
                self.assertEqual(paths, set(bundle.FILES))
                if expected:
                    # The build target runs the newly built installer's read-only check.
                    subprocess.run(["bash", output / "install.sh", "--check"], check=True, capture_output=True)
                for line in (output / "SHA256SUMS").read_text().splitlines():
                    digest, name = line.split("  ")
                    entry = output / name
                    self.assertEqual(hashlib.sha256(entry.read_bytes()).hexdigest(), digest)
                    mode = 0o755 if name in bundle.PROGRAMS or name == "install.sh" else 0o644
                    self.assertEqual(entry.stat().st_mode & 0o7777, mode)

    def test_signed_build_requires_exact_origin_architecture_and_revision(self):
        self.assert_rejected(archive(), arch="amd64")
        self.assert_rejected(archive(), commit="f" * 40)
        for before, after in ((b"AxottleV2-dev", b"AxottleV2-release"),
                              (b"looksmm", b"another"), (COMMIT.encode(), b"unknown"),
                              (COMMIT.encode(), COMMIT.encode() + b" (modified)"),
                              (b"Test fixture", b"Source commit " + COMMIT.encode())):
            with self.subTest(after=after):
                def change_origin(files):
                    files[0][1] = files[0][1].replace(before, after)
                self.assert_rejected(archive(mutate=change_origin, rehash=True))
        for program in bundle.PROGRAMS:
            with self.subTest(program=program):
                def change_elf(files):
                    item = next(row for row in files if row[0].name == program)
                    item[1] = item[1][:18] + b"\x3e\x00" + item[1][20:]
                self.assert_rejected(archive(mutate=change_elf, rehash=True))

    def test_untrusted_or_changed_archive_fails_before_decompression(self):
        self.sign_fixture(archive())
        with patch.object(bundle, "inflate", side_effect=AssertionError("unexpected decompression")):
            self.source.write_bytes(archive("amd64"))
            with self.assertRaisesRegex(ValueError, "signature"):
                self.verify()
            self.sign_fixture(archive())
            signature = self.signature.read_bytes()
            for altered in (signature[:-1], signature + b"x", bytes(len(signature))):
                self.signature.write_bytes(altered)
                with self.assertRaisesRegex(ValueError, "signature"):
                    self.verify()
        self.assertFalse(self.output.exists())

    def test_replacing_archive_after_verification_cannot_substitute_contents(self):
        self.sign_fixture(archive())
        original = bundle.dgst

        def replace(*args):
            original(*args)
            self.source.write_bytes(b"different bytes")

        with patch.object(bundle, "dgst", side_effect=replace):
            self.verify()
        self.assertEqual((self.output / "LICENSE").read_bytes(), b"LICENSE")

    def test_manifest_corruption_duplicates_and_trailing_files(self):
        for mutate in (
            lambda files: files[2].__setitem__(1, b"wrong"),
            lambda files: files[-1].__setitem__(1, b""),
            lambda files: files[-1].__setitem__(1, files[-1][1] * 2),
            lambda files: files.append(files[1]),
            lambda files: files.pop(1),
            lambda files: files.__setitem__(2, files[1]),
        ):
            self.assert_rejected(archive(mutate=mutate))

    def test_aliases_link_types_metadata_and_oversize_members(self):
        for attribute, value in (
            ("name", "/LICENSE"), ("name", "../outside"), ("name", "./LICENSE"),
            ("type", tarfile.SYMTYPE), ("type", tarfile.LNKTYPE), ("type", tarfile.DIRTYPE),
            ("type", tarfile.FIFOTYPE), ("mode", 0o4755), ("pax_headers", {"path": "LICENSE"}),
        ):
            with self.subTest(attribute=attribute, value=value):
                self.assert_rejected(archive(mutate=lambda files: setattr(files[1][0], attribute, value)))
        oversized = archive(mutate=lambda files: files[1].__setitem__(1, bytes(4 * bundle.MIB + 1)))
        self.assert_rejected(oversized)

    def test_gzip_and_tar_must_be_complete_and_bounded(self):
        data = archive()
        raw = gzip.decompress(data)
        for bad in (data[:-1], data + data, data + b"x", gzip.compress(raw[:-512]),
                    gzip.compress(raw + bytes(512)), gzip.compress(raw[:-1] + b"x")):
            self.assert_rejected(bad)
        with patch.object(bundle, "MAX_TAR", len(raw) - 1):
            self.assert_rejected(data)
        with patch.object(bundle, "MAX_ARCHIVE", len(data) - 1):
            self.assert_rejected(data)

    def test_output_is_new_and_never_replaces_files_directories_or_links(self):
        self.sign_fixture(archive())
        signature = self.signature.read_bytes()
        self.run_cli("sign", self.source, self.signature, success=False)
        self.assertEqual(self.signature.read_bytes(), signature)
        self.output.mkdir()
        with self.assertRaises(FileExistsError):
            self.verify()
        # The last rename must preserve a concurrent empty directory too.
        other = self.work / "other"
        other.mkdir()
        with self.assertRaises(FileExistsError):
            bundle.publish(other, self.output)
        self.assertTrue(other.is_dir())
        self.output.rmdir()
        self.output.symlink_to(self.work / "missing")
        with self.assertRaises(FileExistsError):
            self.verify()
        self.assertTrue(self.output.is_symlink())

    def test_signing_rejects_bad_metadata_and_non_rsa_keys(self):
        self.source.write_bytes(archive(mutate=lambda files: files[0].__setitem__(1, b"unknown")))
        self.run_cli("sign", self.source, self.signature, success=False)
        self.assertFalse(self.signature.exists())
        key = self.work / "ec.key"
        subprocess.run(["openssl", "ecparam", "-name", "prime256v1", "-genkey", "-noout",
                        "-out", key], check=True, capture_output=True)
        with self.assertRaises(ValueError):
            bundle.dgst(archive(), key)

    def test_cli_rejects_a_commit_prefix(self):
        self.sign_fixture(archive())
        self.run_cli("verify", self.source, self.signature, "--arch", "arm64", "--commit", COMMIT[:12],
                     "--output", self.output, success=False)
        self.assertFalse(self.output.exists())


if __name__ == "__main__":
    unittest.main()
