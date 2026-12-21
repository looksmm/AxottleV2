"""Negative checks for the rehearsal itself. No postgres or network access."""
import importlib.util
import io
from contextlib import redirect_stdout
from pathlib import Path
import subprocess
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import Mock, patch

SOURCE = Path(__file__).with_name("rehearsal") / "run.py"
SPEC = importlib.util.spec_from_file_location("rehearsal", SOURCE)
lab = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(lab)


class CandidateChecks(unittest.TestCase):
    """Simulate the verifier and the signed installer's read-only check."""

    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.target = self.root / "live/axottle"
        self.target.parent.mkdir()
        self.target.write_bytes(b"baseline")
        self.original = lab.digest(self.target)
        self.args = SimpleNamespace(after=self.root / "package.tar.gz", after_commit="a" * 40,
                                    index=self.root / "index", installed_sequence=7, sequence=9)
        self.args.after.write_bytes(b"fixture")
        self.key = self.root / "trusted.pem"
        self.binary = self.root / "candidate/axottle"
        self.rejection = subprocess.CalledProcessError(
            1, "verify-set", stderr="release_bundle: expected a newer release sequence\n")
        self.report = (f"verify-set arch={lab.ARCH} commit={self.args.after_commit} "
                       f"sha256={lab.digest(self.args.after)} sequence=9")
        self.check = "AxottleV2 dev archive checksums OK"

    def verify(self, *cmd):
        self.assertEqual(self.target.read_bytes(), b"baseline")
        if cmd[0] == "bash":
            self.assertEqual(cmd, ("bash", self.binary.parent / "install.sh", "--check"))
            return self.check
        self.assertEqual(cmd[:4], (lab.sys.executable, "-I", lab.HERE.parent / "release_bundle.py", "verify-set"))
        options = dict(zip(cmd[4::2], cmd[5::2]))
        destination = options.pop("--output")
        number = options.pop("--installed-sequence")
        self.assertEqual(options, {"--archive": self.args.after, "--index": self.args.index,
                                   "--arch": lab.ARCH, "--commit": self.args.after_commit, "--key": self.key})
        if number == "9":
            self.assertEqual(destination, self.root / "rejected")
            raise self.rejection
        self.assertEqual(number, "7")
        self.assertEqual(destination, self.binary.parent)
        destination.mkdir()
        self.binary.write_bytes(b"candidate")
        self.binary.chmod(0o755)
        return self.report

    def update(self):
        with redirect_stdout(io.StringIO()):
            return lab.stage_update(self.args, self.root, self.key, self.original)

    def test_only_verified_sequence_replaces_executable(self):
        with patch.object(lab, "command", side_effect=self.verify) as calls:
            result = self.update()
        self.assertEqual(calls.call_count, 3)
        self.assertEqual(self.target.read_bytes(), b"candidate")
        self.assertEqual(result, lab.digest(self.target))
        self.assertEqual(self.target.stat().st_mode & 0o777, 0o755)

    def test_invalid_transition_stops_before_baseline_or_cluster(self):
        cluster = Mock()
        for before, after in ((-1, 1), (7, 7), (7, 6), (7, 1000000)):
            self.args.installed_sequence, self.args.sequence = before, after
            with self.subTest(before=before, after=after), self.assertRaisesRegex(RuntimeError, "transition"):
                lab.rehearse(self.args, self.root, cluster)
        cluster.start.assert_not_called()

    def test_signature_error_or_crash_is_not_a_replay_rejection(self):
        for result in ("success", subprocess.CalledProcessError(1, "verify-set", stderr="invalid signature"),
                       subprocess.CalledProcessError(2, "verify-set", stderr=self.rejection.stderr),
                       subprocess.CalledProcessError(1, "verify-set", output="output", stderr=self.rejection.stderr)):
            with self.subTest(result=result), patch.object(lab, "command", side_effect=[result]):
                with self.assertRaisesRegex(RuntimeError, "replay protection|sequence was accepted"):
                    self.update()
                self.assertEqual(self.target.read_bytes(), b"baseline")
        (self.root / "rejected").mkdir()
        with patch.object(lab, "command", side_effect=self.verify), self.assertRaisesRegex(RuntimeError, "replay changed"):
            self.update()

    def test_wrong_report_stops_before_running_extracted_files(self):
        for bad in (self.report.replace("sequence=9", "sequence=8"),
                    self.report.replace(self.args.after_commit, "b" * 40),
                    self.report.replace(lab.digest(self.args.after), "0" * 64), ""):
            with self.subTest(report=bad), patch.object(lab, "command", side_effect=[self.rejection, bad]):
                with self.assertRaisesRegex(RuntimeError, "unexpected verified release"):
                    self.update()
                self.assertEqual(self.target.read_bytes(), b"baseline")

    def test_unpack_or_copy_failure_keeps_previous_executable(self):
        with patch.object(lab, "command", side_effect=[self.rejection, self.report]):
            with self.assertRaisesRegex(RuntimeError, "candidate executable"):
                self.update()
        with patch.object(lab, "command", side_effect=self.verify):
            with patch.object(self, "check", ""), self.assertRaisesRegex(RuntimeError, "checksums"):
                self.update()
            self.binary.unlink()
            self.binary.parent.rmdir()
            with patch.object(lab.shutil, "copyfileobj"), self.assertRaisesRegex(RuntimeError, "binary changed"):
                self.update()
        self.assertEqual(self.target.read_bytes(), b"baseline")
        self.assertEqual(list(self.root.rglob("pending")), [])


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

    def test_agent_requires_new_observations(self):
        baseline = "2026-12-01T10:00:00Z"
        for value in (None, baseline, "2026-12-01T11:00:00+01:00", "2026-12-01T09:59:59Z"):
            self.assertFalse(lab.newer_observation(baseline, value))
        self.assertTrue(lab.newer_observation(baseline, "2026-12-01T10:00:00.000001Z"))

    def test_changed_agent_identity_stops_before_starting_candidate(self):
        home = self.root / "node"
        home.mkdir()
        state, policy = home / "state.json", home / "policy.json"
        for path in (state, policy):
            path.write_text("test-only")
            path.chmod(0o600)
        previous = ("same-id", "before", lab.digest(state), lab.digest(policy))
        result = {"agent": {"id": "same-id", "enrolled_at": "after"}}
        with patch.object(lab, "request", return_value=(result, None)), patch.object(lab.subprocess, "Popen") as run:
            with self.assertRaisesRegex(RuntimeError, "identity changed"):
                lab.exercise_agent(self.root, {}, {}, previous)
            run.assert_not_called()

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

    def test_partial_transfer_cannot_authorize_cold_restore(self):
        snapshot = self.snapshot()
        with patch.object(lab.shutil, "copytree", side_effect=lambda src, dst, **kw: dst.mkdir()):
            with self.assertRaisesRegex(RuntimeError, "transfer incomplete"):
                with lab.detached_backup(self.root, snapshot):
                    self.fail("cold restore started from incomplete backup")
        self.assertEqual(self.root.stat().st_mode & 0o777, 0o700)

    def test_original_directory_available_after_cold_restore_error(self):
        snapshot = self.snapshot()
        with patch.object(lab.os, "access", return_value=False), self.assertRaisesRegex(RuntimeError, "restore failed"):
            with lab.detached_backup(self.root, snapshot) as other:
                self.assertEqual(self.root.stat().st_mode & 0o777, 0)
                self.assertEqual(lab.inventory(other / "backup"), snapshot)
                raise RuntimeError("restore failed")
        self.assertEqual(self.root.stat().st_mode & 0o777, 0o700)
        self.assertEqual(lab.inventory(self.root / "backup"), snapshot)
        self.assertFalse(other.exists())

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
