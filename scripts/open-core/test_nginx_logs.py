"""Nonprivileged regression checks for the downloadable, single-site installer."""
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
PLAIN = "http {\n    access_log /var/log/nginx/access.log;\n}\n"
DUMP = f"""# configuration file /etc/nginx/nginx.conf:
{PLAIN}
# configuration file /etc/nginx/mime.types:
# configuration file /etc/nginx/sites-enabled/{HOST}:
server {{
    listen 192.0.2.1:443 ssl;
    server_name {HOST};
}}
"""


class LogTests(unittest.TestCase):
    def test_only_access_log_changed(self):
        new, ip = tool.inspect_config(PLAIN, DUMP, HOST, 443)
        self.assertEqual("192.0.2.1", ip)
        self.assertEqual(PLAIN.replace("access.log;", "access.log combined buffer=4k flush=1s;"), new)
        self.assertEqual((new, ip), tool.inspect_config(new, DUMP.replace(PLAIN, new), HOST, 443))

    def test_refuse_shared_or_custom_settings(self):
        for extra in ("server { server_name second.org; }", "server {}", "access_log off;",
                      "# configuration file /etc/nginx/conf.d/test.conf:", "error_log /dev/null;"):
            with self.subTest(extra=extra), self.assertRaises(RuntimeError):
                tool.inspect_config(PLAIN, DUMP + extra, HOST, 443)
        with self.assertRaises(RuntimeError):
            tool.inspect_config(PLAIN, DUMP, HOST, 8443)
        with self.assertRaises(RuntimeError):
            tool.inspect_config(PLAIN.replace("log;", "log custom;"), DUMP, HOST, 443)

    def test_failed_reload_and_concurrent_edit(self):
        for concurrent in [False, True]:
            with self.subTest(concurrent=concurrent), tempfile.TemporaryDirectory() as work:
                root = Path(work)
                conf = root / "nginx.conf"
                conf.write_text("before")
                conf.chmod(0o640)
                backup = root / "backup"
                backup.mkdir()
                with patch.object(tool, "CONF", conf), patch.object(tool.tempfile, "mkdtemp", return_value=backup), \
                     patch.object(tool, "reload_site", side_effect=[RuntimeError("test"), None]) as reload:
                    if concurrent:
                        conf.write_text("edited")
                    with self.assertRaises(RuntimeError):
                        tool.apply("before", "after", "123", "192.0.2.1")
                    self.assertEqual(conf.read_text(), "edited" if concurrent else "before")
                    self.assertEqual(conf.stat().st_mode & 0o777, 0o640)
                    self.assertEqual(reload.call_count, 0 if concurrent else 2)
                    self.assertEqual((backup / "nginx.conf").read_text(), "before")


if __name__ == "__main__":
    unittest.main()
