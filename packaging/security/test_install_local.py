"""Local installation tests. All system commands are simulated, including apt."""
import contextlib
import hashlib
import io
from pathlib import Path
import tempfile
import unittest

import install_local as setup


class InstallerTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.calls = []
        self.external = False
        self.jail = False
        self.reject = False
        files = {"axottle": b"test binary", "install.sh": b"shim", "BUILD.txt": b"test build"}
        for n in (*setup.UNITS, "install_local.py", "axottle-sshd.local"):
            files[setup.SECURITY + "/" + n] = Path(__file__).with_name(n).read_bytes()
        self.setup = setup.Setup(files, root=self.root, run=self.run_fake)
        client = self.setup.path(setup.CLIENT)
        client.parent.mkdir(parents=True)
        client.touch()

    def run_fake(self, *args, required=True):
        self.calls.append(args)
        if args[0] == "getent":
            return None
        if args[0] == "/usr/sbin/sshd":
            return "port 2222\nport 2200\n"
        if args == (setup.CLIENT, "status", "sshd"):
            return "" if self.external else None
        if args == (setup.CLIENT, "status", setup.JAIL) and not self.jail:
            if required:
                raise RuntimeError("no managed jail")
            return None
        if args == (setup.CLIENT, "-t") and self.reject:
            raise RuntimeError("invalid test profile")
        if args == (setup.CLIENT, "reload", setup.JAIL):
            self.jail = True
        return ""

    def test_default_and_reinstall(self):
        self.assertEqual(self.setup.install(), "managed")
        self.assertIn(("useradd", "--system", "--gid", "axottle-monitor", "--no-create-home",
                       "--home-dir", "/nonexistent", "--shell", "/usr/sbin/nologin", "axottlev2-metrics"), self.calls)
        collector = self.setup.path("/etc/systemd/system/axottle-ssh.service").read_text()
        self.assertIn("User=axottlev2-metrics", collector)
        self.assertNotIn("DynamicUser=yes", collector)
        self.assertIn(("systemctl", "enable", "--now", "axottlev2.service",
                       "axottle-ssh.timer", "axottlev2-guard.timer"), self.calls)
        jail = self.setup.path(setup.PROFILE)
        self.assertIn("port = 2222,2200", jail.read_text())
        self.assertIn("[axottlev2-sshd]", jail.read_text())
        self.assertIn("filter = sshd", jail.read_text())
        self.assertIn("maxretry = 5", jail.read_text())
        self.assertTrue(self.setup.path(setup.MANAGED).exists())
        self.assertEqual(self.setup.install(), "managed")
        self.assertEqual(self.calls.count((setup.CLIENT, "reload", setup.JAIL)), 1)
        for unit in setup.UNITS:
            installed = self.setup.path("/etc/systemd/system/" + unit)
            self.assertTrue(installed.exists())
            if unit.endswith(".service"):
                self.assertIn("ExecStart=" + setup.BINARY, installed.read_text())

    def test_socket_only_on_stable_archive(self):
        self.setup.files["BUILD.txt"] = b"AxottleV2-dev-linux-amd64\n"
        self.setup.install()
        socket = self.setup.path("/etc/systemd/system/axottlev2-update.socket")
        self.assertFalse(socket.exists())
        self.setup.files["BUILD.txt"] = b"AxottleV2-1.22.0-linux-amd64\n"
        for name in setup.UPDATE_UNITS:
            self.setup.files[setup.SECURITY + "/" + name] = Path(__file__).with_name(name).read_bytes()
        self.setup.install()
        self.assertIn("SocketMode=0600", socket.read_text())
        self.assertIn(("systemctl", "enable", "--now", "axottlev2-update.socket"), self.calls)
        worker = self.setup.path("/etc/systemd/system/axottlev2-update@.service")
        self.assertIn("ExecStart=" + setup.BINARY + " panel-updater", worker.read_text())

    def test_external_jail_is_never_changed(self):
        self.external = True
        self.assertEqual(self.setup.install(), "external")
        self.assertFalse(self.setup.path(setup.MANAGED).exists())
        self.assertFalse(self.setup.path(setup.PROFILE).exists())
        self.assertEqual([x for x in self.calls if x[0] == setup.CLIENT], [(setup.CLIENT, "status", "sshd")])

    def test_missing_package_and_invalid_profile(self):
        self.setup.path(setup.CLIENT).unlink()
        self.setup.path("/usr/bin/apt-get").touch()
        self.reject = True
        with contextlib.redirect_stderr(io.StringIO()):
            self.assertEqual(self.setup.install(), "unavailable")
        self.assertTrue(any(x[0] == "apt-get" for x in self.calls))
        self.assertFalse(self.setup.path(setup.PROFILE).exists())
        self.assertFalse(self.setup.path(setup.MANAGED).exists())
        self.assertNotIn((setup.CLIENT, "reload", setup.JAIL), self.calls)
        self.assertNotIn((setup.CLIENT, "stop", setup.JAIL), self.calls)

    def test_conflict_and_invalid_ports(self):
        existing = self.setup.path(setup.PROFILE)
        existing.parent.mkdir(parents=True)
        existing.write_text("external")
        with self.assertRaises(RuntimeError):
            self.setup.install_guard()
        self.assertEqual(existing.read_text(), "external")
        for value in ("", "port 0", "port 65536", "port text"):
            with self.assertRaises(ValueError):
                setup.ssh_ports(value)

    def test_check_stable_archive(self):
        self.setup.files["BUILD.txt"] = b"AxottleV2-1.22.0-linux-amd64\n"
        for name in setup.UPDATE_UNITS:
            self.setup.files[setup.SECURITY + "/" + name] = Path(__file__).with_name(name).read_bytes()
        self.check_archive()

    def test_check_dev_archive(self):
        self.check_archive()

    def check_archive(self):
        sums = []
        bundle = self.root / "archive"
        for name, data in self.setup.files.items():
            dest = bundle / name
            dest.parent.mkdir(parents=True, exist_ok=True)
            dest.write_bytes(data)
            sums.append(hashlib.sha256(data).hexdigest() + "  " + name)
        (bundle / "SHA256SUMS").write_text("\n".join(sums))
        self.assertEqual(setup.verified(bundle), self.setup.files)
        (bundle / "axottle").write_bytes(b"wrong")
        with self.assertRaises(ValueError):
            setup.verified(bundle)
        self.assertFalse(self.calls)
