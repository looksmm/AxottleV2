"""Synthetic, local comparison tests. No SQL or database process is executed."""
from contextlib import redirect_stderr, redirect_stdout
from copy import deepcopy
from importlib.util import module_from_spec, spec_from_file_location
from io import StringIO
import json
import os
from pathlib import Path
import re
import tempfile
import unittest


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


if __name__ == "__main__":
    unittest.main()
