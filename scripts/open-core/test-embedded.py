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


def exercise(container, binary):
    def inside(*args):
        return subprocess.check_output(["docker", "exec", "-u", "postgres", container, *args], text=True).strip()

    wait(lambda: subprocess.call(["docker", "exec", container, "pg_isready", "-h", "127.0.0.1", "-U", "postgres"],
                               stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL) == 0)
    subprocess.run(["docker", "cp", str(binary), container + ":/tmp/axottle-core"], check=True)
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
            res = session.open(req, timeout=5)
        except urllib.error.HTTPError as error:
            res = error
        with res:
            if res.status != status:
                raise RuntimeError(f"{path} returned {res.status}, expected {status}")
            return json.loads(res.read()) if status == 200 or status == 201 else None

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
    for path in ["engine/backups", "nodes", "health/settings", "security/readiness", "franchises",
                 "geo-assets/direct", "health/external-providers", "search?q=Test", "notifications/telegram"]:
        api(path, headers=headers)
    base = "connection-units/" + flow + "/"
    for path in ["resources", "graph", "versions", "configurator", "delivery", "xray-json"]:
        api(base + path, headers=headers)
    api(base + "delivery", headers={"X-Axottle-Project": "different"}, status=403)
    inside("sh", "-ec", 'pid=$(cat /tmp/axo.pid); kill -TERM "$pid"')
    wait(lambda: inside("sh", "-c", 'kill -0 "$(cat /tmp/axo.pid)" 2>/dev/null || echo stopped') == "stopped")
    start()
    api("auth/login", login)
    if api("engine/capabilities")["engine"] != "embedded" or api(base + "delivery", headers=headers)["active"]:
        raise RuntimeError("unexpected engine or publication state")
    print("Embedded Core passed setup, resource checks, project isolation and persisted draft after restart")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path)
    binary = parser.parse_args().binary.resolve(strict=True)
    container = subprocess.check_output(["docker", "run", "--rm", "-d", "-p", "127.0.0.1::19864",
                                         "-e", "POSTGRES_PASSWORD", "postgres:17"], text=True,
                                         env={**os.environ, "POSTGRES_PASSWORD": secrets.token_hex(24)}).strip()
    try:
        exercise(container, binary)
    finally:
        subprocess.run(["docker", "stop", "-t", "4", container], check=True, stdout=subprocess.DEVNULL)
