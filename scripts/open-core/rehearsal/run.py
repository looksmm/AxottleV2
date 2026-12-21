"""Exercise an offline AxottleV2 dev update and rollback in an empty Linux network namespace."""
import argparse
from contextlib import contextmanager
from datetime import datetime
import hashlib
from http.client import HTTPConnection
from http.cookies import SimpleCookie
import json
import os
from pathlib import Path
import platform
import re
import secrets
import shutil
import socket
import subprocess
import sys
import tempfile
import time

HERE = Path(__file__).resolve().parent
PORT = 18080
HOST = "127.0.0.1"
ROLE = "panel"
ARCH = {"x86_64": "amd64", "aarch64": "arm64"}.get(platform.machine())


def require(condition, reason):
    if not condition:
        raise RuntimeError(reason)


def command(*args, env=None, data=None, timeout=90):
    # No inherited libpq settings, proxy variables, credentials or application config.
    clean = {"PATH": os.environ["PATH"], "LC_ALL": "C.UTF-8", **(env or {})}
    return subprocess.run(args, input=data, capture_output=True, check=True, timeout=timeout,
                          text=True, env=clean).stdout.strip()


def digest(path):
    with path.open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()


def verify_baseline(root, archive, revision, key):
    directory = root / "previous"
    command(sys.executable, "-I", HERE.parent / "release_bundle.py", "verify",
            "--archive", archive, "--signature", str(archive) + ".sig",
            "--key", key, "--arch", ARCH, "--commit", revision, "--output", directory)
    command("bash", directory / "install.sh", "--check")
    return directory / "axottle"


def stage_update(args, root, key, baseline):
    """Only a successful check of the signed set may supply the next executable."""
    verify = (sys.executable, "-I", HERE.parent / "release_bundle.py", "verify-set",
              "--archive", args.after, "--index", args.index, "--key", key,
              "--arch", ARCH, "--commit", args.after_commit)
    target = root / "live/axottle"
    rejected = root / "rejected"
    # Exercise the actual verifier's replay guard. A missing file, signature
    # failure or verifier crash does not constitute a successful negative test.
    try:
        command(*verify, "--installed-sequence", str(args.sequence), "--output", rejected)
    except subprocess.CalledProcessError as error:
        require(error.returncode == 1 and not (error.stdout or "").strip() and
                (error.stderr or "").strip() == "release_bundle: expected a newer release sequence",
                "failed to verify replay protection")
    else:
        raise RuntimeError("repeated release sequence was accepted")
    require(not os.path.lexists(rejected) and digest(target) == baseline, "replay changed installation")

    directory = root / "candidate"
    result = command(*verify, "--installed-sequence", str(args.installed_sequence), "--output", directory)
    require(result == f"verify-set arch={ARCH} commit={args.after_commit} "
            f"sha256={digest(args.after)} sequence={args.sequence}", "unexpected verified release")
    binary = directory / "axottle"
    require(binary.is_file() and not binary.is_symlink() and binary.stat().st_mode & 0o7777 == 0o755,
            "unexpected candidate executable")
    candidate = digest(binary)
    require(candidate != baseline, "two different Core binaries are required")
    require(command("bash", directory / "install.sh", "--check") == "AxottleV2 dev archive checksums OK",
            "candidate checksums not confirmed")
    print(f"Replay rejected. Signed index and package verified for sequence {args.sequence}. "
          "Extracted checksums confirmed.", flush=True)

    # Verify the exact bytes about to replace the stopped Core, not just
    # the file in the release tree. Preserve the baseline on every failure.
    with tempfile.TemporaryDirectory(dir=root) as scratch:
        pending = Path(scratch) / "pending"
        with binary.open("rb") as source, pending.open("xb") as dest:
            shutil.copyfileobj(source, dest)
            os.fchmod(dest.fileno(), 0o755)
        require(digest(pending) == candidate and digest(target) == baseline, "binary changed before upgrade")
        pending.replace(target)
    return candidate


class Cluster:
    """No externally supplied URL or database. Only a private Unix socket in our tempdir."""

    def __init__(self, root):
        self.home = root / "pg"
        self.env = {"PGHOST": str(root), "PGUSER": "postgres", "PGDATABASE": "postgres"}
        self.running = False

    def start(self):
        if not self.home.exists():
            command("initdb", "-D", self.home, "-U", "postgres", "--no-locale", "-E", "UTF8",
                    "--auth-host=reject", "--auth-local=trust")
        options = f"-h '' -k {self.env['PGHOST']} -c unix_socket_permissions=0700"
        command("pg_ctl", "-D", self.home, "-w", "-l", self.home / "db.log", "-o", options, "start")
        self.running = True

    def stop(self):
        if self.running:
            command("pg_ctl", "-D", self.home, "-m", "fast", "-w", "stop")
            self.running = False

    def create(self):
        name = "axottle_rehearsal_" + secrets.token_hex(8)
        command("createdb", "--template=template0", "--owner", ROLE, name, env=self.env)
        db = dict(self.env, PGUSER=ROLE, PGDATABASE=name)
        require(sql(db, "SELECT current_database()") == name, "wrong scratch database")
        return db


def sql(db, query):
    return command("psql", "-XqAt", "-v", "ON_ERROR_STOP=1", env=db, data=query)


def balances(db):
    result = sql(db, (HERE / "balances.sql").read_text())
    rows = [json.loads(row) for row in result.splitlines()]
    owners = {("north", "9000000000000001"), ("south", "9000000000000002")}
    keys = {(r["service"], r["beneficiary"], r["currency"]) for r in rows}
    require(len(rows) == 4 and
            keys == {(*owner, currency) for owner in owners for currency in ("RUB", "XTR")},
            "incomplete partner ledger")
    # Independent expectations keep a consistently wrong query from passing all three times.
    fields = "charged discount returned platform earned waiting reserved paid cancelled available".split()
    expected = {
        ("north", "RUB"): (90000, 10000, 0, 50000, 40000, 0, 15000, 10000, 5000, 15000),
        ("north", "XTR"): (750, 0, 200, 275, 275, 75, 40, 0, 0, 160),
        ("south", "RUB"): (390000, 10000, 109001, 145000, 135999, 50000, 0, 20000, 25000, 65999),
        ("south", "XTR"): (800, 0, 0, 400, 400, 150, 0, 100, 50, 150),
    }
    for row in rows:
        key = row["service"], row["currency"]
        require(tuple(row[f] for f in fields) == expected[key], f"unexpected amounts for {key}")
    return rows


def snapshot_totals(db, root, name, cutoff):
    """Run the same read-only comparison an operator can use on private copies."""
    data = command("psql", "-XqAt", "-v", "ON_ERROR_STOP=1", "-v", f"hold_at={cutoff}",
                   "-f", HERE / "ledger_totals.sql", env=dict(db, PGOPTIONS="-c default_transaction_read_only=on"))
    path = root / (name + ".json")
    with path.open("x") as stream:
        stream.write(data)
    if name == "before":
        rows = json.loads(data)["currencies"]
        require([(row["currency"], row["available"]) for row in rows] == [("RUB", 80999), ("XTR", 310)],
                "incorrect aggregate balances")
    else:
        command(sys.executable, "-I", HERE / "check_totals.py", root / "before.json", path)


def check_ledger(headers, rows, *, overview=False):
    headers = {**headers, "X-Axottle-Project": "rehearsal-ledger"}
    fields = ("Earned", "Waiting", "Reserved", "Paid", "Available")
    expected = {(r["service"], r["beneficiary"], r["currency"]):
                tuple(r[f.lower()] for f in fields) for r in rows}

    def compare(summaries):
        actual = {}
        for item in summaries:
            for entry in item["Balances"]:
                key = item["ID"], entry["Beneficiary"], entry["Currency"]
                require(key not in actual, "duplicate API balance")
                actual[key] = tuple(entry[field] for field in fields)
        require(actual == expected, "API and database disagree on partner balances")

    reports = []
    for service in ("north", "south"):
        detail, _ = request("/api/v1/franchises/business?id=" + service, headers=headers)
        require(detail["summary"]["ID"] == service, "wrong partner in summary")
        reports.append(detail["summary"])
    compare(reports)
    if overview:
        result, _ = request("/api/v1/franchises/overview", headers=headers)
        compare(result["summaries"])


def schema(db):
    return sql(db, "SELECT version FROM core_schema_migrations ORDER BY version").splitlines()


def partner_schema(db):
    return sql(db, """
        SELECT EXISTS(SELECT FROM information_schema.columns WHERE table_schema='public'
                      AND table_name='franchise_promos' AND column_name='enabled'),
               to_regclass('public.franchise_partner_dialogs') IS NOT NULL;
    """)


def order_index_count(db):
    return sql(db, """
        SELECT count(*) FROM pg_index i JOIN pg_class c ON c.oid=i.indexrelid
        WHERE i.indrelid='public.franchise_orders'::regclass AND i.indisvalid AND i.indisready
          AND c.relname IN ('franchise_order_history','franchise_open_orders',
                            'franchise_reconcile_due','franchise_delivered_orders')
    """)


def change_name(db):
    label = "Rehearsal-" + secrets.token_hex(8)
    sql(db, f"""INSERT INTO system_settings(key,value_json) VALUES('panel.name','"{label}"'::jsonb)
                ON CONFLICT(key) DO UPDATE SET value_json=EXCLUDED.value_json""")
    return label


def check_name(label):
    info, _ = request("/api/v1/core/presentation")
    require(info["name"] == label, "running Core is connected to the wrong database")


def request(path, body=None, headers=None, status=200, *, page=False, timeout=5):
    conn = HTTPConnection(HOST, PORT, timeout=timeout)
    try:
        conn.request("GET" if body is None else "POST", path,
                     None if body is None else json.dumps(body),
                     {"Content-Type": "application/json", **(headers or {})})
        response = conn.getresponse()
        allowed = status if isinstance(status, tuple) else (status,)
        require(response.status in allowed, f"{path} returned {response.status}, expected {status}")
        data = response.read()
        content_type = response.getheader("Content-Type", "").split(";")[0]
        if page:
            prefix = ("/_next/static/chunks/app" + path + "page-").encode()
            match = re.search(re.escape(prefix) + rb"[a-z0-9]+\.js", data)
            require(content_type == "text/html" and b"<html" in data.lower() and match,
                    f"invalid Web page at {path}")
            request(match[0].decode())
            return None, None
        if path.endswith(".js"):
            require(content_type in ("text/javascript", "application/javascript") and data,
                    f"missing script {path}")
            return None, None
        return json.loads(data), response.getheader("Set-Cookie", "")
    finally:
        conn.close()


def health():
    for path in ("/health", "/api/v1/core/status"):
        info, _ = request(path)
        require(info["status"] == "ok" and info["component"] == "axottle" and
                info["native_engine"] is True and info["engine_configured"] is False,
                f"embedded Core is not ready at {path}")


def smoke(root, owner, *, first=False):
    for path in ("/login/", "/new/accounts/", "/new/settings/"):
        request(path, page=True)
    setup, _ = request("/api/v1/setup/status")
    if first:
        require(setup["needs_setup"] is True, "setup must start open")
        token = (root / "data/bootstrap.token").read_text().strip()
        request("/api/v1/setup/admin", owner, {"X-Axottle-Setup-Token": token}, 201)
        setup, _ = request("/api/v1/setup/status")
    require(setup["has_admin"] is True and setup["needs_setup"] is False, "setup reopened")
    _, cookie = request("/api/v1/auth/login", owner)
    session = SimpleCookie(cookie)["axo_session"].value
    headers = {"Cookie": "axo_session=" + session}
    account, _ = request("/api/v1/auth/me", headers=headers)
    require(account["username"] == owner["username"], "unexpected account")
    version, _ = request("/api/v1/panel/version")
    current = version["current"]
    require(current["current_version"] == "dev" and current["can_apply"] is False and
            current["update_available"] is False, "unexpected update channel")
    state, _ = request("/api/v1/panel/upgrade/status", headers=headers)
    require(state["can_trigger"] is False, "unexpected queue access")
    for action in ("upgrade", "check"):
        result, _ = request("/api/v1/panel/" + action, {}, headers, 409)
        require(result.get("code") == "development_build", "dev channel was not blocked")
    return headers


CABINET_PATH = "/franchise-store/account"
CABINET_HEADERS = {"X-Subscription-Host": "north.test",
                   "X-Subscription-Squad": "00000000-0000-4000-8000-000000000007",
                   "Origin": "https://north.test"}
OLD_TOKEN = "a" * 64


def newer_observation(before, after):
    return bool(after) and (not before or datetime.fromisoformat(after) > datetime.fromisoformat(before))


def exercise_agent(root, db, headers, previous=None):
    """Run the verified agent on either side of the update, sharing one private identity."""
    route = "/api/v1/nodes/rehearsal-node"
    origin = f"http://{HOST}:{PORT}"
    project = {**headers, "X-Axottle-Project": "rehearsal-ledger", "Origin": origin}
    binary = root / ("previous" if previous is None else "candidate") / "axottle-agent"
    home = root / "node"
    state, policy = home / "state.json", home / "policy.json"
    paths = ("--state", state, "--policy", policy)
    if previous is None:
        home.mkdir(mode=0o700)
        sql(db, """INSERT INTO nodes(id,project_id,name,ip,node_type,management_mode,country_code)
                   VALUES('rehearsal-node','rehearsal-ledger','Test node','192.0.2.15',
                          'node','axottle_managed','NL')""")
        invite, _ = request(route + "/agent/enrollment-token", {}, project, 201)
        command(binary, "enroll-native", "--panel", origin, "--node", "rehearsal-node",
                *paths, "--receipts", home / "receipts", data=invite["enrollment_token"] + "\n")
    for path in (state, policy):
        require(path.is_file() and not path.is_symlink() and path.stat().st_mode & 0o077 == 0,
                "insecure agent file")
    before, _ = request(route + "/agent", headers=project)
    agent = before["agent"]
    identity = (agent["id"], agent["enrolled_at"], digest(state), digest(policy))
    require(previous is None or previous == identity, "agent identity changed during update")
    env = {"PATH": os.environ["PATH"], "AXE_URL": origin, "HOME": str(home)}
    with subprocess.Popen([binary, "run", *paths], cwd=home, env=env, stdin=subprocess.DEVNULL,
                          stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL) as proc:
        try:
            deadline = time.monotonic() + 55
            while True:
                require(proc.poll() is None, "agent stopped during the live check")
                result, _ = request(route + "/agent", headers=project)
                current = result["agent"]
                fresh = newer_observation(agent.get("last_heartbeat_at"), current.get("last_heartbeat_at"))
                sample = newer_observation(agent.get("last_metrics_at"), current.get("last_metrics_at"))
                if fresh and (previous is None or sample):
                    break
                require(time.monotonic() < deadline, "agent metrics timeout" if fresh else "agent heartbeat timeout")
                time.sleep(1)
            require(current["status"] == "online" and
                    (current["id"], current["enrolled_at"], digest(state), digest(policy)) == identity,
                    "agent identity or status mismatch")
            if previous is not None:
                card, _ = request(route + "?view=directory", headers=project)
                directory = card["directory"]
                metrics = directory["metrics"]
                require(card["agent_status"] == "online" and directory["has_agent"] and
                        directory["heartbeat_at"] and metrics and
                        datetime.fromisoformat(metrics["received_at"]) >= datetime.fromisoformat(current["last_metrics_at"]) and
                        metrics["memory_bytes"] > 0 and metrics["disk_bytes"] > 0,
                        "agent readings missing from the node card")
        finally:
            proc.terminate()
            try:
                proc.wait(10)
            except subprocess.TimeoutExpired:
                proc.kill()
                raise
    print("Agent enrolled and heartbeat confirmed" if previous is None else
          "Updated agent reused its registration. Fresh heartbeat and host metrics verified", flush=True)
    return identity


def cabinet_poll(token, status):
    headers = {**CABINET_HEADERS, "Cookie": "__Host-axottle-owner=" + token}
    result, _ = request(CABINET_PATH, {"Action": "poll"}, headers, status)
    if status == 200:
        require(isinstance(result, list) and any(b["ID"] == "north-promo" for b in result),
                "expected the test buyer's invoice history")


def check_access(db, *, session=None, old_links=False, dialogs=False):
    require(sql(db, "SELECT count(*) FROM franchise_access WHERE remote_id=7 AND slot='main' AND expires>now()") == "1",
            "durable subscription lost")
    expected = hashlib.sha256(session.encode()).hexdigest() if session else ""
    require(sql(db, "SELECT digest FROM franchise_sessions") == expected, "unexpected cabinet sessions")
    for table in ("franchise_login", "franchise_store_sessions", "franchise_gifts", "franchise_key_confirmations"):
        require(sql(db, f"SELECT count(*) FROM {table}") == ("1" if old_links else "0"),
                "unexpected temporary authorization")
    if dialogs:
        require(sql(db, "SELECT count(*) FROM franchise_partner_dialogs") == ("1" if old_links else "0"),
                "unexpected pending confirmation")


def panel_archive(cluster, db, headers, owner, initial):
    """Test the encrypted copy made through the same endpoints used by Web."""
    route = "/api/v1/workspace/archives"
    headers = {**headers, "Origin": f"http://{HOST}:{PORT}"}
    info, _ = request(route, headers=headers)
    require(info["can_create"] and not info["can_restore"] and info["restore_issue"] == "createdb",
            "incorrect archive capabilities for the restricted role")
    auth = {"password": owner["password"]}
    # Only the upgraded ledger copy gets a local storefront. It has neither
    # a bot credential nor a reachable external service.
    sql(db, """UPDATE franchise_services SET running=true, published=1,
                 live=draft||'{"Domain":"north.test","External":"00000000-0000-4000-8000-000000000007",
                               "Cabinet":{"Enabled":true}}'::jsonb WHERE id='north';
               INSERT INTO franchise_claims(resource,service)
                 VALUES ('host:north.test','north'),('external:00000000-0000-4000-8000-000000000007','north');
               INSERT INTO franchise_partner_dialogs(service,chat,epoch,draft,expires)
               VALUES ('north',9000000000000001,1,'{}',now()+interval '10 minutes')""")
    check_access(db, session=OLD_TOKEN, old_links=True, dialogs=True)
    cabinet_poll(OLD_TOKEN, 200)
    created, _ = request(route, auth, headers, 201, timeout=90)
    archive = created["id"]
    require(re.fullmatch("[0-9a-f]{32}", archive), "invalid archive ID")
    restore_path = f"{route}/{archive}/restore"
    confirm = {**auth, "confirm": archive}
    request(restore_path, confirm, headers, 403)
    # This is our private, newly initialized cluster. Grant the fixture role
    # CREATEDB only for the restore, then check the service sees its withdrawal.
    sql(cluster.env, "ALTER ROLE panel CREATEDB")
    try:
        restored, _ = request(restore_path, confirm, headers, 201, timeout=90)
    finally:
        sql(cluster.env, "ALTER ROLE panel NOCREATEDB")
    name = restored["database"]
    require(re.fullmatch("axottle_restore_[a-f0-9]{24}", name), "unexpected restore target")
    copy = dict(db, PGDATABASE=name)
    require(sql(copy, "SELECT current_database()") == name, "wrong panel restore target")
    require(balances(copy) == initial, "encrypted copy lost transactions")
    require(sql(copy, "SELECT count(*) FROM sessions") == "0", "copied sessions still active")
    info, _ = request(route, headers=headers)
    require(not info["can_restore"] and any(
        row["id"] == archive and row["restored_db"] == name and row["size_bytes"] > 0
        for row in info["archives"]), "panel restore not confirmed")
    print("Encrypted panel archive restored separately. Balances match, admin sessions cleared", flush=True)
    return copy


def check_archive_startup(root, live, copy, candidate, owner, initial):
    """Prove the first start clears the copy only, and the second keeps new logins."""
    app = root / "archive-core"
    shutil.copytree(live, app)
    # Force one failed initialization after DELETE FROM franchise_sessions.
    # Its transaction must roll back and the store must stay closed.
    sql(copy, """CREATE FUNCTION block_reset() RETURNS trigger LANGUAGE plpgsql
                 AS $$ BEGIN RAISE EXCEPTION 'fixture'; END $$;
                 CREATE TRIGGER block_reset BEFORE DELETE ON franchise_login
                 FOR EACH ROW EXECUTE FUNCTION block_reset()""")

    def unblock():
        cabinet_poll(OLD_TOKEN, 503)
        check_access(copy, session=OLD_TOKEN, old_links=True, dialogs=True)
        sql(copy, "DROP TRIGGER block_reset ON franchise_login; DROP FUNCTION block_reset()")

    with serve(app, copy, candidate, on_blocked=unblock):
        check_access(copy, dialogs=True)
        cabinet_poll(OLD_TOKEN, 401)
        request(CABINET_PATH, {"Action": "login", "Code": "A" * 20}, CABINET_HEADERS, 401)
        check_ledger(smoke(app, owner), initial, overview=True)
        code = secrets.token_hex(10).upper()
        hashed = hashlib.sha256(code.encode()).hexdigest()
        sql(copy, f"""INSERT INTO franchise_login(service,chat,digest,epoch,expires)
                      VALUES ('north',9000000000000101,'{hashed}',1,now()+interval '5 minutes')""")
        _, cookie = request(CABINET_PATH, {"Action": "login", "Code": code}, CABINET_HEADERS)
        fresh = SimpleCookie(cookie)["__Host-axottle-owner"].value
        cabinet_poll(fresh, 200)
    with serve(app, copy, candidate):
        check_access(copy, session=fresh, dialogs=True)
        cabinet_poll(fresh, 200)
        cabinet_poll(OLD_TOKEN, 401)
        require(balances(copy) == initial, "restarting the copy changed partner balances")
    print("Recovered cabinet logins cleared once. Subscription and new login survived restart.", flush=True)


@contextmanager
def serve(root, db, expected, *, on_blocked=None):
    binary = root / "axottle"
    require(digest(binary) == expected, "wrong Core binary")
    config = dict(line.split("=", 1) for line in (root / "core.env").read_text().splitlines())
    env = {"PATH": os.environ["PATH"], **config,
           "AXOTTLE_DATA_DIR": str(root / "data"),
           "AXOTTLE_DB_URL": f"postgresql://{ROLE}@/{db['PGDATABASE']}?host={db['PGHOST']}&sslmode=disable"}
    with (root.parent / "core.log").open("ab") as log:
        proc = subprocess.Popen([binary, "serve"], cwd=root, env=env, stdin=subprocess.DEVNULL,
                                stdout=log, stderr=log)
        try:
            deadline = time.monotonic() + 40
            while True:
                require(proc.poll() is None, "Core exited before becoming ready")
                try:
                    if on_blocked:
                        info, _ = request("/health", status=503)
                        require(info["status"] == "franchises_unavailable", "incorrect startup failure")
                        on_blocked()
                        on_blocked = None
                        while True:
                            require(time.monotonic() < deadline, "franchise initialization did not recover")
                            info, _ = request("/health", status=(200, 503))
                            if info["status"] == "ok":
                                break
                            require(info["status"] == "franchises_unavailable", "unexpected health failure")
                            time.sleep(0.1)
                    health()
                    break
                except ConnectionRefusedError:
                    require(time.monotonic() < deadline, "Core did not start")
                    time.sleep(0.2)
            require(Path(f"/proc/{proc.pid}/exe").samefile(binary), "unexpected executable")
            yield
        finally:
            proc.terminate()
            try:
                code = proc.wait(45)
            except subprocess.TimeoutExpired:
                proc.kill()
                proc.wait()
                raise
            if sys.exc_info()[0] is None:
                require(code == 0, f"unclean shutdown ({code})")


def inventory(root):
    entries = {}
    for p in root.rglob("*"):
        require(not p.is_symlink() and (p.is_file() or p.is_dir()), "unexpected state file type")
        entries[str(p.relative_to(root))] = (p.stat().st_mode, digest(p) if p.is_file() else "")
    return entries


def snapshot(root, db, live):
    backup = root / "backup"
    backup.mkdir()
    dump = backup / "db.dump"
    command("pg_dump", "--format=custom", "--no-acl", "--file", dump, env=db)
    command("pg_restore", "--list", dump, env=db)
    original = inventory(live)
    shutil.copytree(live, backup / "files")
    require(inventory(backup / "files") == original, "backup files differ from original")
    return inventory(backup)


def restore(root, cluster, expected):
    backup = root / "backup"
    require(inventory(backup) == expected, "backup changed")
    db = cluster.create()
    command("pg_restore", "--exit-on-error", "--single-transaction", "--no-owner", "--no-acl",
            "--dbname", db["PGDATABASE"], backup / "db.dump", env=db)
    # This is the pre-upgrade binary and an external dump, not a workspace
    # restore. Invalidate logins before any service opens the recovered DB.
    sql(db, """BEGIN;
        DELETE FROM sessions;
        UPDATE core_mcp_access SET revoked_at=now() WHERE revoked_at IS NULL;
        UPDATE agent_enrollment_tokens SET revoked_at=now() WHERE used_at IS NULL AND revoked_at IS NULL;
        DELETE FROM core_telegram_binding;
        DELETE FROM franchise_sessions;
        DELETE FROM franchise_login;
        DELETE FROM franchise_store_sessions;
        DELETE FROM franchise_gifts;
        DELETE FROM franchise_key_confirmations;
        COMMIT;""")
    check_access(db)
    recovered = root / "restored"
    shutil.copytree(backup / "files", recovered)
    require(inventory(recovered) == inventory(backup / "files"), "restored file mismatch")
    return recovered, db


@contextmanager
def detached_backup(root, expected):
    """Make only a verified copy available during a cold restore on the same VM."""
    require(root.is_dir() and not root.is_symlink() and root.stat().st_mode & 0o777 == 0o700,
            "expected a private rehearsal directory")
    source = root / "backup"
    require(inventory(source) == expected, "source backup changed before transfer")
    with tempfile.TemporaryDirectory(prefix="axottle-cold-", dir="/tmp") as work:
        target = Path(work)
        shutil.copytree(source, target / "backup", symlinks=True)
        require(inventory(target / "backup") == expected, "backup transfer incomplete")
        # main() requires an unprivileged user. No source database, original
        # executable, data directory or release bundle is needed below.
        root.chmod(0)
        try:
            require(not os.access(root, os.X_OK), "original files remain accessible")
            yield target
        finally:
            root.chmod(0o700)


def cold_restore(root, expected, baseline, owner, session, initial, label):
    with detached_backup(root, expected) as target:
        cluster = Cluster(target)
        try:
            cluster.start()
            command("createuser", "--no-superuser", "--no-createdb", "--no-createrole", ROLE, env=cluster.env)
            app, db = restore(target, cluster, expected)
            with serve(app, db, baseline):
                request("/api/v1/auth/me", headers=session, status=401)
                check_name(label)
                check_ledger(smoke(app, owner), initial)
                require(balances(db) == initial, "cold restore lost transactions")
                check_access(db)
            require(inventory(target / "backup") == expected, "cold restore modified its backup")
        finally:
            cluster.stop()
    print("Cold restore passed in a fresh PostgreSQL cluster with source directory inaccessible.", flush=True)


def compare_distribution(root, cluster, db, restored_db, cutoff):
    """Test the operator's per-partner comparison, including offsetting errors."""
    args = (sys.executable, "-IB", HERE / "check_totals.py", "--local", db["PGHOST"], db["PGDATABASE"])
    result = command(*args, restored_db["PGDATABASE"], str(cutoff))
    require(result == "Partner balances match.", "partner recovery was not confirmed")

    # Keep both the upgraded and the recovered databases intact. Only a
    # separate throwaway copy of the synthetic dump gets incorrect records.
    changed = cluster.create()
    command("pg_restore", "--exit-on-error", "--single-transaction", "--no-owner", "--no-acl",
            "--dbname", changed["PGDATABASE"], root / "backup/db.dump", env=changed)
    swaps = {
        "recipients": """UPDATE franchise_payouts SET amount=30000-amount
                         WHERE id IN ('north-RUB-paid','south-RUB-paid')""",
        "holds": """UPDATE franchise_orders a SET paid=b.paid,created_at=b.created_at
                    FROM franchise_orders b WHERE a.id IN ('south-delayed','south-held')
                    AND b.id IN ('south-delayed','south-held') AND a.id<>b.id""",
        "payouts": """UPDATE franchise_payouts a SET amount=b.amount,state=b.state,
                      created_at=b.created_at,resolved_at=b.resolved_at FROM franchise_payouts b
                      WHERE a.id IN ('north-RUB-paid','north-RUB-reserved')
                      AND b.id IN ('north-RUB-paid','north-RUB-reserved') AND a.id<>b.id""",
        "reversal_amounts": """UPDATE franchise_reversals SET amount=9001-amount
                               WHERE order_id='south-partial' AND reference IN ('first','second')""",
        "merged_reversals": (
            """WITH lost AS (
                   DELETE FROM franchise_reversals WHERE order_id='south-partial' AND reference='second'
                   RETURNING order_id, amount
               )
               UPDATE franchise_reversals r SET amount=r.amount+lost.amount FROM lost
               WHERE r.order_id=lost.order_id AND r.reference='first'""",
            """WITH restored AS (
                   UPDATE franchise_reversals SET amount=4000
                   WHERE order_id='south-partial' AND reference='first' AND amount=9001
                   RETURNING order_id,actor,created_at
               )
               INSERT INTO franchise_reversals (order_id,reference,amount,actor,created_at)
               SELECT order_id,'second',5001,actor,created_at+interval '24 hours' FROM restored""",
        ),
    }
    for kind, change in swaps.items():
        swap, undo = change if isinstance(change, tuple) else (change, change)
        sql(changed, swap)
        snapshot_totals(changed, root, kind, cutoff)
        if kind != "recipients":
            require(balances(changed) == balances(restored_db), "swap affected a partner total")
        if kind in ("reversal_amounts", "merged_reversals"):
            expected = "2|9001" if kind == "reversal_amounts" else "1|9001"
            require(sql(changed, """SELECT count(*),sum(amount) FROM franchise_reversals
                                    WHERE order_id='south-partial'""") == expected,
                    "unexpected reversal count or order total")
        try:
            command(*args, changed["PGDATABASE"], str(cutoff))
        except subprocess.CalledProcessError as error:
            require(error.returncode == 1 and (error.stdout or "").strip() == "Partner balances differ."
                    and not (error.stderr or "").strip(), "failed to compare partner data")
        else:
            raise RuntimeError(f"undetected change to {kind}")
        sql(changed, undo)
        require(command(*args, changed["PGDATABASE"], str(cutoff)) == "Partner balances match.",
                f"could not undo change to {kind}")
        print(f"Detected change to {kind} at unchanged totals. Restoration verified.", flush=True)


def rehearse(args, root, cluster):
    require(0 <= args.installed_sequence < args.sequence <= 999999, "invalid release sequence transition")
    # Keep one private copy of the operator's public key across the entire run.
    trusted = root / "trusted.pem"
    with args.key.open("rb") as source:
        data = source.read(16385)
    require(0 < len(data) <= 16384, "invalid public key size")
    trusted.write_bytes(data)
    old = verify_baseline(root, args.before, args.before_commit, trusted)
    baseline = digest(old)
    print("Baseline signature, commit, architecture and install.sh --check passed", flush=True)

    cluster.start()
    command("createuser", "--no-superuser", "--no-createdb", "--no-createrole", ROLE, env=cluster.env)
    db = cluster.create()
    owner = {"username": "demo_owner", "password": secrets.token_hex(18)}
    live = root / "live"
    live.mkdir()
    config = f"AXOTTLE_HOST={HOST}\nAXOTTLE_PORT={PORT}\n"
    (live / "core.env").write_text(config)
    shutil.copy2(old, live / "axottle")
    key = live / "data/secret.key"
    with serve(live, db, baseline):
        headers = smoke(live, owner, first=True)
        require(key.stat().st_mode & 0o077 == 0, "key permissions")
        original_key = digest(key)
        sql(db, (HERE / "seed.sql").read_text())
        registration = exercise_agent(root, db, headers)
        initial = balances(db)
        cutoff = int(sql(db, "SELECT floor(extract(epoch FROM created_at))::bigint "
                             "FROM projects WHERE id='rehearsal-ledger'"))
        snapshot_totals(db, root, "before", cutoff)
        check_ledger(headers, initial)
        old_session = headers
        label = change_name(db)
        check_name(label)
    previous_partner_schema = partner_schema(db)
    previous_order_indexes = order_index_count(db)
    versions = schema(db)
    require(versions, "missing schema version")
    backup = snapshot(root, db, live)
    print("Previous Core stopped. Database dump, binary, configuration and data saved", flush=True)

    # Replace the executable only after stopping Core and completing the backup.
    candidate = stage_update(args, root, trusted, baseline)
    with serve(live, db, candidate):
        headers = smoke(live, owner)
        exercise_agent(root, db, headers, registration)
        check_ledger(headers, initial, overview=True)
        check_name(label)
        upgraded = schema(db)
        require(upgraded[:len(versions)] == versions, "unexpected migration history")
        require(partner_schema(db) == "t|t", "missing franchise migrations")
        deadline = time.monotonic() + 10
        while order_index_count(db) != "4":
            require(time.monotonic() < deadline, "order indexes did not become ready")
            time.sleep(0.1)
        require(sql(db, "SELECT count(*) FROM franchise_promos WHERE enabled") == "2",
                "existing promotions were not preserved")
        require(balances(db) == initial and digest(key) == original_key, "upgrade changed state")
        snapshot_totals(db, root, "after", cutoff)
        archive_db = panel_archive(cluster, db, headers, owner, initial)
        print("Updated Core healthy. Login and partner balances verified", flush=True)
        # Leave unmistakable evidence that a restart against the live DB would not be a rollback.
        changed_label = change_name(db)
        check_name(changed_label)
        (live / "data/after-update-only").touch()
        cluster.stop()
        # Core caches a successful readiness probe for one second.
        time.sleep(1.1)
        failure, _ = request("/health", status=503)
        require(failure["status"] == "database_unavailable", "unexpected health failure")
    print("Simulated database outage returned 503. Starting isolated recovery", flush=True)

    cluster.start()
    check_archive_startup(root, live, archive_db, candidate, owner, initial)
    check_access(db, session=OLD_TOKEN, old_links=True, dialogs=True)
    restored, restored_db = restore(root, cluster, backup)
    require(db["PGDATABASE"] != restored_db["PGDATABASE"], "restore reused the failed database")
    with serve(restored, restored_db, baseline):
        request("/api/v1/auth/me", headers=old_session, status=401)
        headers = smoke(restored, owner)
        check_ledger(headers, initial)
        check_name(label)
        require(schema(restored_db) == versions, "migration history differs")
        require(partner_schema(restored_db) == previous_partner_schema, "franchise rollback incomplete")
        require(order_index_count(restored_db) == previous_order_indexes, "order index rollback incomplete")
        require(not (restored / "data/after-update-only").exists(), "data rollback incomplete")
        require(digest(restored / "data/secret.key") == original_key, "installation key changed")
        require(balances(restored_db) == initial, "restored balances differ")
        snapshot_totals(restored_db, root, "restored", cutoff)
    require(sql(db, "SELECT value_json #>> '{}' FROM system_settings WHERE key='panel.name'") == changed_label,
            "previous database was overwritten")
    compare_distribution(root, cluster, db, restored_db, cutoff)
    current_schema = partner_schema(db)
    cluster.stop()
    cold_restore(root, backup, baseline, owner, old_session, initial, label)
    require(inventory(root / "backup") == backup, "original backup was modified")
    print(json.dumps({"result": "passed", "arch": ARCH, "before": args.before_commit,
                      "after": args.after_commit, "installed_sequence": args.installed_sequence,
                      "candidate_sequence": args.sequence, "schema_before": versions,
                      "schema_after": upgraded, "partner_schema_before": previous_partner_schema,
                      "partner_schema_after": current_schema, "balances": initial}, sort_keys=True))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--key", type=Path, required=True, help="trusted RSA public key")
    parser.add_argument("--index", type=Path, required=True, help="directory of signed candidate index and signatures")
    parser.add_argument("--installed-sequence", type=int, required=True, help="previous release number")
    parser.add_argument("--sequence", type=int, required=True, help="exact expected candidate release number")
    for step in ("before", "after"):
        parser.add_argument("--" + step, type=Path, required=True,
                            help="previous dev archive with adjacent .sig" if step == "before" else
                            "candidate dev archive covered by --index")
        parser.add_argument("--" + step + "-commit", type=str.lower, required=True, help="full expected Git commit")
    args = parser.parse_args()
    require(sys.platform == "linux" and ARCH and os.geteuid() != 0, "run as an unprivileged Linux user")
    require([name for _, name in socket.if_nameindex()] == ["lo"], "expected isolated loopback only")
    os.umask(0o077)
    with tempfile.TemporaryDirectory(prefix="axottle-rehearsal-", dir="/tmp") as tmp:
        root = Path(tmp)
        cluster = Cluster(root)
        try:
            rehearse(args, root, cluster)
        finally:
            cluster.stop()


if __name__ == "__main__":
    try:
        main()
    except subprocess.CalledProcessError as error:
        # Only the tool name and code. Neither Core logs nor connection settings belong in CI output.
        print(f"{Path(error.cmd[0]).name} exited with code {error.returncode}", file=sys.stderr)
        sys.exit(1)
