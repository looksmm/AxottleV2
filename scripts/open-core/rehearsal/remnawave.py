"""Loopback-only clients for the disposable Remnawave workflow."""
from contextlib import contextmanager
from datetime import datetime, timedelta, timezone
from http.client import HTTPSConnection
from http.cookies import SimpleCookie
from urllib.parse import unquote, urlsplit
import base64
import importlib.util
import json
import os
import re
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
    env = {"PATH": os.environ["PATH"], "HOME": str(root), "RUNNER_ENVIRONMENT": os.environ["RUNNER_ENVIRONMENT"]}
    subprocess.run(["node", "scripts/browser/remnawave-fixture.cjs", root],
                   env=env, stdin=subprocess.DEVNULL, check=True, timeout=60)
    key = root / "api-key"
    token = key.read_text()
    key.unlink()
    return token


def check_profile(body, remarks=None):
    """Compare every endpoint. A warning alongside a usable host must fail."""
    profile = base64.b64decode(b"".join(body.split()), validate=True).decode()
    links = [urlsplit(line) for line in profile.splitlines() if line.strip()]
    if remarks is None:
        require(len(links) == 1 and links[0].scheme == "ss" and
                (links[0].hostname, links[0].port) == ("192.0.2.33", 1234),
                "expected the isolated subscription host")
        return
    require(links and all(link.scheme == "vless" and (link.hostname, link.port) == ("0.0.0.0", 1)
                          for link in links), "restricted subscription still serves endpoints")
    require([unquote(link.fragment) for link in links] == remarks, "wrong subscription remarks")


def verify_probe(root, headers, connection, username, short):
    # Core reads this inventory on demand. No SSH key or external server exists.
    (root / "subscription.json").write_text(json.dumps({
        "Project": "rw-lab", "Connection": connection, "Domain": "panel.test", "Prefix": "sub",
        "Origin": "192.0.2.10", "Target": "192.0.2.11", "Identity": str(root / "absent-key"),
        "OriginKey": "SHA256:" + "o" * 43, "TargetKey": "SHA256:" + "t" * 43,
    }))
    path = "/api/v1/subscription-page/server?connection_id=" + connection + "&view="

    def read(source):
        state, _ = lab.request(path + "agent", headers=headers)
        serialized = json.dumps(state)
        require(username not in serialized and short not in serialized,
                "service account data returned to browser")
        main, = [t for t in state["targets"] if t["kind"] == "main"]
        require(main["probe_config"]["source"] == source, "wrong service account source")
        return {"id": "", "version": main["version"], "revision": main["probe_config"]["revision"]}

    bind = dict(read("none"), action="assign", username=username, dedicated=True)
    saved, _ = lab.request(path + "probe", bind, headers, timeout=20)
    require(saved == {"ok": True}, "service account assignment failed")
    cleared, _ = lab.request(path + "probe", dict(read("panel"), action="clear"), headers)
    require(cleared == {"ok": True}, "service account removal failed")
    read("none")


def delivery_vm(root, token, short):
    # The guest receives only its disk, the disposable fixture and a TCP
    # forward to our loopback HTTPS proxy. No route to the public Internet.
    disk = root / "fixture.img"
    config = json.dumps({"token": token, "short": short, "cert": (root / "cert").read_text()}).encode()
    require(len(config) < 65536, "oversized VM fixture")
    disk.write_bytes(config.ljust(65536, bytes(1)))
    command = []
    cpu = "max"
    if Path("/dev/kvm").exists():
        cpu = "host"
        if not os.access("/dev/kvm", os.R_OK | os.W_OK):
            # Hosted runners allow noninteractive sudo to root. Drop back to
            # the runner UID with only the device group before starting QEMU.
            command.extend(["sudo", "-n", "setpriv", "--reuid", str(os.getuid()), "--regid", "kvm",
                            "--clear-groups", "--no-new-privs", "--"])
    command += ["qemu-system-x86_64", "-nodefaults", "-display", "none", "-no-reboot",
                "-accel", "kvm" if cpu == "host" else "tcg", "-cpu", cpu, "-m", "2560", "-smp", "2",
                "-smbios", "type=1,product=AxottleDeliveryLab", "-kernel", "vmlinuz", "-initrd", "initrd",
                "-append", "root=/dev/vda rw console=ttyS0 net.ifnames=0 panic=1 systemd.show_status=yes axottle_lab=1",
                "-drive", "file=guest.img,if=virtio,format=raw",
                "-drive", "file=fixture.img,if=virtio,format=raw,readonly=on",
                "-drive", "file=result.img,if=virtio,format=raw",
                "-netdev", "user,id=lab,restrict=on,guestfwd=tcp:10.0.2.90:443-cmd:/usr/bin/socat - TCP:127.0.0.1:18443",
                "-device", "virtio-net-pci,netdev=lab,romfile="]
    print("Starting isolated Ubuntu delivery VM", cpu, flush=True)
    for expected in ("installed", "restored-after-cold-boot"):
        log = root / (expected + ".console")
        result = root / "result.img"
        result.write_bytes(bytes(65536))
        try:
            subprocess.run(command + ["-serial", "file:" + log.name], cwd=root,
                           stdin=subprocess.DEVNULL, check=True, timeout=360)
        finally:
            # Only short fixed checkpoints may enter the public workflow log.
            boot = log.read_bytes() if log.is_file() else b""
            signs = ["Linux version", "initramfs", "vda", "EXT4-fs", "systemd[1]", "Docker",
                     "Check a clean", "Failed to", "No working init", "Unable to mount",
                     "Kernel panic", "Out of memory", "reboot:", "Power down"]
            print("Guest boot", len(boot), [s for s in signs if s.encode() in boot], flush=True)
            steps = re.findall(rb"DELIVERY_LAB ([a-z0-9-]{1,48})", result.read_bytes())
            print("Guest checkpoints", [v.decode() for v in steps], flush=True)
        require(steps and steps[-1].decode() == expected, "delivery VM did not confirm " + expected)
    print("Verified HTTPS, browser assets and client profiles after a full cold boot", flush=True)


def subscription_cycle(root, headers, connection, token):
    context = ssl.create_default_context(cafile=str(root / "cert"))

    def fetch(path, method="GET", data=None, *, public=False):
        # Always dial our nginx listener. Never follow URLs supplied by an API.
        client = HTTPSConnection("127.0.0.1", PORT, timeout=10, context=context)
        try:
            request_headers = {"User-Agent": "AxottleLab/1.0", "Cache-Control": "no-cache"}
            if not public:
                request_headers.update({"Authorization": "Bearer " + token, "Content-Type": "application/json"})
            client.request(method, path, None if data is None else json.dumps(data), request_headers)
            response = client.getresponse()
            label = "subscription" if public else path
            require(response.status in (200, 201), f"{method} {label} returned {response.status}")
            body = response.read()
            return body if public else json.loads(body)["response"]
        finally:
            client.close()

    profile = fetch("/api/config-profiles")["configProfiles"][0]
    inbound = profile["inbounds"][0]["uuid"]
    squad = fetch("/api/internal-squads", "POST", {"name": "AxottleProbe", "inbounds": [inbound]})
    fetch("/api/hosts", "POST", {
        "inbound": {"configProfileUuid": profile["uuid"], "configProfileInboundUuid": inbound},
        "address": "192.0.2.33", "port": 1234, "remark": "AxottleProbe",
    })
    settings = fetch("/api/subscription-settings")
    require(settings["isShowCustomRemarks"], "expected default custom remarks")
    username = "axottle_probe"
    # CreateUser accepts LIMITED. Exercise its real response and quota reset
    # without generating traffic or writing a usage counter in the database.
    initial_expiry = datetime.now(timezone.utc) + timedelta(days=1)
    user = fetch("/api/users", "POST", {
        "username": username, "tag": "AXOTTLE_PROBE", "hwidDeviceLimit": 0,
        "status": "LIMITED", "trafficLimitBytes": 1 << 30,
        "expireAt": initial_expiry.isoformat(), "activeInternalSquads": [squad["uuid"]],
    })
    short = user["shortUuid"]
    require(short and all(c.isascii() and (c.isalnum() or c in "_-") for c in short),
            "unexpected service account identifier")
    path = "/sub/" + short

    def account():
        current = fetch("/api/users/by-username/" + username)
        require(current["username"] == username and current["tag"] == "AXOTTLE_PROBE" and
                current["id"] == user["id"] > 0 and current["shortUuid"] == short and
                current["hwidDeviceLimit"] == 0 and current["externalSquadUuid"] is None and
                current["subscriptionUrl"] == "https://panel.test" + path, "service account identity changed")
        return current["status"]

    def check(status, message=None):
        require(account() == status, "expected subscription state " + status)
        check_profile(fetch(path, public=True), settings["customRemarks"][message] if message else None)

    check("LIMITED", "limitedUsers")
    fetch("/api/users", "PATCH", {"username": username, "trafficLimitBytes": 0})
    check("ACTIVE")
    print("Same subscription verified through LIMITED and quota removal", flush=True)

    deadline = datetime.now(timezone.utc) + timedelta(seconds=20)
    fetch("/api/users", "PATCH", {"username": username, "expireAt": deadline.isoformat()})
    # The 3.4.11 scheduler checks expired users every 30 seconds. Wait for
    # its actual transition, without writing the status or the database.
    limit = time.monotonic() + 100
    while account() != "EXPIRED":
        require(time.monotonic() < limit, "subscription did not expire")
        time.sleep(3)
    check("EXPIRED", "expiredUsers")
    fetch("/api/users", "PATCH", {"username": username, "expireAt": (deadline + timedelta(days=1)).isoformat()})
    check("ACTIVE")
    fetch("/api/users", "PATCH", {"username": username, "status": "DISABLED"})
    check("DISABLED", "disabledUsers")
    fetch("/api/users", "PATCH", {"username": username, "status": "ACTIVE"})
    check("ACTIVE")
    print("Same subscription verified through expiration, renewal, disable and reactivation", flush=True)
    verify_probe(root, headers, connection, username, short)
    check("ACTIVE")
    print("Assigned and detached the service account without changing the subscription", flush=True)
    delivery_vm(root, token, short)
    check("ACTIVE")
    # Last, so the synthetic XRAY_JSON policy and hidden Hosts cannot
    # influence the earlier account, subscription page or recovery checks.
    params = json.dumps({"token": token, "cert": (root / "cert").read_text()}).encode()
    subprocess.run([root / "issued.test", "-test.v", "-test.count=1", "-test.timeout=90s",
                    "-test.run=^TestRemnawaveIssuedProfiles$"],
                   env={"AXOTTLE_TEST_REMNAWAVE_LOOPBACK": "1"}, cwd=root,
                   input=params, timeout=100, check=True)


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
        print("Created isolated Remnawave account, squad, node record and temporary API key", flush=True)
        conn, _ = lab.request(connections, {"name": "Remnawave", "api_url": BASE, "api_token": token}, headers)
        require(conn["status"] == "pending" and token not in json.dumps(conn), "unexpected saved connection")
        route = connections + "/" + conn["id"]
        checked, _ = lab.request(route + "/test", {}, headers, timeout=20)
        require(checked.get("ok") is True, "saved API key check failed")
        first, _ = lab.request(route + "/sync", {}, headers, timeout=40)
        require(first.get("snapshot_saved") is True and first["squads_count"] >= 1 and
                first["nodes_count"] == 1 and first["synced_at"], "incomplete initial sync")
        query = """SELECT row_to_json(n) FROM remnawave_nodes_snapshot n"""
        snapshot = lab.sql(db, query)
        node = json.loads(snapshot)
        require(node["connection_id"] == conn["id"] and node["name"] == "AxottleLabNode" and
                node["remnawave_node_id"] == node["raw_json"]["uuid"] and
                node["raw_json"]["countryCode"] == "NL", "wrong node in saved snapshot")
        squads, _ = lab.request("/api/v1/remnawave/internal-squads?connection_id=" + conn["id"], headers=headers)
        require("AxottleLab" in json.dumps(squads) and token not in json.dumps(squads), "test squad unavailable")
        print("Core confirmed the saved key and synchronized nodes, profiles and squads", flush=True)
    failed, _ = lab.request(route + "/sync", {}, headers, 502, timeout=40)
    require(failed["ok"] is False and failed["snapshot_saved"] is False and
            failed["synced_at"] == first["synced_at"] and len(failed["failed_resources"]) == 3,
            "proxy outage overwrote the last good sync")
    require(lab.sql(db, query) == snapshot, "node record changed during outage")
    with proxy(root):
        recovered, _ = lab.request(route + "/sync", {}, headers, timeout=40)
        require(recovered["ok"] is True and recovered["snapshot_saved"] is True and
                recovered["squads_count"] == first["squads_count"] and recovered["nodes_count"] == 1 and
                lab.newer_observation(first["synced_at"], recovered["synced_at"]), "sync did not recover")
        current = json.loads(lab.sql(db, query))
        require(current["remnawave_node_id"] == node["remnawave_node_id"] and
                current["updated_at"] != node["updated_at"], "node record did not refresh")
        print("Remnawave proxy outage preserved the last good sync. Recovery verified", flush=True)
        subscription_cycle(root, headers, conn["id"], token)


def main(root):
    require(os.getenv("RUNNER_ENVIRONMENT") == "github-hosted" and os.getenv("GITHUB_REPOSITORY") == "looksmm/AxottleV2"
            and os.geteuid() != 0 and root.stat().st_mode & 0o077 == 0, "disposable runner required")
    os.umask(0o077)
    live = root / "live"
    live.mkdir()
    binary = live / "axottle"
    shutil.copy2(Path(os.environ["RUNNER_TEMP"]) / "axottle", binary)
    (live / "core.env").write_text(f"AXOTTLE_HOST={lab.HOST}\nAXOTTLE_PORT={lab.PORT}\nSSL_CERT_FILE={root}/cert\n"
                                   f"AXOTTLE_SUBSCRIPTION_SERVER={root}/subscription.json\n")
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
