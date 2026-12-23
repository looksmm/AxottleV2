import json
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

import control


class ControlTest(unittest.TestCase):
    def setUp(self):
        self.s = {"Target": "192.0.2.9", "Origin": "192.0.2.7", "Domain": "sub.example.org",
                  "Zone": "1" * 32, "Record": "2" * 32, "TokenFile": "/tmp/not-used"}
        self.old, self.new = self.s["Origin"], self.s["Target"]

    @patch("control.os.chdir")
    @patch("control.run")
    def test_installed_page_reports_stopped_and_unhealthy(self, run, _):
        for state, problem in [
            ({"Running": False}, "page_stopped"),
            ({"Running": True}, "page_unhealthy"),
            ({"Running": True, "Health": None}, "page_unhealthy"),
            ({"Running": True, "Health": {"Status": "unhealthy"}}, "page_unhealthy"),
        ]:
            with self.subTest(state=state):
                run.return_value = json.dumps(state)
                self.assertEqual(control.target(self.s, "check"), {"Installed": True, "Problem": problem})

    def test_strict_commands(self):
        for action in ("", "status; reboot", "check", "update", "move new", "monitor"):
            with self.assertRaises(ValueError):
                control.origin(self.s, action)
        with self.assertRaises(ValueError):
            control.target(self.s, "move")

    @patch("control.verify_links", side_effect=ValueError)
    @patch("control.probe")
    @patch("control.cloudflare")
    def test_failed_checks_cannot_write(self, cf, *_):
        cf.return_value = self.old
        with self.assertRaises(ValueError):
            control.origin(self.s, "move")
        cf.assert_called_once_with(self.s)

    @patch("control.verify_links")
    @patch("control.probe")
    @patch("control.cloudflare")
    def test_dns_changes_during_preflight(self, cf, *_):
        cf.side_effect = [self.old, self.new]
        with self.assertRaises(ValueError):
            control.origin(self.s, "move")
        self.assertEqual(len(cf.call_args_list), 2)
        self.assertTrue(all(len(c.args) == 1 for c in cf.call_args_list))

    @patch("control.verify_links")
    @patch("control.probe")
    @patch("control.cloudflare")
    def test_change_and_rollback(self, cf, probe, verify):
        for action, old, new in (("move", self.old, self.new), ("rollback", self.new, self.old)):
            cf.reset_mock()
            cf.side_effect = [old, old, TimeoutError, new, new]
            self.assertEqual(control.origin(self.s, action)["Current"], new)
            verify.assert_called_with(self.s, new)
            self.assertEqual([c.args[1] for c in cf.call_args_list if len(c.args) > 1], [new])

    @patch("control.urlopen")
    @patch("control.Path.read_text", return_value="token")
    def test_shared_managed_and_changed_records(self, _, open_url):
        record = {"id": self.s["Record"], "name": self.s["Domain"], "type": "A",
                  "proxied": False, "content": self.old}
        for records in ([], [record, record], [dict(record, proxied=True)],
                        [dict(record, content="192.0.2.70")], [dict(record, type="CNAME")],
                        [dict(record, id="3" * 32)]):
            open_url.return_value.__enter__.return_value.read.return_value = json.dumps(
                {"success": True, "result": records})
            with self.assertRaises(ValueError):
                control.cloudflare(self.s)
        self.assertTrue(all(c.args[0].get_method()=="GET" for c in open_url.call_args_list))

    def test_stale_monitor_never_reused(self):
        with tempfile.TemporaryDirectory() as folder, patch.object(control, "WATCH", Path(folder)/"check"), \
                patch("control.verify_links") as verify, patch("control.time.time", return_value=1000) as clock:
            control.monitor(self.s)
            self.assertTrue(control.health(self.s)["Healthy"])
            self.assertFalse(control.health(dict(self.s, Target="192.0.2.30")))
            clock.return_value=2000
            self.assertFalse(control.health(self.s))
            verify.side_effect = ValueError
            with self.assertRaises(ValueError):
                control.monitor(self.s)
            self.assertFalse(control.health(self.s)["Healthy"])
