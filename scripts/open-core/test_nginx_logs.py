"""Nonprivileged regression checks for the external WebSocket installer."""
import importlib.util
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

source = Path(__file__).resolve().parents[2] / "internal/flowtools/nginx_logs.py"
spec = importlib.util.spec_from_file_location("nginx_logs", source)
tool = importlib.util.module_from_spec(spec)
spec.loader.exec_module(tool)
HOST = "site.example.org"
WS = """    location = /events {
        if ($request_method != GET) { return 405; }
        if ($http_upgrade !~* "^websocket$") { return 426; }
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection "upgrade";
        proxy_pass https://origin.example.org;
    }
"""
OTHER = WS.replace("/events", "/events-old")
SITE = """server {
    listen 192.0.2.1:443 ssl;
    server_name site.example.org;
    access_log /var/log/nginx/custom.log combined;
    error_log /var/log/nginx/custom-error.log;
    location / { try_files $uri $uri/ =404; }
""" + WS + OTHER + "}\n"


class LogTests(unittest.TestCase):
    def test_exact_path_only(self):
        new, ip = tool.plan_site(SITE, HOST, 443, ["/events"])
        self.assertEqual("192.0.2.1", ip)
        before, after = SITE.split(WS)
        self.assertTrue(new.startswith(before) and new.endswith(after))
        self.assertEqual(new.count("access_log off;"), 1)
        self.assertEqual(new.count("error_log memory:16k emerg;"), 1)
        self.assertEqual(new.count("return 404;"), 2)
        self.assertEqual((new, ip), tool.plan_site(new, HOST, 443, ["/events"]))

    def test_already_changed_and_fresh_paths(self):
        fresh = "\n".join(line for line in WS.split("\n") if "if (" not in line)
        legacy = WS.replace("return 405", "return 404").replace("return 426", "return 404")
        legacy = legacy.replace("    proxy_pass", "    access_log off;\n        proxy_pass")
        site = SITE.replace(WS, legacy).replace(OTHER, fresh.replace("/events", "/events-old"))
        paths = ["/events", "/events-old"]
        new, _ = tool.plan_site(site, HOST, 443, paths)
        self.assertEqual(new.count("access_log off;"), 2)
        self.assertEqual(new.count("return 404;"), 4)
        self.assertEqual(new, tool.plan_site(new, HOST, 443, paths)[0])

    def test_isolate_servers_ports_and_similar_locations(self):
        others = SITE.replace(HOST, "second.example.org") + SITE.replace(":443", ":8443")
        new, _ = tool.plan_site(others + SITE, HOST, 443, ["/events"])
        self.assertTrue(new.startswith(others))
        self.assertIn(OTHER, new)
        for bad in [SITE + SITE, SITE.replace(WS, WS + WS), SITE.replace("location =", "location"),
                    SITE.replace("$http_upgrade;", "$other;"), SITE.replace("Connection", "X-Test"),
                    SITE.replace("return 405;", "return 401;"), SITE.replace("proxy_pass", "auth_request"),
                    SITE.replace("proxy_pass", "access_log /var/log/security.log;\n        proxy_pass"),
                    SITE.replace("server_name", "proxy_set_header"), SITE.replace(":443", ":8443")]:
            with self.subTest(bad=bad), self.assertRaises(RuntimeError):
                tool.plan_site(bad, HOST, 443, ["/events"])
        for paths in [[], ["/"], ["/events", "/missing"], ["/events/../login"], ["/events#"], ["//test"]]:
            with self.subTest(paths=paths), self.assertRaises(RuntimeError):
                tool.plan_site(SITE, HOST, 443, paths)

    def test_refuse_shared_server_blocks(self):
        def extra(directive):
            return SITE.replace("    server_name", "    " + directive + "\n    server_name")

        for directive in ["listen 80;", "listen [::]:8443 ssl;", "listen 8443 ssl;",
                          "server_name another.example.org;", "error_page 404 /missing;"]:
            with self.subTest(directive=directive), self.assertRaises(RuntimeError):
                tool.plan_site(extra(directive), HOST, 443, ["/events"])
        site = extra("listen [::]:443 ssl;")
        self.assertIn("listen [::]:443 ssl;", tool.plan_site(site, HOST, 443, ["/events"])[0])

    def test_failed_reload_and_concurrent_edit(self):
        for concurrent in [False, True]:
            with self.subTest(concurrent=concurrent), tempfile.TemporaryDirectory() as work:
                root = Path(work)
                conf = root / HOST
                conf.write_text("before")
                conf.chmod(0o640)
                backup = root / "backup"
                backup.mkdir()
                with patch.object(tool.tempfile, "mkdtemp", return_value=backup), \
                     patch.object(tool, "reload_site", side_effect=[RuntimeError("test"), None]) as reload:
                    if concurrent:
                        conf.write_text("edited")
                    with self.assertRaises(RuntimeError):
                        tool.apply(conf, "before", "after", "123", "192.0.2.1", ["/events"])
                    self.assertEqual(conf.read_text(), "edited" if concurrent else "before")
                    self.assertEqual(conf.stat().st_mode & 0o777, 0o640)
                    self.assertEqual(reload.call_count, 0 if concurrent else 2)
                    self.assertEqual((backup / HOST).read_text(), "before")


if __name__ == "__main__":
    unittest.main()
