"""The pinned Agent must ship Core's actual delivery files, even when built alone."""
from pathlib import Path
import subprocess
import tempfile
import unittest

import package_agent


class AgentKitTest(unittest.TestCase):
    def test_pinned_kit_and_drift(self):
        horizon = subprocess.check_output(
            ["go", "run", "-mod=readonly", "./cmd/axottle-subscription-page"],
            cwd=package_agent.ROOT,
        )
        with tempfile.TemporaryDirectory() as work:
            stage = Path(work)
            package_agent.stage_agent(stage, horizon)
            kit = stage / "cmd/axottle-agent/deliverykit"
            for name in ("control.py", "refresh.py", "horizon.tar.gz"):
                with self.subTest(name=name):
                    path = kit / name
                    original = path.read_bytes()
                    path.write_bytes(original + b"drift")
                    with self.assertRaisesRegex(SystemExit, "deliverykit/" + name):
                        package_agent.verify_delivery_kit(kit, horizon)
                    path.write_bytes(original)
