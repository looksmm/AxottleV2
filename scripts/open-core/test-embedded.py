#!/usr/bin/env python3
"""Exercise a Linux Core on disposable PostgreSQL, without host volumes or an external Engine."""
import argparse
import http.cookiejar
import json
import os
from pathlib import Path
import secrets
import subprocess
import time
import tempfile
import urllib.error
import urllib.request


def wait(ready):
    for _ in range(120):
        try:
            if ready():
                return
        except (OSError, ValueError):
            pass
        time.sleep(0.25)
    raise RuntimeError("local service did not start")


def exercise(container, binary, previous=None, browser=False):
    def inside(*args):
        return subprocess.check_output(["docker", "exec", "-u", "postgres", container, *args], text=True).strip()

    wait(lambda: subprocess.call(["docker", "exec", container, "pg_isready", "-h", "127.0.0.1", "-U", "postgres"],
                               stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL) == 0)
    subprocess.run(["docker", "cp", str(previous or binary), container + ":/tmp/axottle-core"], check=True)
    subprocess.run(["docker", "exec", container, "chmod", "755", "/tmp/axottle-core"], check=True)
    address = subprocess.check_output(["docker", "port", container, "19864/tcp"], text=True).strip()
    if not address.startswith("127.0.0.1:"):
        raise RuntimeError("test requires a local Docker daemon")
    origin = "http://" + address
    session = urllib.request.build_opener(urllib.request.ProxyHandler({}),
                                          urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar()))

    def api(path, body=None, headers=None, status=200):
        req = urllib.request.Request(origin + "/api/v1/" + path,
            data=json.dumps(body).encode() if body is not None else None,
            headers={"Origin": origin, "Content-Type": "application/json", **(headers or {})})
        try:
            res = session.open(req, timeout=20)
        except urllib.error.HTTPError as error:
            res = error
        with res:
            if res.status != status:
                raise RuntimeError(f"{path} returned {res.status}, expected {status}")
            if status in (200, 201) or res.headers.get_content_type() == "application/json":
                return json.load(res)
            return None

    def start():
        subprocess.run(["docker", "exec", "-du", "postgres", container, "env",
                        "AXOTTLE_HOST=0.0.0.0", "AXOTTLE_PORT=19864", "AXOTTLE_PUBLIC_URL=" + origin,
                        "AXOTTLE_DB_URL=postgresql:///postgres?host=/var/run/postgresql&user=postgres",
                        "AXOTTLE_DATA_DIR=/tmp/axo-test", "AXOTTLE_ENGINE_PATH=/missing",
                        "AXOTTLE_ENGINE_SOCKET=/missing", "sh", "-ec",
                        "echo $$ > /tmp/axo.pid; exec /tmp/axottle-core serve >/tmp/axo.log 2>&1"], check=True)
        wait(lambda: "has_admin" in api("setup/status"))

    start()
    login = {"username": "stage", "password": secrets.token_hex(24) + "Ax5!"}
    token = inside("cat", "/tmp/axo-test/bootstrap.token")
    api("setup/admin", login, status=403)
    api("setup/admin", login, {"X-Axottle-Setup-Token": token}, 201)
    api("setup/admin", login, {"X-Axottle-Setup-Token": token}, 403)
    api("engine/backups", status=401)
    api("auth/login", login)
    project = api("projects", {"name": "Stage"})["id"]
    headers = {"X-Axottle-Project": project}
    flow = api("connection-units", {"name": "Test"}, headers, 201)["id"]
    # Local publication fixture. Never call Apply or contact a real subscription service.
    def delivery():
        return api("connection-units/published-fixture/delivery", headers=headers)

    def publication(db="postgres"):
        return inside("psql", "-XAt", "-d", db, "-c", """
            SELECT jsonb_build_array(b.active_version_id, v.version_number, g.resource_id, g.metadata_json)
            FROM connection_bundles b JOIN connection_bundle_versions v
              ON v.bundle_id=b.id AND v.id=b.active_version_id
            JOIN flow_generated_resources g ON g.bundle_id=b.id AND g.version_id=v.id
            WHERE b.id='published-fixture' ORDER BY g.id""")

    if not browser:
        inside("psql", "-XAt", "-v", "ON_ERROR_STOP=1", "-c", """
            INSERT INTO connection_bundles(id,project_id,name,status,work_state)
            SELECT 'published-fixture',id,'Published fixture','applied','applied' FROM projects WHERE name='Stage';
            INSERT INTO connection_bundle_versions(id,bundle_id,version_number,version_type)
            VALUES('fixture-active','published-fixture',2,'active');
            UPDATE connection_bundles SET active_version_id='fixture-active' WHERE id='published-fixture';
            INSERT INTO flow_generated_resources(id,bundle_id,version_id,resource_type,resource_id,metadata_json)
            VALUES ('fixture-a','published-fixture','fixture-active','remnawave_host','h',
                    '{"name":"Example","role":"standard","address":"entry.example","port":443}'),
                   ('fixture-b','published-fixture','fixture-active','remnawave_host','t',
                    '{"role":"transit","address":"transit.example","port":443}');""")
        expected = {"active": True, "version": 2, "hosts": [{"name": "Example", "address": "entry.example", "port": "443"}]}
        assert delivery() == expected
        saved = publication()
        assert "entry.example" in saved and "transit.example" in saved
    if previous:
        # A pool created before the upgrade must keep its identity on rollback.
        first_pool = api("node-groups", {"name": "Transit"}, headers, 201)["id"]
    if not previous:
        missing = api("connection-units/" + flow + "/compile", {}, headers, 422)
        assert missing["code"] == "flow.empty_graph"
        for path in ["engine/backups", "nodes", "health/settings", "security/readiness", "franchises",
                     "geo-assets/direct", "health/external-providers", "search?q=Test", "notifications/telegram"]:
            api(path, headers=headers)
        # No external calls. Use a disposable database for a real dump and restore.
        confirm = {"password": login["password"]}
        assert not api("workspace/telegram/status")["enabled"]
        api("workspace/telegram/login", {}, status=409)
        assert api("workspace/telegram")["can_manage"]
        api("workspace/keys", headers={"X-Axottle-Project": "different"}, status=403)
        key = api("workspace/keys", {**confirm, "days": 1, "label": "test"}, headers, 201)
        bearer = {"Authorization": "Bearer " + key["token"]}
        rpc = {"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": {"name": "flows"}}
        api("workspace/mcp", rpc, status=401)
        api("workspace/mcp", rpc, {**bearer, "Origin": "https://invalid.example"}, 403)
        result = api("workspace/mcp", rpc, bearer)["result"]["content"][0]
        listed = json.loads(result["text"])
        assert all(set(item) == {"id", "name", "status"} for item in listed)
        assert sorted(item["id"] for item in listed) == sorted([flow] if browser else [flow, "published-fixture"])
        assert api("workspace/mcp", {**rpc,"params":{"name":"apply"}}, bearer)["error"]["code"] == -32602
        assert "token" not in api("workspace/keys", headers=headers)["keys"][0]
        inside("psql","-XAt","-c","UPDATE core_mcp_access SET revoked_at=now()")
        api("workspace/mcp", rpc, bearer, 401)
        caps = api("engine/capabilities", headers=headers)
        assert not api("workspace/fleet", headers=headers)["ready"]
        assert not any(caps[k] for k in ("node_wizard", "fleet_enrollment", "cloud_init_campaign"))
        assert not api("agent/fleet-enrollment", headers=headers)["available"]
        assert not api("agent/cloud-init-campaign", headers=headers)["available"]
        assert not api("engine/capabilities")["flow_edit"]
        api("engine/capabilities", headers={"X-Axottle-Project": "different"}, status=403)
        archives = api("workspace/archives")
        assert caps["backup_run"] == archives["can_create"] == True
        assert caps["backup_restore"] == archives["can_restore"] == True
        api("workspace/fleet", {"node_ids":["x"]}, headers, 409)
        archive = api("workspace/archives", confirm, status=201)["id"]
        restore = "workspace/archives/" + archive + "/restore"
        api(restore, {**confirm, "confirm":"wrong"}, status=400)
        copy = api(restore, {**confirm, "confirm":archive}, status=201)["database"]
        assert copy.startswith("axottle_restore_")
        assert inside("psql", "-XAt", "-d", copy, "-c", "select count(*) from sessions") == "0"
        assert inside("psql", "-XAt", "-d", copy, "-c", "select id from connection_bundles where id<>'published-fixture'") == flow
        if not browser:
            assert publication(copy) == saved
        assert api("workspace/archives")["archives"][0]["restored_db"] == copy
        inside("truncate", "-s", "1024", "/tmp/axo-test/archives/" + archive + ".age")
        api(restore, {**confirm, "confirm":archive}, status=409)
        print("MCP project & revocation, provider gates, encrypted backup, isolated restore, corruption rejection OK")
    base = "connection-units/" + flow + "/"
    for path in ["resources", "graph", "versions", "configurator", "delivery", "xray-json"]:
        api(base + path, headers=headers)
    api(base + "delivery", headers={"X-Axottle-Project": "different"}, status=403)
    def read_draft(require_revision=False):
        graph = api(base+"graph", headers=headers)
        # 1.6.6 adds the parent revision to the API envelope. Compare it
        # separately so that the stored graph still has to match exactly.
        parent = api(base.rstrip("/"), headers=headers)["updated_at"]
        if require_revision or "flow_updated_at" in graph:
            if graph.pop("flow_updated_at", None) != parent:
                raise RuntimeError("graph has a stale Flow revision")
        return graph, parent

    baseline = read_draft()
    inside("sh", "-ec", 'pid=$(cat /tmp/axo.pid); kill -TERM "$pid"')
    wait(lambda: inside("sh", "-c", 'kill -0 "$(cat /tmp/axo.pid)" 2>/dev/null || echo stopped') == "stopped")
    if previous:
        subprocess.run(["docker", "cp", str(binary), container + ":/tmp/axottle-core"],check=True)
        subprocess.run(["docker","exec",container,"chmod","755","/tmp/axottle-core"],check=True)
    start()
    api("auth/login", login)
    if api("engine/capabilities")["engine"] != "embedded" or api(base + "delivery", headers=headers)["active"]:
        raise RuntimeError("unexpected engine or publication state")

    if not browser:
        assert delivery() == expected and publication() == saved
        print("Published delivery and internal host metadata unchanged after restart")
    original = read_draft(require_revision=True)
    missing=api(base+'compile',{},headers,422)
    assert missing["code"] == "flow.empty_graph"
    if original!=baseline: raise RuntimeError("upgrade changed the stored draft")
    if not api('engine/capabilities', headers=headers).get('flow_studio'):
        raise RuntimeError("new editor capability missing")
    if browser:
        with tempfile.TemporaryDirectory() as folder:
            secret = Path(folder)/'password'
            secret.write_text(login['password'])
            fixture = secrets.token_hex(18)
            subprocess.run(['docker','cp',str(Path(__file__).with_name('test-remna-fixture.pl')),container+':/tmp/mock.pl'],check=True)
            subprocess.run(['docker','exec',container,'chmod','444','/tmp/mock.pl'],check=True)
            subprocess.run(['docker','exec','-du','postgres',container,'env','AXO_FIXTURE='+fixture,'perl','/tmp/mock.pl'],check=True)
            for name in ['workspace','connections','directory','source-studio','diagnostics']:
                subprocess.run(['node',str(Path(__file__).with_name('test-'+name+'.cjs'))],check=True,
                    env={**os.environ,'AXOTTLE_TEST_REMNA_FIXTURE':fixture,'AXOTTLE_TEST_USER':login['username'],'AXOTTLE_TEST_PASSWORD_FILE':str(secret),'AXOTTLE_TEST_ORIGIN':origin})
    if previous:
        second = {"X-Axottle-Project": api("projects", {"name": "Second"})["id"]}
        second_pool = api("node-groups", {"name": "Transit"}, second, 201)["id"]
        assert first_pool != second_pool
        assert api("node-groups", {"name": "Transit"}, headers, 409)["code"] == "pool.name_taken"
        inside("sh","-ec",'kill -TERM "$(cat /tmp/axo.pid)"')
        wait(lambda: inside("sh","-c",'kill -0 "$(cat /tmp/axo.pid)" 2>/dev/null || echo stopped') == "stopped")
        subprocess.run(["docker","cp",str(previous),container+":/tmp/axottle-core"],check=True)
        subprocess.run(["docker","exec",container,"chmod","755","/tmp/axottle-core"],check=True)
        start()
        api("auth/login",login)
        if not browser:
            assert delivery() == expected and publication() == saved
            print("Published delivery and internal host metadata unchanged after rollback")
        if read_draft() != original:
            raise RuntimeError("rollback changed the stored draft")
        for owner, expected in [(headers, first_pool), (second, second_pool)]:
            pools = api("node-groups", headers=owner)["items"]
            assert [pool["id"] for pool in pools if pool["name"] == "Transit"] == [expected]
        print('Upgrade and rollback passed',previous)
    print("Embedded Core passed setup, resource checks, project isolation and persisted draft after restart")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path)
    parser.add_argument("--previous",type=Path)
    parser.add_argument("--browser",action="store_true")
    args=parser.parse_args()
    binary = args.binary.resolve(strict=True)
    container = subprocess.check_output(["docker", "run", "--rm", "-d", "-p", "127.0.0.1::19864",
                                         "-e", "POSTGRES_PASSWORD", "postgres:17"], text=True,
                                         env={**os.environ, "POSTGRES_PASSWORD": secrets.token_hex(24)}).strip()
    try:
        exercise(container, binary, args.previous, args.browser)
    finally:
        subprocess.run(["docker", "stop", "-t", "4", container], check=True, stdout=subprocess.DEVNULL)
