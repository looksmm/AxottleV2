"""Compare two local ledger_totals.sql results without printing values or paths."""

import json
import os
import stat
import sys


LIMIT = 4096
COLUMNS = frozenset("orders payouts charged discount returned platform earned waiting "
                    "reserved paid cancelled available".split())
USAGE = "Usage: check_totals.py BEFORE.json AFTER.json"


def require(condition):
    if not condition:
        raise ValueError("invalid ledger snapshot")


def unique_fields(pairs):
    obj = {}
    for key, value in pairs:
        require(key not in obj)
        obj[key] = value
    return obj


def reject_number(_):
    raise ValueError("integer values only")


def validate(raw):
    require(0 < len(raw) <= LIMIT)
    document = json.loads(raw.decode("ascii"), object_pairs_hook=unique_fields,
                          parse_float=reject_number, parse_constant=reject_number)
    require(type(document) is dict and document.keys() == {"version", "hold_at", "currencies"})
    require(type(document["version"]) is int and document["version"] == 1)
    cutoff = document["hold_at"]
    require(type(cutoff) is int and 0 < cutoff < 253402300800)
    rows = document["currencies"]
    require(type(rows) is list and 1 <= len(rows) <= 2)
    totals = {}
    for row in rows:
        require(type(row) is dict and row.keys() == COLUMNS | {"currency"})
        currency = row["currency"]
        require(currency in ("RUB", "XTR") and currency not in totals)
        for field in COLUMNS:
            value = row[field]
            require(type(value) is int and abs(value) < 10**38)
            # A return after a payout can make the available balance negative.
            require(field == "available" or value >= 0)
        require(row["orders"] + row["payouts"] > 0)
        require(row["waiting"] <= row["earned"])
        require(row["charged"] == row["platform"] + row["earned"] + row["returned"])
        require(row["available"] == row["earned"] - row["waiting"] - row["reserved"] - row["paid"])
        if row["orders"]:
            require(row["charged"] >= row["orders"])
        else:
            require(row["charged"] == row["discount"] == 0)
        outgoing = row["reserved"] + row["paid"] + row["cancelled"]
        require(outgoing >= row["payouts"] if row["payouts"] else outgoing == 0)
        totals[currency] = row
    return cutoff, totals


def read_snapshot(path):
    fd = os.open(path, os.O_RDONLY | os.O_NONBLOCK | os.O_NOFOLLOW)
    with os.fdopen(fd, "rb") as stream:
        info = os.fstat(fd)
        require(stat.S_ISREG(info.st_mode) and info.st_uid == os.geteuid())
        require(stat.S_IMODE(info.st_mode) in (0o400, 0o600) and info.st_nlink == 1)
        require(0 < info.st_size <= LIMIT)
        raw = stream.read(LIMIT + 1)
        require(len(raw) == info.st_size)
    epoch, totals = validate(raw)
    return (info.st_dev, info.st_ino), epoch, totals


def main(args):
    if args in (["--help"], ["-h"]):
        print(USAGE)
        return 0
    if len(args) != 2:
        print(USAGE, file=sys.stderr)
        return 2
    try:
        left, first_time, before = read_snapshot(args[0])
        right, second_time, after = read_snapshot(args[1])
        require(left != right and first_time == second_time)
    except (OSError, ValueError, RecursionError):
        # A filename, parser message or untrusted field can contain private text.
        print("Cannot compare snapshots. Check files, permissions, format and hold time.", file=sys.stderr)
        return 2
    if before != after:
        print("Partner totals differ.")
        return 1
    print("Partner totals match.")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
