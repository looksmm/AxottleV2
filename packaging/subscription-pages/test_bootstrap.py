import hashlib
import io
import json
from pathlib import Path
import tarfile
import tempfile
import unittest
from unittest.mock import patch

import bootstrap as b


class BootstrapTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.base = Path(tmp.name)
        self.root = self.base / "opt/axottle-subscription"
        self.units = self.base / "etc/systemd/system"
        self.state = self.base / "var/lib/axottle-page-refresh"
        self.lib = self.base / "usr/local/lib"
        for folder in (self.root.parent, self.units, self.state.parent, self.lib):
            folder.mkdir(parents=True)
            folder.chmod(0o755)
        self.private = self.base / "settings.json"
        self.archive = self.base / "horizon.tgz"
        self.bundle = "assets/horizon-" + hashlib.sha256(b"JS").hexdigest() + ".js"
        self.assets = {self.bundle: b"JS", "index.html": b"<%= panelData %>/" + self.bundle.encode()}
        self.cfg = dict(Domain="sub.example.org", Origin="192.0.2.1", Target="192.0.2.2", Prefix="sub",
                        PanelURL="https://remna.example.org", Token="private-fixture-token",
                        HorizonSHA256=self.pack(self.assets.items()))
        # TEST-NET addresses are reserved for these fixtures.
        self.enterContext(patch.object(b.ipaddress.IPv4Address, "is_global", True))
        self.calls = []
        self.failure = None
        self.responses = {}
        self.enterContext(patch.object(b, "command", side_effect=self.command))
        self.healthy = {"Installed": True, "Synced": True, "Pages": 4, "HTTPS": True, "Days": 10}
        self.check = self.enterContext(patch.object(b.runpy, "run_path")).return_value["target"]
        self.check.return_value = self.healthy

    def pack(self, items):
        with tarfile.open(self.archive, "w:gz") as tar:
            for name, data in items:
                info = tarfile.TarInfo(name)
                info.size = len(data)
                tar.addfile(info, io.BytesIO(data))
        return hashlib.sha256(self.archive.read_bytes()).hexdigest()

    def command(self, *args, **kwargs):
        self.calls.append(args)
        if self.failure in args:
            raise b.SetupError("forced failure")
        if args[:3] == ("docker", "context", "inspect"):
            return b"unix:///var/run/docker.sock"
        if args[:2] == ("systemctl", "show"):
            return b"not-found"
        if args[:3] == ("systemctl", "start", b.SERVICE):
            for name in ("lock", "loaded"):
                (self.state / name).write_bytes(b"fixture")
        return self.responses.get(args[:2], b"")

    def settings(self, mode=0o600, **changes):
        self.private.write_text(json.dumps({**self.cfg, **changes}))
        self.private.chmod(mode)
        return b.load_config(self.private)

    def install(self):
        cfg = self.settings()
        return b.install(cfg, b.frontend(self.archive, cfg["HorizonSHA256"]), self.base)

    def assert_clean(self):
        for folder in (self.root.parent, self.units, self.lib, self.state.parent):
            self.assertEqual(list(folder.iterdir()), [], folder)
        self.assertFalse((self.base / "etc/axottle-subscription.json").exists())
        self.assertEqual(json.loads(self.private.read_text()), self.cfg)

    def test_strict_settings(self):
        for change in (dict(mode=0o644), dict(Prefix="sub/next"), dict(Prefix="/"), dict(Token="x\nA=B"),
                       dict(Token="${INJECT}"), dict(PanelURL="http://panel.example.org"),
                       dict(PanelURL="https://" + self.cfg["Domain"]), dict(Domain="a.1"),
                       dict(Domain="sub.example.org\nX=x"), dict(Target=self.cfg["Origin"]),
                       dict(Target="not-an-ip"), dict(Extra="field"), dict(HorizonSHA256=1)):
            with self.subTest(change=change), self.assertRaises((b.SetupError, ValueError)):
                self.settings(**change)
        with self.assertRaisesRegex(b.SetupError, "Повтор"):
            self.private.write_text('{"Domain":"first","Domain":"next"}')
            b.load_config(self.private)
        link = self.base / "link"
        link.symlink_to(self.private)
        with self.assertRaises(OSError):
            b.load_config(link)
        self.assertEqual(self.settings(Prefix="")["Prefix"], "")
        self.assertFalse(self.calls)

    def test_archive_content(self):
        with self.assertRaises(b.SetupError):
            b.frontend(self.archive, "0" * 64)
        for items in ([("../asset", b"invalid")], [("index.html", b"missing")],
                      [*self.assets.items(), (self.bundle, b"JS")],
                      [(self.bundle, b"changed"), ("index.html", self.assets["index.html"])]):
            with self.subTest(items=items), self.assertRaises(b.SetupError):
                b.frontend(self.archive, self.pack(items))
        self.assertFalse(self.calls)

    def test_first_install_and_read_only_repeat_before_https(self):
        self.check.return_value = dict(self.healthy, HTTPS=False)
        out = self.install()
        self.assertTrue(out["Installed"] and out["Synced"])
        self.assertFalse(out["HTTPS"])
        self.assertNotIn(self.cfg["Token"], json.dumps(out))
        self.assertNotIn(self.cfg["Token"], str(self.calls))
        self.assertIn(("systemctl", "enable", "--now", b.TIMER), self.calls)
        self.assertTrue(any("up" in cmd and "--wait" in cmd and "never" in cmd for cmd in self.calls))
        self.assertEqual((self.root / "horizon" / self.bundle).read_bytes(), self.assets[self.bundle])
        page = (self.root / "page.env").read_text()
        self.assertIn("CUSTOM_SUB_PREFIX=sub\n", page)
        self.assertNotIn("SUBPAGE_CONFIG_UUID", page)
        self.assertIn(self.cfg["Token"], page)
        for path in (self.root / "page.env", self.root / ".env", self.base / "etc/axottle-subscription.json"):
            self.assertEqual(path.stat().st_mode & 0o777, 0o600)
        target = json.loads((self.base / "etc/axottle-subscription.json").read_text())
        self.assertEqual(target, b.inventory(self.cfg))
        self.assertNotIn(self.cfg["Token"], json.dumps(target))
        self.check.assert_called_once_with(target, "check")
        self.assertFalse((self.root / "compose.override.yaml").exists())
        self.assertEqual((self.lib / "axottle-subscription.py").read_bytes(), (b.HERE / "control.py").read_bytes())
        self.calls.clear()
        before = (self.root / "page.env").stat()
        self.check.return_value = self.healthy
        self.assertTrue(self.install()["HTTPS"])
        self.assertEqual((self.root / "page.env").stat().st_mtime_ns, before.st_mtime_ns)
        self.assertEqual([cmd[:2] for cmd in self.calls], [("docker", "context")])

    def test_root_prefix_uses_defaults(self):
        self.cfg["Prefix"] = ""
        self.assertEqual(self.install()["Prefix"], "")
        self.assertNotIn("CUSTOM_SUB_PREFIX", (self.root / "page.env").read_text())

    def test_abort_without_touching_existing_server_or_units(self):
        foreign = self.base / "etc/axottle-subscription.json"
        foreign.write_bytes(b"unchanged")
        with self.assertRaises(b.SetupError):
            self.install()
        self.assertEqual(foreign.read_bytes(), b"unchanged")
        self.assertFalse(self.root.exists())
        self.root.symlink_to(self.base)
        with self.assertRaises(b.SetupError):
            self.install()
        self.assertTrue(self.root.is_symlink())
        self.assertTrue(all(cmd[:2] == ("docker", "context") for cmd in self.calls))

    def test_changed_files_and_unhealthy_repeat_do_not_rollback(self):
        self.install()
        self.calls.clear()
        self.check.return_value = {"Installed": True, "Synced": False}
        with self.assertRaises(b.SetupError):
            self.install()
        self.assertTrue((self.state / "loaded").is_file())
        self.check.return_value = self.healthy
        (self.root / "page.env").write_bytes(b"new")
        with self.assertRaises(b.SetupError):
            self.install()
        self.assertEqual((self.root / "page.env").read_bytes(), b"new")
        self.assertTrue(all(cmd[:2] == ("docker", "context") for cmd in self.calls))

    def test_foreign_docker_resources_block_install(self):
        for kind in ("ps", "network", "volume"):
            self.responses = {("docker", kind): b"existing"}
            with self.subTest(kind=kind), self.assertRaises(b.SetupError):
                self.install()
            self.assert_clean()
            self.assertFalse(any("up" in cmd or "down" in cmd for cmd in self.calls))

    def test_rollback_only_new_resources(self):
        for op in ("config", "pull", "up", "start", "enable", "is-enabled"):
            self.calls.clear()
            self.failure = op
            with self.subTest(op=op), self.assertRaisesRegex(b.SetupError, "forced failure"):
                self.install()
            self.assert_clean()
            self.assertEqual((*b.COMPOSE, "down", "--volumes") in self.calls, op not in ("config", "pull"))
            self.assertEqual(("systemctl", "disable", "--now", b.TIMER) in self.calls, op in ("enable", "is-enabled"))
        self.failure = None
        self.check.return_value = dict(self.healthy, Synced=False)
        with self.assertRaises(b.SetupError):
            self.install()
        self.assert_clean()
        self.check.return_value = self.healthy
        self.assertTrue(self.install()["Installed"])


if __name__ == "__main__":
    unittest.main()
