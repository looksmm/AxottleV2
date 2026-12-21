"""Loopback-only clients for the disposable Remnawave workflow."""
from contextlib import contextmanager
from http.client import HTTPSConnection
from http.cookies import SimpleCookie
import importlib.util
import json
import os
from pathlib import Path
import secrets
import shutil
import socket
import ssl
import subprocess
import sys
import time

spec = importlib.util.spec_from_file_location('lab', Path(__file__).with_name('run.py'))
lab = importlib.util.module_from_spec(spec)
spec.loader.exec_module(lab)
require = lab.require
PORT = 18443
BASE = f"https://127.0.0.1:{PORT}/api"


@contextmanager
def proxy(root):
    nginx = Path(os.environ["RUNNER_TEMP"]) / "nginx-fixture/usr/sbin/nginx"
    with subprocess.Popen([nginx, "-p", str(root) + "/", "-c", "nginx.conf", "-e", "stderr"],
                          cwd=root, env={"PATH": os.environ["PATH"]}, stdin=subprocess.DEVNULL,
                          stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL) as proc:
        try:
            deadline = time.monotonic() + 10
            while True:
                require(proc.poll() is None and time.monotonic() < deadline, "proxy startup failed")
                try:
                    with socket.create_connection(("127.0.0.1", PORT), timeout=1):
                        break
                except OSError:
                    time.sleep(0.1)
            yield
        finally:
            proc.terminate()
            try:
                proc.wait(5)
            except subprocess.TimeoutExpired:
                proc.kill()
                raise


def create_fixture(root):
    tls = ssl.create_default_context(cafile=str(root / "cert"))

    def post(path, body, session=None):
        headers = {"Content-Type": "application/json", "User-Agent": "AxottleV2-Integration/1"}
        if session:
            headers["Authorization"] = "Bearer " + session
        conn = HTTPSConnection("127.0.0.1", PORT, context=tls, timeout=15)
        try:
            conn.request("POST", "/api/" + path, json.dumps(body), headers)
            reply = conn.getresponse()
            require(reply.status in (200, 201), f"Remnawave setup failed at {path}, HTTP {reply.status}")
            return json.loads(reply.read(1 << 20))["response"]
        finally:
            conn.close()

    session = post("auth/register", {"username": "axottle", "password": "Ax9" + secrets.token_hex(24)})["accessToken"]
    squad = post("internal-squads", {"name": "AxottleLab", "inbounds": []}, session)
    require(squad["name"] == "AxottleLab", "test squad missing")
    token = post("tokens", {"name": "AxottleLab", "expiresInDays": 1}, session)["token"]
    require(isinstance(token, str) and token, "test token missing")
    return token


def exercise(root, db, live):
    credentials = {"username": "demo_owner", "password": secrets.token_hex(18)}
    setup = (live / "data/bootstrap.token").read_text().strip()
    lab.request("/api/v1/setup/admin", credentials, {"X-Axottle-Setup-Token": setup}, 201)
    _, cookie = lab.request("/api/v1/auth/login", credentials)
    headers = {"Cookie": "axo_session=" + SimpleCookie(cookie)["axo_session"].value,
               "X-Axottle-Project": "rw-lab", "Origin": f"http://{lab.HOST}:{lab.PORT}"}
    lab.sql(db, "INSERT INTO projects(id,name) VALUES ('rw-lab','Integration')")
    connections = "/api/v1/remnawave/connections"
    with proxy(root):
        token = create_fixture(root)
        print("Created isolated Remnawave account, squad and temporary API key", flush=True)
        conn, _ = lab.request(connections, {"name": "Remnawave", "api_url": BASE, "api_token": token}, headers)
        require(conn["status"] == "pending" and token not in json.dumps(conn), "unexpected saved connection")
        route = connections + "/" + conn["id"]
        checked, _ = lab.request(route + "/test", {}, headers, timeout=20)
        require(checked.get("ok") is True, "saved API key check failed")
        first, _ = lab.request(route + "/sync", {}, headers, timeout=40)
        require(first.get("snapshot_saved") is True and first["squads_count"] >= 1 and
                first["nodes_count"] == 0 and first["synced_at"], "incomplete initial sync")
        squads, _ = lab.request("/api/v1/remnawave/internal-squads?connection_id=" + conn["id"], headers=headers)
        require("AxottleLab" in json.dumps(squads) and token not in json.dumps(squads), "test squad unavailable")
        print("Core confirmed the saved key and synchronized nodes, profiles and squads", flush=True)
    failed, _ = lab.request(route + "/sync", {}, headers, 502, timeout=40)
    require(failed["ok"] is False and failed["snapshot_saved"] is False and
            failed["synced_at"] == first["synced_at"] and len(failed["failed_resources"]) == 3,
            "proxy outage overwrote the last good sync")
    with proxy(root):
        recovered, _ = lab.request(route + "/sync", {}, headers, timeout=40)
        require(recovered["ok"] is True and recovered["snapshot_saved"] is True and
                recovered["squads_count"] == first["squads_count"] and
                lab.newer_observation(first["synced_at"], recovered["synced_at"]), "sync did not recover")
    print("Remnawave proxy outage preserved the last good sync. Recovery verified", flush=True)


def main(root):
    require(os.getenv("RUNNER_ENVIRONMENT") == "github-hosted" and os.getenv("GITHUB_REPOSITORY") == "looksmm/AxottleV2"
            and os.geteuid() != 0 and root.stat().st_mode & 0o077 == 0, "disposable runner required")
    os.umask(0o077)
    live = root / "live"
    live.mkdir()
    binary = live / "axottle"
    shutil.copy2(Path(os.environ["RUNNER_TEMP"]) / "axottle", binary)
    (live / "core.env").write_text(f"AXOTTLE_HOST={lab.HOST}\nAXOTTLE_PORT={lab.PORT}\nSSL_CERT_FILE={root}/cert\n")
    cluster = lab.Cluster(root)
    try:
        cluster.start()
        lab.command("createuser", "--no-superuser", "--no-createdb", "--no-createrole", lab.ROLE, env=cluster.env)
        db = cluster.create()
        with lab.serve(live, db, lab.digest(binary)):
            exercise(root, db, live)
    finally:
        cluster.stop()


if __name__ == "__main__":
    main(Path(sys.argv[1]))
