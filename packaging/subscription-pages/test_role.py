import hashlib
import json
import os
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

import role


class SubscriptionRole(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        root = Path(tmp.name)
        self.public = dict(Domain="sub.example.org", Origin="1.1.1.1", Target="8.8.8.8", Prefix="sub")
        self.cfg = dict(self.public, PanelURL="https://panel.example.org", Token="private-fixture",
                        HorizonSHA256=hashlib.sha256(b"web").hexdigest())
        self.file = root / "config"
        self.file.write_text(json.dumps(self.cfg))
        self.file.chmod(0o600)
        self.installed = root / "inventory"
        self.state = b"inactive"
        self.starts = 0

        def systemctl(*args):
            if args == ("start", "--no-block"):
                self.starts += 1
                self.state = b"activating"
                return b""
            if args == ("show", "-p", "LoadState", "--value"):
                return b"loaded"
            self.assertEqual(args, ("show", "-p", "ActiveState", "--value"))
            return self.state

        self.enterContext(patch.multiple(role, CONFIG=self.file, INVENTORY=self.installed, systemctl=systemctl))
        self.execute = self.enterContext(patch.object(os, "execve"))
        self.package = self.enterContext(patch.object(role, "check_package"))

    def test_only_status_is_returned_while_running(self):
        for action, expected in (("check", "staged"), ("install", "running"), ("check", "running"),
                                 ("install", "running"), ("update", "running")):
            self.assertEqual(role.handle(action), dict(self.public, Installation=expected))
        self.assertEqual(self.starts, 1)
        self.state = b"failed"
        self.assertEqual(role.handle("check"), dict(self.public, Installation="failed"))
        self.assertEqual(role.handle("install"), dict(self.public, Installation="running"))
        self.assertEqual(self.starts, 2)
        self.execute.assert_not_called()

    def test_delegates_only_bound_target(self):
        with self.assertRaises(ValueError):
            role.handle("update")
        self.installed.write_text(json.dumps(dict(self.public, Role="origin")))
        for action in ("", "start", "move", "rollback", "check", "update", "install", "install --force"):
            with self.assertRaises(ValueError):
                role.handle(action)
        self.assertEqual(self.starts, 0)
        self.execute.assert_not_called()
        self.installed.write_text(json.dumps(dict(self.public, Role="target", Probe="/_axottle_probe_204")))
        for action in ("check", "update"):
            role.handle(action)
            program, argv, env = self.execute.call_args.args
            self.assertEqual(program, "/usr/bin/python3")
            self.assertEqual(argv, ["python3", "-I", "-B", str(role.CONTROL)])
            self.assertEqual(env["SSH_ORIGINAL_COMMAND"], action)
            self.assertNotIn(self.cfg["Token"], str(env))

    def test_does_not_run_on_invalid_inventory(self):
        self.file.chmod(0o644)
        with self.assertRaises(Exception):
            role.handle("install")
        self.assertEqual(self.starts, 0)
        self.execute.assert_not_called()

    def test_partial_kit_is_not_staged(self):
        self.package.side_effect = FileNotFoundError()
        for action in ("check", "install"):
            with self.assertRaises(FileNotFoundError):
                role.handle(action)
        self.assertEqual(self.starts, 0)
        self.execute.assert_not_called()
