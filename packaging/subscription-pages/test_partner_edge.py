import io
import json
from pathlib import Path
import subprocess
import tarfile
import tempfile
import unittest
from unittest.mock import patch

import partner_edge as edge

try:
    import yaml
except ImportError:
    yaml = None


class PartnerEdgeTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = root = Path(tmp.name)
        self.info = root / "example.json"
        self.page = root / "page.env"
        self.info.write_text(json.dumps({"IP": "192.0.2.1", "Key": "x" * 64}))
        self.page.write_text(
            "APP_PORT=3010\nTRUST_PROXY=1\nCUSTOM_SUB_PREFIX=/sub/\n"
            "REMNAWAVE_PANEL_URL=https://remna.example.org/api\nREMNAWAVE_API_TOKEN=fixture-token\n"
        )
        (root / ".env").write_text("SUB_DOMAIN=sub.example.org\n")
        for path in (self.page, self.info, root / ".env"):
            path.chmod(0o600)
        for name in ("Caddyfile", "compose.yml"):
            (root / name).write_bytes((edge.HERE / name).read_bytes())

    def inputs(self, core="https://core.example.org"):
        # TEST-NET is deliberately not a public deployment address.
        with patch.object(edge.ipaddress.IPv4Address, "is_global", True):
            return edge.inputs(self.root, core, self.info)

    def stage(self):
        edge.stage(self.root, b"fixture", *self.inputs(), b"BEGIN CERTIFICATE", owner=None)
        return self.root / ".partner-edge"

    @patch("partner_edge.subprocess.run")
    def test_only_signed_compatible_core_is_taken_from_archive(self, run):
        key = self.root / "key"
        key.write_bytes(b"fixture")
        archive = self.root / "release.tar.gz"

        def package(contents):
            with tarfile.open(archive, mode="w:gz") as tar:
                for name in ("axottle", "../../not-extracted"):
                    info = tarfile.TarInfo(name)
                    info.size = len(contents)
                    tar.addfile(info, io.BytesIO(contents))

        binary = b"\x7fELF\x02\x01" + bytes(12) + bytes([62, 0]) + b"/internal/franchise-edge-health"
        package(binary)
        with self.assertRaises(edge.SetupError):
            edge.verified_binary(archive, key, "x86_64")
        run.assert_not_called()
        with patch.object(edge, "FINGERPRINT", edge.hashlib.sha256(key.read_bytes()).hexdigest()):
            run.return_value.returncode = 1
            with self.assertRaises(edge.SetupError):
                edge.verified_binary(archive, key, "x86_64")
            run.return_value.returncode = 0
            self.assertEqual(edge.verified_binary(archive, key, "x86_64"), binary)
            self.assertEqual(run.call_args.kwargs["input"], archive.read_bytes())
            with self.assertRaises(edge.SetupError):
                edge.verified_binary(archive, key, "aarch64")
            package(binary[:20])
            with self.assertRaises(edge.SetupError):
                edge.verified_binary(archive, key, "x86_64")

    def test_inputs(self):
        config, _, token = self.inputs()
        self.assertEqual(config["Page"], "http://page:3010")
        self.assertEqual(config["Backend"], "https://remna.example.org")
        self.assertEqual(config["StoreOrigin"], "https://core.example.org")
        self.assertEqual(config["Listen"], "0.0.0.0:3011")
        self.assertTrue(config["Container"] and config["SubscriptionPageToken"])
        self.assertEqual(config["Prefix"], "sub")
        self.assertEqual(token, "fixture-token")
        self.page.write_text(self.page.read_text().replace("/sub/", ""))
        self.assertEqual(self.inputs()[0]["Prefix"], "")
        for url in ("http://core.example.org", "https://sub.example.org", "https://core.example.org/path",
                    "https://user@core.example.org", "https://core.example.org?query"):
            with self.assertRaises(edge.SetupError):
                self.inputs(url)
        with self.assertRaises(edge.SetupError):
            edge.inputs(self.root, "https://core.example.org", self.info)
        self.info.chmod(0o644)
        with self.assertRaises(edge.SetupError):
            self.inputs()

    def test_no_forced_page_for_all_squads(self):
        primary = self.page.read_text()
        for line in ("SUBPAGE_CONFIG_UUID=one", "SUBPAGE_CONFIG_UUID", "export SUBPAGE_CONFIG_UUID=one",
                     " SUBPAGE_CONFIG_UUID: one", "SUBPAGE_CONFIG_UUID=", "SUBPAGE_CONFIG_UUID=''"):
            with self.subTest(line=line), self.assertRaisesRegex(edge.SetupError, "SUBPAGE_CONFIG_UUID"):
                self.page.write_text(primary + line + "\n")
                self.inputs()
        self.page.write_text(primary + "# SUBPAGE_CONFIG_UUID=one\nSUBPAGE_CONFIG_UUID=00000000-0000-0000-0000-000000000000\n")
        self.assertEqual(self.inputs()[0]["Prefix"], "sub")

    def test_unchanged_primary_site_and_private_mount(self):
        original = (self.root / "Caddyfile").read_text()
        staged = self.stage()
        self.assertEqual((self.root / "Caddyfile").read_text(), original)
        self.assertFalse((self.root / "compose.override.yaml").exists())
        generated = (staged / "Caddyfile").read_text()
        self.assertEqual(generated.count("ask http://axottle-domain-gate:3011/internal/franchise-tls"), 1)
        self.assertIn("@private path /internal /internal/*", generated)
        self.assertIn("reverse_proxy axottle-domain-gate:3011", generated)
        self.assertIn("header_up Host {host}", generated)
        self.assertTrue(generated.replace(edge.ASK, "").startswith(original))
        main, partner = generated.split("\nhttps:// {\n")
        self.assertIn("https://{$SUB_DOMAIN} {", main)
        self.assertIn("issuer acme", main)
        self.assertIn("reverse_proxy page:3010", main)
        self.assertNotIn("on_demand", main.split("https://{$SUB_DOMAIN} {")[1])
        self.assertIn("tls {\n        on_demand\n    }", partner)
        self.assertNotIn("page:3010", partner)
        self.assertIn("handle @private {\n        respond 404", partner)
        self.assertNotIn("fixture-token", generated)
        gate = staged / "gateway"
        cfg = json.loads((gate / "gate.json").read_text())
        self.assertEqual((gate / Path(cfg["TokenFile"]).name).read_text(), "fixture-token")
        self.assertEqual(json.loads((gate / Path(cfg["Registry"]).name).read_text()), {})
        for name in ("edge.json", "page.token"):
            self.assertEqual((gate / name).stat().st_mode & 0o777, 0o400)
        self.assertEqual((gate / "axottle").stat().st_mode & 0o777, 0o555)
        with self.assertRaises(edge.SetupError):
            self.stage()

    @unittest.skipUnless(yaml, "install PyYAML to validate the Compose overlay")
    def test_compose_uses_pinned_page_runtime_and_publishes_no_extra_ports(self):
        base = yaml.safe_load((self.root / "compose.yml").read_text())["services"]
        services = yaml.safe_load((self.stage() / "compose.override.yaml").read_text())["services"]
        self.assertEqual(set(services), {"caddy", "axottle-domain-gate"})
        self.assertEqual(set(services["caddy"]), {"volumes"})
        override = services["caddy"]["volumes"][0]
        self.assertEqual(override["target"], "/etc/caddy/Caddyfile")
        self.assertEqual(override["source"], "./.partner-edge/Caddyfile")
        gate = services["axottle-domain-gate"]
        self.assertEqual(gate["image"], base["page"]["image"])
        self.assertEqual(gate["entrypoint"] + gate["command"], ["/opt/edge/axottle", "franchise-gate"])
        self.assertEqual(gate["user"], "65532:65532")
        self.assertEqual(gate["healthcheck"]["test"], ["CMD", "node", "/opt/edge/health.cjs"])
        self.assertEqual(gate["environment"], {
            "AXOTTLE_FRANCHISE_EDGE": "/opt/edge/edge.json",
            "AXOTTLE_FRANCHISE_GATE": "/opt/edge/gate.json",
            "SSL_CERT_FILE": "/opt/edge/ca.pem",
        })
        mount = gate["volumes"][0]
        self.assertEqual(mount["target"], "/opt/edge")
        self.assertEqual(mount["source"], "./.partner-edge/gateway")
        self.assertTrue(mount["read_only"])
        for field in ("ports", "network_mode", "env_file", "privileged"):
            self.assertNotIn(field, gate)

    @patch("partner_edge.subprocess.run")
    def test_activate_rechecks_inputs_package_and_credentials_before_compose(self, run):
        stage = self.stage()
        for path, old, new in [
            (self.page, b"fixture-token", b"changed-token"),
            (self.page, b"/sub/", b"/other/"),
            (self.page, b"remna.", b"other."),
            (self.root / ".env", b"sub.", b"other."),
            (self.root / "Caddyfile", b"page:3010", b"page:3011"),
            (self.root / "compose.yml", b"page:", b"changed:"),
            (stage / "Caddyfile", b"on_demand", b"changed"),
            (stage / "compose.override.yaml", b"franchise-gate", b"changed-command"),
            (stage / "gateway/axottle", b"fixture", b"changed"),
            (stage / "gateway/gate.json", b"core.", b"other."),
            (stage / "gateway/page.token", b"fixture-token", b"changed-token"),
            (stage / "gateway/edge.json", b"x", b"y"),
        ]:
            with self.subTest(path=path.name):
                original = path.read_bytes()
                mode = path.stat().st_mode & 0o777
                self.assertIn(old, original)
                path.chmod(0o600)
                path.write_bytes(original.replace(old, new))
                path.chmod(mode)
                with self.assertRaises(edge.SetupError):
                    edge.activate(self.root)
                path.chmod(0o600)
                path.write_bytes(original)
                path.chmod(mode)
        run.assert_not_called()
        self.assertFalse((self.root / "compose.override.yaml").exists())

    @patch("partner_edge.subprocess.run")
    def test_activate_detects_change_during_gateway_startup(self, run):
        self.stage()
        def mutate(command, **kwargs):
            if command[-1] == "axottle-domain-gate":
                self.page.write_text(self.page.read_text().replace("fixture-token", "new-token"))
        run.side_effect = mutate
        with self.assertRaises(edge.SetupError):
            edge.activate(self.root)
        self.assertEqual(run.call_args.args[0][-1], "axottle-domain-gate")
        self.assertFalse((self.root / "compose.override.yaml").exists())

    @patch("partner_edge.subprocess.run")
    def test_activate_preserves_running_caddy_on_failed_gateway_health(self, run):
        self.stage()
        run.side_effect = [None, None, subprocess.CalledProcessError(1, "gateway")]
        with self.assertRaises(subprocess.CalledProcessError):
            edge.activate(self.root)
        self.assertEqual(run.call_args.args[0][-1], "axottle-domain-gate")
        self.assertIn("--wait", run.call_args.args[0])
        self.assertFalse((self.root / "compose.override.yaml").exists())

    @patch("partner_edge.subprocess.run")
    def test_failed_proxy_restart_returns_to_original_compose_file(self, run):
        self.stage()
        run.side_effect = [None, None, None, subprocess.CalledProcessError(1, "caddy"), None]
        with self.assertRaises(subprocess.CalledProcessError):
            edge.activate(self.root)
        self.assertFalse((self.root / "compose.override.yaml").exists())
        rollback = run.call_args.args[0]
        self.assertEqual(rollback.count("-f"), 1)
        self.assertEqual(rollback[-1], "caddy")
        self.assertNotIn("fixture-token", str(run.call_args_list))

    @patch("partner_edge.subprocess.run")
    def test_activate_only_once(self, run):
        staged = self.stage()
        edge.activate(self.root)
        self.assertTrue((self.root / "compose.override.yaml").samefile(staged / "compose.override.yaml"))
        self.assertEqual([x.args[0][-1] for x in run.call_args_list[-2:]], ["axottle-domain-gate", "caddy"])
        with self.assertRaises(edge.SetupError):
            edge.activate(self.root)


if __name__ == "__main__":
    unittest.main()
