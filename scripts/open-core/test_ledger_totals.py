"""Synthetic, local comparison tests. No SQL or database process is executed."""
from contextlib import redirect_stderr, redirect_stdout
from copy import deepcopy
from importlib.util import module_from_spec, spec_from_file_location
from io import BytesIO, StringIO
import json
import os
from pathlib import Path
import re
import stat
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import MagicMock, patch


ROOT = Path(__file__).with_name("rehearsal")
SPEC = spec_from_file_location("check_totals", ROOT / "check_totals.py")
check = module_from_spec(SPEC)
SPEC.loader.exec_module(check)

# Independent installation totals for rehearsal/seed.sql at its creation time.
EXAMPLE = {
    "version": 1, "hold_at": 1800000000,
    "currencies": [
        {"currency": "RUB", "orders": 5, "payouts": 5, "charged": 480000, "discount": 20000,
         "returned": 109001, "platform": 195000, "earned": 175999, "waiting": 50000,
         "reserved": 15000, "paid": 30000, "cancelled": 30000, "available": 80999},
        {"currency": "XTR", "orders": 5, "payouts": 3, "charged": 1550, "discount": 0,
         "returned": 200, "platform": 675, "earned": 675, "waiting": 225,
         "reserved": 40, "paid": 100, "cancelled": 50, "available": 310},
    ],
}


class CompareTotals(unittest.TestCase):
    def setUp(self):
        work = tempfile.TemporaryDirectory()
        self.addCleanup(work.cleanup)
        self.before = Path(work.name) / "private-before.json"
        self.after = Path(work.name) / "private-after.json"
        for path in (self.before, self.after):
            path.write_text(json.dumps(EXAMPLE), encoding="ascii")
            path.chmod(0o600)

    def result(self, want, other=None):
        output = StringIO()
        with redirect_stdout(output), redirect_stderr(output):
            code = check.main([self.before, other or self.after])
        self.assertEqual(code, want)
        # Neither the JSON, the differing field, the amount nor a path may leak.
        self.assertEqual(output.getvalue().strip(), {
            0: "Partner totals match.",
            1: "Partner totals differ.",
            2: "Cannot compare snapshots. Check files, permissions, format and hold time.",
        }[want])

    def test_numeric_snapshot_and_order_independence(self):
        other = deepcopy(EXAMPLE)
        other["currencies"].reverse()
        self.after.write_text(json.dumps(other, sort_keys=True))
        self.after.chmod(0o400)
        self.result(0)

    def test_count_discount_and_small_money_changes(self):
        for field in ("cancelled", "discount", "orders", "payouts", "waiting", "paid", "reserved"):
            doc = deepcopy(EXAMPLE)
            rub = doc["currencies"][0]
            rub[field] += 1
            if field in ("waiting", "reserved", "paid"):
                rub["available"] -= 1
            self.after.write_text(json.dumps(doc))
            with self.subTest(field=field):
                self.result(1)

    def test_absent_currency_and_distinct_hold_clock(self):
        doc = deepcopy(EXAMPLE)
        doc["currencies"].pop()
        self.after.write_text(json.dumps(doc))
        self.result(1)
        self.after.write_text(json.dumps(dict(EXAMPLE, hold_at=EXAMPLE["hold_at"] + 1)))
        self.result(2)

    def test_negative_available_after_a_return_is_valid(self):
        doc = deepcopy(EXAMPLE)
        rub = doc["currencies"][0]
        rub.update(paid=130000, available=-19001)
        self.after.write_text(json.dumps(doc))
        self.result(1)

    def test_no_loss_of_single_units_above_javascript_safe_integer(self):
        doc = deepcopy(EXAMPLE)
        doc["currencies"][0]["cancelled"] = 2**53
        self.before.write_text(json.dumps(doc))
        doc["currencies"][0]["cancelled"] += 1
        self.after.write_text(json.dumps(doc))
        self.result(1)

    def test_invalid_balances_are_not_a_match_even_if_identical(self):
        for field, value in (("reserved", -1), ("available", 80998), ("charged", 480001),
                             ("orders", 0), ("payouts", 0), ("orders", True), ("paid", "30000"),
                             ("cancelled", 10**38), ("cancelled", 30000.0), ("cancelled", float("nan")),
                             ("currency", "private-unknown"), ("currency", "XTR")):
            doc = deepcopy(EXAMPLE)
            doc["currencies"][0][field] = value
            for path in (self.before, self.after):
                path.write_text(json.dumps(doc))
            with self.subTest(field=field):
                self.result(2)

    def test_reject_empty_unexpected_duplicate_or_non_json_material(self):
        text = json.dumps(EXAMPLE)
        samples = ["", "[]", "null", "{}{}", "[0]", "private-input", text + text, "[" * 1800,
                   text.replace('"version":', '"version": 1, "version":'),
                   text.replace('"orders":', '"orders": 5, "orders":'),
                   text.replace('"orders":', '"actor": "private-value", "orders":'),
                   text.replace('"orders": 5,', ''), text + " " * check.LIMIT]
        for patch in ({"version": True}, {"version": 2}, {"hold_at": 0}, {"hold_at": True},
                      {"currencies": []}, {"currencies": [None]}, {"id": "private-value"}):
            samples.append(json.dumps(dict(EXAMPLE, **patch)))
        for sample in samples:
            self.after.write_text(sample)
            self.result(2)
        self.after.write_bytes(b"\xff")
        self.result(2)

    def test_only_distinct_private_regular_files(self):
        self.result(2, self.before)
        self.after.chmod(0o640)
        self.result(2)
        self.after.unlink()
        self.result(2)
        self.after.symlink_to(self.before)
        self.result(2)
        self.after.unlink()
        os.link(self.before, self.after)
        self.result(2)
        self.after.unlink()
        os.mkfifo(self.after, 0o600)
        self.result(2)

    def test_query_is_static_single_read_and_projection_is_explicit(self):
        # A guard on the checked-in query, not an SQL validator for external inputs.
        sql = re.sub(r"--[^\n]*", "", (ROOT / "ledger_totals.sql").read_text()).strip()
        self.assertTrue(sql.startswith("WITH ") and sql.endswith(";"))
        self.assertEqual(sql.count(";"), 1)
        self.assertNotIn("\\", sql)
        self.assertNotRegex(sql, r"(?i)\b(update|insert|delete|drop|copy|call|execute|into|alter)\b")
        self.assertEqual(set(re.findall(r"public\.(\w+)", sql)), {
            "franchise_splits", "franchise_orders", "franchise_reversals", "franchise_payouts",
        })
        self.assertNotRegex(sql, r"(?i)\b(contact|actor|chat|reference|promo_code|external_id|invoice_url)\b")
        self.assertEqual(sql.count(":'hold_at'::bigint"), 2)
        projection = sql.split("SELECT json_build_object(", 1)[1].split("FROM totals", 1)[0]
        self.assertEqual(set(re.findall(r"'(\w+)'\s*,", projection)),
                         set(EXAMPLE) | set(EXAMPLE["currencies"][0]))


class ComparePartners(unittest.TestCase):
    def setUp(self):
        private = tempfile.TemporaryDirectory()
        self.addCleanup(private.cleanup)
        self.directory = private.name
        self.args = ["--local", self.directory, "axottle_rehearsal_" + "a" * 16,
                     "axottle_rehearsal_" + "b" * 16, str(EXAMPLE["hold_at"])]
        self.socket = SimpleNamespace(st_mode=stat.S_IFSOCK | 0o700, st_uid=os.geteuid())
        self.first = dict.fromkeys(check.COLUMNS, 0)
        self.first.update(valid=True, service="private-a", beneficiary=2**53, currency="RUB",
                          entry_id="private-1", state="paid", payouts=1, paid=30000, available=-30000,
                          reversal_count=0, reversal_key=None, reversal_amount=None)
        self.second = dict(self.first, beneficiary=2**53 + 1, entry_id="private-2", paid=30001, available=-30001)
        self.sale = dict(self.first, state="delivered", payouts=0, paid=0, orders=1, charged=90000,
                         discount=10000, platform=50000, earned=40000, available=40000)

    @staticmethod
    def stream(*rows):
        return b"".join(json.dumps(row).encode() + b"\n" for row in rows)

    def result(self, want, *responses, args=None, exit_status=0):
        children = []
        for i, data in enumerate(responses):
            child = MagicMock()
            child.__enter__.return_value = child
            child.stdout = BytesIO(data)
            child.wait.return_value = exit_status if i == 0 else 0
            children.append(child)
        output = StringIO()
        with patch.object(Path, "lstat", return_value=self.socket), \
                patch.object(check.subprocess, "Popen", side_effect=children) as start, \
                redirect_stdout(output), redirect_stderr(output):
            code = check.main(args or self.args)
        self.assertEqual(code, want)
        self.assertEqual(start.call_count, len(children))
        self.assertEqual(output.getvalue().strip(), (
            "Partner balances match.", "Partner balances differ.", "Cannot compare local partner balances."
        )[want])
        return list(zip(children, start.call_args_list))

    def test_scoped_read_only_psql_consumes_only_checked_in_query(self):
        rows = self.stream(self.first, self.second)
        inherited = dict(PGSERVICE="outside", PGHOSTADDR="192.0.2.1", PGPASSWORD="private",
                         PSQLRC="outside", PGOPTIONS="private")
        with patch.dict(os.environ, inherited):
            children = self.result(0, rows, rows)
        for database, (child, start) in zip(self.args[2:4], children):
            env = start.kwargs["env"]
            self.assertEqual(env["PGHOST"], str(Path(self.directory).resolve()))
            self.assertEqual((env["PGDATABASE"], env["PGUSER"], env["PGPORT"]), (database, "panel", "5432"))
            self.assertEqual(env["PGPASSFILE"], os.devnull)
            self.assertIn("default_transaction_read_only=on", env["PGOPTIONS"])
            self.assertIn("row_security=off", env["PGOPTIONS"])
            self.assertFalse(any(env.get(k) == v for k, v in inherited.items()))
            self.assertEqual(start.kwargs["stderr"], check.subprocess.DEVNULL)
            args = start.args[0]
            for value in ("-XqAtw", "ON_ERROR_STOP=1", "FETCH_COUNT=128", "hold_at=" + self.args[-1],
                          "expected_db=" + database):
                self.assertIn(value, args)
            sql = child.stdin.write.call_args.args[0].decode()
            self.assertIn("FROM movements", sql)
            self.assertIn('orders, entry_id COLLATE "C"', sql)
            self.assertIn('reversal_key COLLATE "C"', sql)
            self.assertIn("ON sale AND r.order_id = entry_id", sql)
            self.assertIn("sha256(convert_to(nullif(r.reference, ''), 'UTF8'))", sql)
            self.assertEqual(sql.count("r.reference"), 1)
            self.assertNotRegex(sql, r"(?i)\b(actor|contact|chat|promo_code|invoice_url|external_id)\b")
            self.assertNotIn("FROM totals", sql)
            self.assertIn("current_database() = :'expected_db'", sql)
            self.assertIn("inet_server_addr() IS NULL", sql)
            self.assertIn("current_setting('transaction_read_only') = 'on'", sql)
            self.assertEqual(sql.count(";"), 1)
            self.assertNotIn("\\", sql)
            child.wait.assert_called_once()

    def test_swapping_one_unit_between_owners_or_franchises_preserves_totals_but_fails_comparison(self):
        same = dict(self.second, beneficiary=self.first["beneficiary"])
        for second in (self.second, dict(same, service="private-b"), same):
            before = self.first, second
            after = (dict(self.first, paid=second["paid"], available=second["available"]),
                     dict(second, paid=self.first["paid"], available=self.first["available"]))
            for field in check.COLUMNS:
                self.assertEqual(sum(r[field] for r in before), sum(r[field] for r in after))
            self.result(1, self.stream(*before), self.stream(*after))

    def test_equal_totals_for_one_owner_cannot_hide_swapped_order_holds_or_payout_states(self):
        held = dict(self.sale, entry_id="private-2", waiting=40000, available=0)
        reserved = dict(self.first, entry_id="private-2", state="reserved", reserved=15000,
                        paid=0, available=-15000)
        for a, b in ((self.sale, held), (self.first, reserved)):
            before = self.stream(a, b)
            self.result(0, before, before)
            self.result(1, before, self.stream(dict(b, entry_id=a["entry_id"]), dict(a, entry_id=b["entry_id"])))

    def test_order_and_payout_ids_have_separate_namespaces(self):
        pair = self.stream(self.first, self.sale)
        self.result(0, pair, pair)
        self.result(1, pair, self.stream(self.first, dict(self.sale, entry_id="private-2")))
        for bad in (dict(self.first, entry_id=""), dict(self.first, state="reserved"),
                    dict(self.sale, payouts=1, paid=1, available=39999),
                    dict(self.sale, waiting=1, available=39999)):
            self.result(2, self.stream(bad), self.stream(bad))

    def test_changed_key_or_lost_tail(self):
        one = self.stream(self.first)
        self.result(1, one, self.stream(dict(self.first, service="private-b")))
        self.result(1, self.stream(self.first, self.second), one)
        self.result(1, one, self.stream(self.first, self.second))

    def reversals(self, *amounts, entry="private-1"):
        order = dict(self.sale, entry_id=entry, returned=9001, platform=45000, earned=35999,
                     available=35999, reversal_count=len(amounts))
        return [dict(order, reversal_key=f"{i:064x}", reversal_amount=amount)
                for i, amount in enumerate(amounts, 1)]

    def test_partial_refund_swaps_loss_and_reference_changes_at_the_same_total(self):
        first, second = self.reversals(4000, 5001)
        original = self.stream(first, second)
        self.result(0, original, original)
        for rows in (self.reversals(5001, 4000), self.reversals(9001), self.reversals(4000, 5000, 1),
                     [first, dict(second, reversal_key="a" * 64)]):
            with self.subTest(count=len(rows)):
                self.assertEqual(sum(r["reversal_amount"] for r in rows), first["returned"])
                self.result(1, original, self.stream(*rows))
                self.result(1, self.stream(*rows), original)

    def test_order_scopes_the_return_identity_and_status_can_refund_stars(self):
        first = self.reversals(4000, 5001)
        second = self.reversals(5001, 4000, entry="private-2")
        rows = self.stream(self.first, *first, *second)
        self.result(0, rows, rows)
        switched = self.stream(self.first, *self.reversals(5001, 4000),
                               *self.reversals(4000, 5001, entry="private-2"))
        self.result(1, rows, switched)
        refunded = dict(self.sale, state="refunded", currency="XTR", returned=90000,
                        earned=0, available=0, platform=0)
        without = self.stream(refunded)
        with_record = self.stream(dict(refunded, reversal_count=1, reversal_key="a" * 64, reversal_amount=90000))
        self.result(0, without, without)
        self.result(1, with_record, without)

    def test_empty_invalid_or_incomplete_refund_groups_never_pass(self):
        a, b = self.reversals(4000, 5001)
        bad = [(a,), (b, a), (a, a), (a, dict(b, reversal_amount=5002)),
               (a, dict(b, reversal_count=1)), (a, dict(b, discount=0)),
               (dict(self.first, reversal_count=1, reversal_key="a" * 64, reversal_amount=1),),
               (dict(self.sale, reversal_amount=1),), (dict(self.sale, reversal_key="a" * 64),)]
        for key, value in (("reversal_count", True), ("reversal_count", -1), ("reversal_key", None),
                           ("reversal_key", "private-reference"), ("reversal_amount", 0),
                           ("reversal_amount", True), ("reversal_amount", 2**63)):
            bad.append((dict(a, **{key: value}), b))
        for records in bad:
            broken = self.stream(*records)
            self.result(2, broken, broken)
            self.result(2, self.stream(self.sale), broken)

    def test_large_refund_set_is_streamed_and_late_errors_override_mismatch(self):
        rows = self.reversals(*([1] * 1000), 8001)
        raw = self.stream(*rows)
        source = BytesIO(raw)
        stream = check.partner_rows(source)
        next(stream)
        self.assertLessEqual(source.tell(), check.LIMIT)
        self.assertEqual(sum(1 for _ in stream), 1000)
        self.result(0, raw, raw)
        self.result(2, self.stream(*self.reversals(9001)), raw, exit_status=1)

    def test_bad_rows_or_process_failure_override_matches_and_mismatches(self):
        one = self.stream(self.first)
        for bad in (b"", one[:-1], one + one, self.stream(self.second, self.first),
                    self.stream(dict(self.first, beneficiary=True)), self.stream(dict(self.first, valid=False)),
                    self.stream(dict(self.first, currency="private")), self.stream(dict(self.first, paid=0)),
                    b"X" * check.LIMIT + b"\n", b"private\n"):
            self.result(2, bad, bad)
        self.result(2, one, one, exit_status=1)
        self.result(2, one, self.stream(self.second), exit_status=3)
        self.result(2, one, self.stream(self.second) + b"partial")

    def test_reject_remote_or_shared_connection_inputs_before_launch(self):
        for position, supplied in ((1, "postgres://outside"), (1, self.directory + ",outside"),
                                   (2, "host=outside"), (3, "postgres://outside"), (3, self.args[2]),
                                   (4, "0"), (4, "253402300800"), (4, "1; select 1")):
            args = self.args.copy()
            args[position] = supplied
            self.result(2, args=args)
        self.socket.st_mode = stat.S_IFLNK
        self.result(2)
        self.socket.st_mode = stat.S_IFSOCK
        self.socket.st_uid += 1
        self.result(2)
        self.socket.st_uid -= 1
        os.chmod(self.directory, 0o755)
        self.result(2)


if __name__ == "__main__":
    unittest.main()
