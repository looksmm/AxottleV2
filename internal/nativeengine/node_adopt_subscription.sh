# Appended to sshReadiness. Read the five fields from the SSH channel,
# separately from the program. No credentials or host output go back to Core.
[[ -x /usr/bin/python3 ]] || exit 90
/usr/bin/python3 -I -B - 3<&0 <<'AXOTTLE_ADOPT' || exit $?
import fcntl
import hashlib
import ipaddress
import json
import os
from pathlib import Path
import re
import runpy
import stat
import subprocess
import sys
import tarfile
import tempfile

BASE = Path("/")
ROLE = BASE / "opt/axottle-subscription"
LIB = BASE / "usr/local/lib"
CONTROL = LIB / "axottle-subscription.py"
INVENTORY = BASE / "etc/axottle-subscription.json"
UNITS = BASE / "etc/systemd/system"
LOCK = BASE / "run/axottle-subscription.lock"
PROBE = "/_axottle_probe_204"
# Allow adopting unmodified 1.24 controllers before the agent updates them.
PREVIOUS_SCRIPTS = {
    "control.py": "e3a3cec1920c28a59dcfad69f400c83a01d8afa6dc562a776a2ddcdb44dd76da",
    "refresh.py": "8c38e04bfb08bb48fa1ae30c4d0ed469062dbd49e36fd92783dd48a52d2033dd"
}
ASSETS = {
    "compose.yml": "1e02aa37f59a247adf0fd1104ad229f3e6827c7f2526ab712e55bb05f2eebce1",
    "control.py": "0136800600c0b2bbd2efb19be4599807a184a2b3dcf71b6d8c5bbe77c1c1a8f1",
    "Caddyfile": "78662f9dddeed618cec0a543366b4e9b19894230d8fc5e61ad5b71d2dd803777",
    "refresh.py": "ec2d84f17a6f0acfa659aec72dc026f614d3cd370902bc1c6105743202cda6ab",
    "axottle-page-refresh.service": "6349eb971dd3881eb4ae958a6ea70391e47eb94dfa9ebf6eb0a9038307894d62",
    "axottle-page-refresh.timer": "b509a157a4be0951230b20f864a2db871e2240b5694b9ff51ba4478363212239",
    "snapshot.cjs": "0bc99ad8d5bebbf4141404d174e6d507be088d32a2f419d6e4bdc0cf0b0f1b5c",
}


def require(ok, code):
    if not ok:
        sys.exit(code)


def identity():
    with os.fdopen(3, "rb") as channel:
        op, domain, target, origin, prefix, end = channel.read(1025).decode("ascii").split("\n")
    require(not end and op in ("check", "backup") and len(domain) <= 253 and "." in domain
            and not domain.split(".")[-1].isdigit()
            and all(re.fullmatch(r"[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?", part) for part in domain.split("."))
            and re.fullmatch(r"[A-Za-z0-9_-]{0,100}", prefix) and prefix != PROBE[1:]
            and target != origin, 90)
    for value in (target, origin):
        ip = ipaddress.IPv4Address(value)
        require(ip.is_global and not ip.is_multicast and str(ip) == value, 90)
    return op, dict(Role="target", Probe=PROBE, Domain=domain, Target=target, Origin=origin, Prefix=prefix)


def directory(path):
    while path != BASE:
        info = path.lstat()
        require(stat.S_ISDIR(info.st_mode) and info.st_uid == os.geteuid() and not info.st_mode & 0o022, 92)
        path = path.parent


def regular(path, mode):
    directory(path.parent)
    info = path.lstat()
    require(info.st_mode == stat.S_IFREG | mode and info.st_uid == os.geteuid()
            and info.st_nlink == 1 and 0 < info.st_size <= 65536, 92)


def unique(pairs):
    require(len(pairs) == len(dict(pairs)), 91)
    return dict(pairs)


def files(want):
    directory(ROLE / "horizon")
    require(stat.S_IMODE(ROLE.lstat().st_mode) == 0o700, 92)
    regular(INVENTORY, 0o600)
    regular(ROLE / ".env", 0o600)
    regular(ROLE / "page.env", 0o600)
    try:
        actual = json.loads(INVENTORY.read_bytes(), object_pairs_hook=unique)
        # Older installations use a site-specific local health endpoint.
        # It comes only from the root-owned target inventory.
        require(isinstance(actual, dict) and isinstance(actual.get("Probe"), str)
                and re.fullmatch(r"/_[a-z0-9_-]{1,63}_probe_204", actual["Probe"])
                and actual["Probe"][1:] != want["Prefix"], 91)
        want["Probe"] = actual["Probe"]
        require(actual == want, 91)
    except ValueError:
        sys.exit(91)
    for conflict in ("opt/remnanode", "opt/axottle-looksmm/native/current", "etc/axottlev2",
                     "etc/axottle-agent/agent.env", "etc/axottle-delivery.json",
                     "etc/systemd/system/axottle-agent.service", "etc/axottle/franchise-edge.json",
                     "etc/axottle/partner-edge.json", "usr/local/lib/axottle-delivery",
                     "etc/systemd/system/axottle-subscription-bootstrap.service"):
        require(not os.path.lexists(BASE / conflict), 94)
    for p in ROLE.iterdir():
        require(not p.name.startswith(".partner-edge") and p.name not in
                ("compose.yaml", "docker-compose.yml", "docker-compose.yaml")
                and "compose.override." not in p.name, 94)
    installed = {
        CONTROL: "control.py",
        LIB / "axottle-page-refresh/refresh.py": "refresh.py",
        LIB / "axottle-page-refresh/snapshot.cjs": "snapshot.cjs",
        UNITS / "axottle-page-refresh.service": "axottle-page-refresh.service",
        UNITS / "axottle-page-refresh.timer": "axottle-page-refresh.timer",
    }
    # Manual installations can keep additional copies of installed assets.
    for name in ASSETS:
        path = ROLE / name
        if name in ("compose.yml", "Caddyfile", "snapshot.cjs") or os.path.lexists(path):
            installed[path] = name
    for path, name in installed.items():
        regular(path, 0o755 if path == CONTROL else 0o644)
        digest = hashlib.sha256(path.read_bytes()).hexdigest()
        require(digest in (ASSETS[name], PREVIOUS_SCRIPTS.get(name)), 93)
    return [INVENTORY, ROLE / ".env", ROLE / "page.env", *installed]


def run(*args, missing_ok=False):
    p = subprocess.run(args, timeout=8, stdin=subprocess.DEVNULL,
                       stdout=subprocess.PIPE, stderr=subprocess.DEVNULL,
                       env={"PATH": "/usr/sbin:/usr/bin:/sbin:/bin", "HOME": "/root"})
    # systemctl may report an unknown unit with exit status 4.
    if not (missing_ok and p.returncode == 4):
        p.check_returncode()
    return p.stdout.strip()


def services():
    for unit in ("axottle-agent.service", "axottle-subscription-bootstrap.service"):
        require(run("systemctl", "show", "-p", "LoadState", "--value", unit, missing_ok=True) == b"not-found", 94)
    for unit in ("axottle-page-refresh.service", "axottle-page-refresh.timer"):
        require(not run("systemctl", "show", "-p", "DropInPaths", "--value", unit), 94)
    require(run("docker", "context", "inspect", "--format", "{{.Endpoints.docker.Host}}")
            == b"unix:///var/run/docker.sock", 95)
    run("docker", "compose", "version", "--short")
    label = '{{.Names}} {{.State}} {{.Label "com.docker.compose.project"}} {{.Label "com.docker.compose.service"}}'
    require(sorted(run("docker", "ps", "-a", "--format", label).splitlines()) == [
        b"axottle-subscription-caddy-1 running axottle-subscription caddy",
        b"remnawave-subscription-page running axottle-subscription page",
    ], 95)
    require(sorted(run("docker", "volume", "ls", "--format", "{{.Name}}").splitlines()) ==
            [b"axottle-subscription_config", b"axottle-subscription_data"], 95)


def backup(paths):
    # The two private files are copied verbatim, never interpreted. Publish
    # only a complete, verified local copy. Never replace an earlier backup.
    folder = BASE / "var/backups"
    directory(folder)
    entries = {str(path.relative_to(BASE)): path for path in paths}
    with tempfile.NamedTemporaryFile(dir=folder, prefix=".axottle-sub-") as out:
        with tarfile.open(fileobj=out, mode="w:gz") as archive:
            for name, path in entries.items():
                archive.add(path, arcname=name, recursive=False)
        out.flush()
        os.fsync(out.fileno())
        out.seek(0)
        with tarfile.open(fileobj=out, mode="r:gz") as archive:
            require(archive.getnames() == list(entries), 98)
            for item in archive.getmembers():
                require(item.isfile() and archive.extractfile(item).read() == entries[item.name].read_bytes(), 98)
        os.link(out.name, folder / (Path(out.name).name[1:] + ".tar.gz"))


os.umask(0o077)
stage = 90
try:
    op, want = identity()
    stage = 92
    directory(LOCK.parent)
    lock = os.open(LOCK, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK)
    info = os.fstat(lock)
    require(info.st_mode == stat.S_IFREG | 0o600 and info.st_uid == os.geteuid() and info.st_nlink == 1, 92)
    stage = 96
    fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
    stage = 92
    paths = files(want)
    stage = 95
    services()
    stage = 97
    # The lock is already held. Run only the packaged target's read-only
    # operation, including its local HTTPS probe and page snapshot comparison.
    result = runpy.run_path(str(CONTROL))["target"](want, "check")
    require(result.get("Installed") and result.get("HTTPS") and result.get("Days", 0) > 0
            and result.get("Synced") and result.get("Pages", 0) > 0, 97)
    if op == "backup":
        stage = 98
        backup(paths)
except (OSError, ValueError, subprocess.SubprocessError, tarfile.TarError):
    sys.exit(stage)
except Exception:
    sys.exit(99)
AXOTTLE_ADOPT
