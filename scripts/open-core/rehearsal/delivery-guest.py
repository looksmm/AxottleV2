"""Only inside the disposable VM. Emit fixed checkpoints, never service logs."""
import hashlib
import json
import os
from pathlib import Path
import re
import runpy
import subprocess
import time

FIXTURE = Path("/opt/fixture")
KIT = Path("/usr/local/lib/axottle-delivery")
UNIT = "axottle-subscription-bootstrap.service"
CONTAINER = "remnawave-subscription-page"
BOOT = FIXTURE / "first-boot"
DOMAIN = "delivery.test"
STEPS = []


def mark(step):
    STEPS.append("DELIVERY_LAB " + step)
    with open("/dev/vdc", "r+b", buffering=0) as disk:
        disk.write("\n".join(STEPS).encode().ljust(65536, bytes(1)))
        os.fsync(disk.fileno())


def require(ok):
    if not ok:
        raise RuntimeError()


def run(*args, timeout=30, **kwargs):
    return subprocess.run(args, check=True, timeout=timeout, stdin=subprocess.DEVNULL,
                          stdout=subprocess.PIPE, stderr=subprocess.PIPE, **kwargs).stdout.strip()


def role(action):
    return json.loads(run("/usr/bin/python3", "-I", "-B", KIT / "role.py",
                          env={"SSH_ORIGINAL_COMMAND": action, "PATH": "/usr/sbin:/usr/bin:/sbin:/bin"}))


def prepare(data):
    require(not KIT.exists() and not Path("/opt/axottle-subscription").exists())
    require(not run("docker", "ps", "-aq"))
    # Execute the same prerequisites as the wizard on a real, empty host.
    # The offline guest already has the signed Ubuntu packages installed.
    for mode in ("check", "prepare"):
        result = subprocess.run(["/bin/bash", "-eu", FIXTURE / "node_install_subscription.sh"],
                                input=(mode + "\n10.0.2.15\n").encode(), capture_output=True, timeout=30)
        if result.returncode:
            mark("prerequisites-" + str(result.returncode))
            raise RuntimeError()
        if mode == "prepare":
            require(result.stdout.strip() == b"AXO_SUB_READY")
    mark("wizard-prerequisites")
    run("sha256sum", "--check", "images.sha256", cwd=FIXTURE)
    run("docker", "load", "-i", FIXTURE / "images.tar", timeout=140)
    compose = (FIXTURE / "compose.yml").read_text()
    for service in ("page", "caddy"):
        local = "axottle-lab-" + service + ":local"
        layers = json.loads((FIXTURE / (service + ".layers")).read_bytes())
        require(layers and layers == json.loads(run("docker", "image", "inspect", "-f",
                                                    "{{json .RootFS.Layers}}", local)))
        prefix = "  " + service + ":\n    image: "
        require(compose.count(prefix) == 1)
        image = compose.split(prefix)[1].splitlines()[0]
        require("@sha256:" in image)
        compose = compose.replace(prefix + image, prefix + local)
    mark("pinned-images")
    KIT.mkdir(mode=0o700)
    for name in ("bootstrap.py", "control.py", "role.py", "refresh.py", "snapshot.cjs",
                 "axottle-page-refresh.service", "axottle-page-refresh.timer", "horizon.tar.gz"):
        (KIT / name).write_bytes((FIXTURE / name).read_bytes())
    # No public DNS or public CA on the test network. Keep the delivery paths,
    # HTTPS verification, workers, timers and application code unchanged.
    ca = FIXTURE / "panel.crt"
    ca.write_text(data["cert"])
    ca.chmod(0o644)
    compose = compose.replace("    env_file: page.env", """    env_file: page.env
    extra_hosts:
      - "panel.test:10.0.2.90"
    environment:
      NODE_EXTRA_CA_CERTS: /panel.crt""").replace(
        "      - ./horizon:", "      - /opt/fixture/panel.crt:/panel.crt:ro\n      - ./horizon:")
    (KIT / "compose.yml").write_text(compose)
    caddy = (FIXTURE / "Caddyfile").read_text()
    issuer = "issuer acme {\n            disable_tlsalpn_challenge"
    require(caddy.count(issuer) == 1)
    (KIT / "Caddyfile").write_text(caddy.replace(issuer, "issuer internal {\n            lifetime 48h"))
    cfg = {"Origin": "192.0.0.9", "Target": "192.0.0.10", "Domain": DOMAIN, "Prefix": "sub",
           "PanelURL": "https://panel.test", "Token": data["token"],
           "HorizonSHA256": hashlib.sha256((KIT / "horizon.tar.gz").read_bytes()).hexdigest()}
    Path("/etc/axottle-delivery.json").write_text(json.dumps(cfg))
    (Path("/etc/systemd/system") / UNIT).write_bytes((FIXTURE / UNIT).read_bytes())
    run("systemctl", "daemon-reload")
    require(role("check")["Installation"] == "staged")
    mark("staged")
    require(role("install")["Installation"] == "running")
    mark("installing")
    try:
        run("systemctl", "start", UNIT, timeout=290)
    except subprocess.SubprocessError:
        journal = run("journalctl", "--no-pager", "-u", UNIT, "-u", "axottle-page-refresh.service")
        for key in ("docker", "config", "up -d", "pull", "refresh", "systemctl", "Docker command",
                    "snapshot", "failed", "timeout", "pm2"):
            if key.encode() in journal:
                mark("unit-" + key.lower().replace(" ", "-"))
        raise
    mark("bootstrap-complete")
    run("docker", "cp", "axottle-subscription-caddy-1:/data/caddy/pki/authorities/local/root.crt",
        "/usr/local/share/ca-certificates/guest-caddy.crt")
    run("update-ca-certificates", timeout=50)


def check(short):
    run("systemctl", "is-enabled", "--quiet", "axottle-page-refresh.timer")
    for _ in range(60):
        try:
            state = role("check")
            if state.get("Synced") and state.get("HTTPS") and state["Installed"] and state["Pages"] > 0:
                break
        except subprocess.CalledProcessError:
            pass
        time.sleep(2)
    else:
        raise RuntimeError()
    mark("https-and-sync")
    control = runpy.run_path("/usr/local/lib/axottle-subscription.py")
    path = "/sub/" + short
    request = control["request"]
    code, html, cookie, days = request(DOMAIN, "127.0.0.1", path)
    require(code == 200 and days >= 1 and cookie and b"data-panel=" in html)
    asset = re.search(rb'"/(assets/horizon-([0-9a-f]{64})\.js)"', html)
    require(asset)
    code, js, _, _ = request(DOMAIN, "127.0.0.1", "/" + asset[1].decode(), cookie=cookie)
    require(code == 200 and hashlib.sha256(js).hexdigest().encode() == asset[2])
    mark("browser-and-assets")
    for agent in ("Happ/3.5.0", "INCY/1.0"):
        code, body, _, _ = request(DOMAIN, "127.0.0.1", path, agent=agent)
        require(code == 200 and body.strip() and b"data-panel=" not in body)
    mark("client-profiles")


def main():
    os.umask(0o077)
    mark("boot")
    run("ip", "link", "set", "eth0", "up")
    run("ip", "address", "replace", "10.0.2.15/24", "dev", "eth0")
    run("ip", "route", "replace", "default", "via", "10.0.2.2")
    run("systemctl", "is-active", "--quiet", "docker.service")
    with open("/dev/vdb", "rb") as fp:
        data = json.loads(fp.read(65536).rstrip(b"\0"))
    boot_id = Path("/proc/sys/kernel/random/boot_id").read_text().strip()
    if not BOOT.exists():
        prepare(data)
        check(data["short"])
        BOOT.write_text(boot_id)
        mark("installed")
    else:
        require(boot_id != BOOT.read_text())
        check(data["short"])
        mark("restored-after-cold-boot")


if (__name__ == "__main__" and "axottle_lab=1" in Path("/proc/cmdline").read_text().split()
        and Path("/sys/class/dmi/id/product_name").read_text().strip() == "AxottleDeliveryLab"):
    try:
        main()
    except Exception as exc:
        # Never publish argv, API replies, HTML, paths or Docker logs.
        frame = exc.__traceback__
        while (frame.tb_next and frame.tb_next.tb_frame.f_code.co_filename == __file__
               and frame.tb_next.tb_frame.f_code.co_name not in ("require", "run")):
            frame = frame.tb_next
        mark("failed-at-" + str(frame.tb_lineno))
    finally:
        run("systemctl", "--no-block", "poweroff")
