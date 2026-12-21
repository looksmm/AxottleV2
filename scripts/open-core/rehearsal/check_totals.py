"""Compare two local snapshots or two isolated copies. Never display rows or paths."""

from contextlib import contextmanager
from itertools import groupby, zip_longest
import json
import os
from pathlib import Path
import re
import stat
import subprocess
import sys


LIMIT = 4096
COLUMNS = frozenset("orders payouts charged discount returned platform earned waiting "
                    "reserved paid cancelled available".split())
USAGE = ("Usage: check_totals.py BEFORE.json AFTER.json\n"
         "       check_totals.py --local SOCKET_DIRECTORY BEFORE_DB AFTER_DB HOLD_AT")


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


def decode(raw):
    require(0 < len(raw) <= LIMIT)
    return json.loads(raw.decode("utf-8"), object_pairs_hook=unique_fields,
                      parse_float=reject_number, parse_constant=reject_number)


def validate_row(row):
    require(type(row) is dict and row.keys() == COLUMNS | {"currency"})
    require(row["currency"] in ("RUB", "XTR"))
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


def validate(raw):
    document = decode(raw)
    require(type(document) is dict and document.keys() == {"version", "hold_at", "currencies"})
    require(type(document["version"]) is int and document["version"] == 1)
    cutoff = document["hold_at"]
    require(type(cutoff) is int and 0 < cutoff < 253402300800)
    rows = document["currencies"]
    require(type(rows) is list and 1 <= len(rows) <= 2)
    totals = {}
    for row in rows:
        validate_row(row)
        currency = row["currency"]
        require(currency not in totals)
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


def local_query():
    # Keep the standalone SQL safe for export. The private projection only
    # travels over pipes from two psql children, never through an output file.
    sql = Path(__file__).with_name("ledger_totals.sql").read_text(encoding="utf-8")
    prefix, marker, _ = sql.partition("-- End of shared calculation.")
    require(marker and ";" not in prefix and "\\" not in prefix)
    # Start with SELECT so psql streams the result with FETCH_COUNT. Split
    # reversals into bounded rows only here, after the shared order arithmetic.
    # Never export a reference, actor or the per-order fingerprints.
    return ("SELECT row_to_json(entry) FROM (\n" + prefix + """
    SELECT service, beneficiary, currency, entry_id, state, valid,
           sale::int AS orders, (NOT sale)::int AS payouts, charged, discount, returned,
           earned, waiting, reserved, paid, cancelled, charged - returned - earned AS platform,
           earned - waiting - reserved - paid AS available, reversal_count,
           encode(sha256(convert_to(nullif(r.reference, ''), 'UTF8')), 'hex') AS reversal_key,
           r.amount AS reversal_amount
    FROM movements
    LEFT JOIN public.franchise_reversals r ON sale AND r.order_id = entry_id
    WHERE current_database() = :'expected_db' AND current_user = 'panel'
      AND inet_server_addr() IS NULL AND current_setting('transaction_read_only') = 'on'
) AS entry
ORDER BY service COLLATE "C", beneficiary, currency COLLATE "C", orders, entry_id COLLATE "C", reversal_key COLLATE "C";
""").encode()


def private_socket(directory):
    # Commas in a libpq host list would allow fallback to a different host.
    require(os.path.isabs(directory) and "," not in directory)
    folder = Path(directory).resolve(strict=True)
    require("," not in str(folder))
    owner = folder.stat()
    require(owner.st_uid == os.geteuid() and stat.S_IMODE(owner.st_mode) == 0o700)
    socket = (folder / ".s.PGSQL.5432").lstat()
    require(socket.st_uid == owner.st_uid and stat.S_ISSOCK(socket.st_mode))
    return str(folder)


@contextmanager
def local_reader(directory, database, cutoff, query):
    # No inherited libpq settings, user startup scripts, credentials or prompts.
    env = dict(PATH=os.environ.get("PATH", os.defpath), PGHOST=directory, PGPORT="5432",
               PGUSER="panel", PGDATABASE=database, PGPASSFILE=os.devnull, PGCONNECT_TIMEOUT="5",
               PGCLIENTENCODING="UTF8", PGOPTIONS="-c default_transaction_read_only=on "
               "-c row_security=off -c search_path=pg_catalog -c statement_timeout=60s")
    args = ["psql", "-XqAtw", "-v", "ON_ERROR_STOP=1", "-v", "FETCH_COUNT=128",
            "-v", "hold_at=" + cutoff, "-v", "expected_db=" + database, "-f", "-"]
    with subprocess.Popen(args, stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                          stderr=subprocess.DEVNULL, env=env) as process:
        try:
            process.stdin.write(query)
            process.stdin.close()
            yield process.stdout
            require(process.wait(timeout=5) == 0)
        finally:
            if process.poll() is None:
                process.kill()


def movement_rows(stream):
    while raw := stream.readline(LIMIT + 1):
        require(raw.endswith(b"\n"))
        row = decode(raw)
        require(type(row) is dict and row.pop("valid", None) is True)
        service, who = row.pop("service", None), row.pop("beneficiary", None)
        require(type(service) is str and service and type(who) is int and 0 < who < 2**63)
        entry, state = row.pop("entry_id", None), row.pop("state", None)
        require(type(entry) is str and entry)
        require({"reversal_count", "reversal_key", "reversal_amount"} <= row.keys())
        count = row.pop("reversal_count")
        token, amount = row.pop("reversal_key"), row.pop("reversal_amount")
        require(type(count) is int and 0 <= count < 2**63)
        validate_row(row)
        require(row["orders"] + row["payouts"] == 1)
        if row["orders"]:
            require(state in ("delivered", "refunded", "refund_check"))
            require(row["waiting"] in (0, row["earned"]))
        else:
            require(count == 0 and state in ("reserved", "paid", "cancelled") and
                    row[state] == row["reserved"] + row["paid"] + row["cancelled"])
        # A sale and a payout can share the same ID. Compare state as data.
        key = service.encode("utf-8"), who, row["currency"], row["orders"], entry.encode("utf-8")
        yield key, state, row, count, token, amount


def partner_rows(stream):
    previous = None
    for key, entries in groupby(movement_rows(stream), lambda item: item[0]):
        require(previous is None or previous < key)
        previous = key
        last, total = "", 0
        for n, (_, state, row, count, token, amount) in enumerate(entries, start=1):
            if n == 1:
                original = state, row, count
            else:
                require(original == (state, row, count))
            if count:
                require(n <= count and type(token) is str and re.fullmatch("[0-9a-f]{64}", token)
                        and token > last and type(amount) is int and 0 < amount < 2**63)
                last, total = token, total + amount
            else:
                require(n == 1 and token is None and amount is None)
            yield key, state, row, token, amount
        require(n == max(1, count))
        # A refunded Stars order can be reversed by status alone.
        if state == "refunded":
            require(total <= row["returned"] == row["charged"])
        else:
            require(total == row["returned"])
    require(previous is not None)


def local_match(directory, first, second, cutoff):
    require(first != second and all(re.fullmatch(r"axottle_rehearsal_[0-9a-f]{16}", name)
                                    for name in (first, second)))
    require(re.fullmatch(r"[1-9][0-9]{0,11}", cutoff) and int(cutoff) < 253402300800)
    socket = private_socket(directory)
    query = local_query()
    match = True
    with local_reader(socket, first, cutoff, query) as left, local_reader(socket, second, cutoff, query) as right:
        # Drain and validate both streams even on a mismatch. A late psql error
        # or truncated result must invalidate the comparison.
        for before, after in zip_longest(partner_rows(left), partner_rows(right)):
            if before != after:
                match = False
    return match


def main(args):
    if args in (["--help"], ["-h"]):
        print(USAGE)
        return 0
    if args[:1] == ["--local"]:
        try:
            require(len(args) == 5)
            equal = local_match(*args[1:])
        except (OSError, ValueError, RuntimeError, subprocess.SubprocessError):
            print("Cannot compare local partner balances.", file=sys.stderr)
            return 2
        print("Partner balances match." if equal else "Partner balances differ.")
        return 0 if equal else 1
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
