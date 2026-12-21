"""Negative checks for the rehearsal itself. No postgres or network access."""
import importlib.util
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import Mock, patch

SOURCE = Path(__file__).with_name("rehearsal") / "run.py"
SPEC = importlib.util.spec_from_file_location("rehearsal", SOURCE)
lab = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(lab)


class RehearsalChecks(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.live = self.root / "live"
        self.live.mkdir()
        (self.live / "core.env").write_text("AXOTTLE_PORT=18080")
        (self.live / "data").mkdir()
        (self.live / "data/secret.key").write_text("test-only")

    def snapshot(self):
        def dump(tool, *args, **kwargs):
            if tool == "pg_dump":
                args[args.index("--file") + 1].write_bytes(b"fixture")

        with patch.object(lab, "command", side_effect=dump):
            return lab.snapshot(self.root, {}, self.live)

    def test_incomplete_copy_does_not_authorize_upgrade(self):
        with patch.object(lab.shutil, "copytree", side_effect=lambda src, dst: dst.mkdir()):
            with self.assertRaisesRegex(RuntimeError, "backup files differ"):
                self.snapshot()

    @patch.object(lab, "snapshot_totals")
    @patch.object(lab, "sql")
    def test_comparison_crash_is_not_a_detected_mismatch(self, _sql, _totals):
        cluster = Mock()
        cluster.create.return_value = {"PGDATABASE": "swapped"}
        db = {"PGHOST": "local", "PGDATABASE": "candidate"}
        for code, output, errors in [(1, "", "Traceback"), (1, "", ""),
                                     (1, "Partner balances differ.", "unexpected stderr"),
                                     (2, "Partner balances differ.", "")]:
            failure = subprocess.CalledProcessError(code, "check", output=output, stderr=errors)
            with self.subTest(code=code, output=output, errors=errors), patch.object(
                    lab, "command", side_effect=["Partner balances match.", "", failure]):
                with self.assertRaisesRegex(RuntimeError, "failed to compare partner data"):
                    lab.compare_distribution(self.root, cluster, db, {"PGDATABASE": "restored"}, 1)
        with patch.object(lab, "command", return_value=""):
            with self.assertRaisesRegex(RuntimeError, "recovery was not confirmed"):
                lab.compare_distribution(self.root, cluster, db, {"PGDATABASE": "restored"}, 1)

    def test_changed_dump_stops_before_creating_database(self):
        snapshot = self.snapshot()
        (self.root / "backup/db.dump").write_bytes(b"truncated")
        cluster = Mock()
        with self.assertRaisesRegex(RuntimeError, "backup changed"):
            lab.restore(self.root, cluster, snapshot)
        cluster.create.assert_not_called()

    def test_privacy_and_file_types_are_part_of_inventory(self):
        inventory = lab.inventory(self.live)
        key = self.live / "data/secret.key"
        key.chmod(0o600 if key.stat().st_mode & 0o077 else 0o644)
        self.assertNotEqual(lab.inventory(self.live), inventory)
        (self.live / "link").symlink_to(key)
        with self.assertRaisesRegex(RuntimeError, "file type"):
            lab.inventory(self.live)

    def test_wrong_live_database_is_detected_by_api(self):
        with patch.object(lab, "request", return_value=({"name": "new"}, "")):
            with self.assertRaisesRegex(RuntimeError, "wrong database"):
                lab.check_name("saved")

    def test_status_200_alone_does_not_prove_a_web_page_loaded(self):
        with patch.object(lab, "HTTPConnection") as conn:
            response = conn.return_value.getresponse.return_value
            response.status = 200
            for mime, data in [("application/json", b"{}"), ("text/html", b"<html>not found</html>")]:
                response.getheader.return_value = mime
                response.read.return_value = data
                with self.assertRaisesRegex(RuntimeError, "invalid Web page"):
                    lab.request("/login/", page=True)

    def test_api_cannot_drop_a_currency_or_mix_recipients(self):
        rows = [{"service": service, "currency": c, "beneficiary": "1", "earned": 20,
                 "waiting": 2, "paid": 3, "reserved": 0, "available": 15}
                for service in ("north", "south") for c in ("RUB", "XTR")]
        for changed in ("missing", "owner", "amount"):
            def response(path, headers):
                service = path.split("=")[-1]
                result = [{"Currency": c, "Beneficiary": "1", "Earned": 20, "Waiting": 2,
                           "Paid": 3, "Reserved": 0, "Available": 15} for c in ("RUB", "XTR")]
                if service == "south":
                    if changed == "missing":
                        result.pop()
                    elif changed == "owner":
                        result[1]["Beneficiary"] = "2"
                    else:
                        result[1]["Available"] = 16
                return {"summary": {"ID": service, "Balances": result}}, ""

            with self.subTest(changed=changed), patch.object(lab, "request", side_effect=response):
                with self.assertRaisesRegex(RuntimeError, "API and database disagree"):
                    lab.check_ledger({}, rows)


if __name__ == "__main__":
    unittest.main()
