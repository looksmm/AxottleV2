"""The offline compatibility gate must never go green on incomplete input."""
import hashlib
from pathlib import Path
import runpy
from tempfile import TemporaryDirectory
import unittest
from unittest.mock import patch


LAB = runpy.run_path(str(Path(__file__).with_name("check_xray.py")))
MANIFEST = Path(__file__).parent / "xray-lab/darwin-arm64.sha256"


class MatrixTest(unittest.TestCase):
    def test_baseline(self):
        body = MANIFEST.read_text(encoding="ascii")
        sums = LAB["manifest"](body)
        self.assertTrue(LAB["BASELINE"] <= sums.keys())
        first = body.splitlines()[0]
        for invalid in [body + first, body.replace(first, ""), body.replace("xray-", "../xray-"), ""]:
            with self.assertRaises(ValueError):
                LAB["manifest"](invalid)

    def test_platform(self):
        for system, arch, manifest in [("Darwin", "arm64", "darwin-arm64"),
                                       ("Linux", "aarch64", "linux-arm64"),
                                       ("Linux", "x86_64", "linux-amd64")]:
            with patch("platform.system", return_value=system), patch("platform.machine", return_value=arch):
                path = LAB["local_checksums"]()
                self.assertEqual(path.name, manifest + ".sha256")
                self.assertTrue(LAB["BASELINE"] <= LAB["manifest"](path.read_text(encoding="ascii")).keys())

    @patch("subprocess.check_output")
    def test_all_hashes_before_execution(self, execute):
        with TemporaryDirectory() as root:
            base = Path(root)
            work = base / "stage"
            work.mkdir()
            for name in ("26.3.27", "26.12.31"):
                (base / ("xray-" + name)).write_bytes(b"fixture")
            with self.assertRaisesRegex(ValueError, "SHA-256"):
                LAB["stage"](base, work, {"26.3.27": hashlib.sha256(b"fixture").hexdigest(),
                                          "26.12.31": "0" * 64})
        execute.assert_not_called()

    def test_omitted_and_skipped(self):
        events = [{"Test": name, "Action": "pass"} for name in LAB["CASES"] | LAB["REQUIRED_SUBTESTS"]]
        validate = LAB["verify_events"]
        self.assertEqual(validate(events, LAB["CASES"]), len(events))
        with self.assertRaisesRegex(ValueError, "missing"):
            validate(events, LAB["CASES"] | {"TestXrayMobileIdle"})
        with self.assertRaisesRegex(ValueError, "missing"):
            validate([e for e in events if not e["Test"].endswith("xhttp-tls-stream-up")], LAB["CASES"])
        for action in ["skip", "fail"]:
            with self.assertRaisesRegex(ValueError, action):
                validate(events + [{"Test": "TestXrayTransitAndProxyOutbounds/parser",
                                    "Action": action}], LAB["CASES"])


if __name__ == "__main__":
    unittest.main()
