"""Install the verified local panel and its default systemd protection on a fresh host."""
import hashlib
import os
from pathlib import Path
import platform
import re
import stat
import subprocess
import sys
import tempfile

BUNDLE = Path(__file__).resolve().parents[2]
SECURITY = "packaging/security"
BINARY = "/usr/local/lib/axottlev2/axottle"
ENV_FILE = "/etc/axottlev2/core.env"
MANAGED = "/etc/axottlev2/managed-ssh"
PROFILE = "/etc/fail2ban/jail.d/axottlev2-sshd.local"
CLIENT = "/usr/bin/fail2ban-client"
JAIL = "axottlev2-sshd"
UNITS = ("axottlev2.service", "axottle-ssh.service", "axottle-ssh.timer",
         "axottlev2-guard.service", "axottlev2-guard.timer")
UPDATE_UNITS = ("axottlev2-update.socket", "axottlev2-update@.service")


def stable(build):
    return bool(re.match(rb"^AxottleV2-[0-9]+[.][0-9]+[.][0-9]+-linux-(amd64|arm64)\n", build))


def verified(bundle):
    # A checksum detects incomplete archives. Authenticating the source of the
    # development archive remains the responsibility of the operator.
    bundle = bundle.resolve()
    sums = {}
    update_files = [SECURITY + "/" + n for n in UPDATE_UNITS]
    for line in (bundle / "SHA256SUMS").read_text().splitlines():
        digest, name = line.split("  ", 1)
        if (name in sums or ".." in Path(name).parts or Path(name).is_absolute()
                or (name not in update_files and not re.fullmatch(r"[a-z0-9A-Z._/-]+", name))):
            raise ValueError("Invalid archive manifest")
        sums[name] = digest
    needed = ["axottle", "install.sh", "BUILD.txt", SECURITY + "/install_local.py",
              SECURITY + "/axottle-sshd.local"] + [SECURITY + "/" + n for n in UNITS]
    if not set(needed).issubset(sums):
        raise ValueError("Missing security files in the manifest")
    files = {}
    for name, digest in sums.items():
        path = bundle / name
        if not path.resolve().is_relative_to(bundle) or path.is_symlink() or not path.is_file():
            raise ValueError("Unsafe archive entry")
        data = path.read_bytes()
        if hashlib.sha256(data).hexdigest() != digest:
            raise ValueError("Archive checksum mismatch for " + name)
        if name in needed or name in update_files:
            files[name] = data
    if stable(files["BUILD.txt"]) and not set(update_files).issubset(files):
        raise ValueError("Missing Core update service in stable archive")
    return files


def command(*args, required=True):
    try:
        result = subprocess.run(args, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL,
                                stdin=subprocess.DEVNULL, timeout=600 if args[0] == "apt-get" else 45,
                                env={"PATH": "/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL": "C",
                                     "DEBIAN_FRONTEND": "noninteractive"})
        if result.returncode == 0:
            return result.stdout.decode(errors="replace")
    except (OSError, subprocess.TimeoutExpired):
        pass
    if required:
        raise RuntimeError("Command failed: " + " ".join(args))
    return None


def write_once(path, data, mode=0o644):
    if path.is_symlink():
        raise ValueError("Unexpected symlink at " + str(path))
    if path.exists():
        if not path.is_file() or path.read_bytes() != data or path.stat().st_mode & 0o022:
            raise ValueError("Preserving existing file " + str(path))
        return False
    path.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.NamedTemporaryFile(dir=path.parent) as temp:
        temp.write(data)
        temp.flush()
        os.fchmod(temp.fileno(), mode)
        os.link(temp.name, path)
    return True


def ssh_ports(config):
    ports = [row.split()[1] for row in config.splitlines()
             if row.startswith("port ") and len(row.split()) == 2]
    if not ports or any(not re.fullmatch(r"[0-9]{1,5}", p) or not 1 <= int(p) <= 65535 for p in ports):
        raise ValueError("Cannot confirm SSH ports")
    return ",".join(dict.fromkeys(ports))


def profile(template, ports):
    data = template.decode().split("[sshd]\n", 1)[1]
    if "port = ssh\n" not in data:
        raise ValueError("Missing SSH port in the profile")
    return ("# Managed by AxottleV2\n[" + JAIL + "]\nfilter = sshd\n" +
            data.replace("port = ssh\n", "port = " + ports + "\n")).encode()


class Setup:
    def __init__(self, files, root=Path("/"), run=command):
        self.files, self.root, self.run = files, root, run

    def path(self, name):
        return self.root / name.lstrip("/")

    def install_guard(self):
        run = self.run
        marker, jail = self.path(MANAGED), self.path(PROFILE)
        if marker.is_symlink() or (marker.exists() and marker.read_bytes() != b"axottlev2-sshd\n"):
            raise RuntimeError("Unknown Fail2Ban ownership marker")
        # A server administrator may already operate a distribution jail.
        # Never idle, edit or remove that jail from the panel.
        if not marker.exists() and run(CLIENT, "status", "sshd", required=False) is not None:
            return "external"
        config = run("/usr/sbin/sshd", "-T")
        ports = ssh_ports(config)
        if not self.path(CLIENT).is_file():
            if self.path("/etc/fail2ban").exists() or not self.path("/usr/bin/apt-get").is_file():
                raise RuntimeError("Install Fail2Ban with systemd support on this host")
            run("apt-get", "install", "-y", "--no-install-recommends", "fail2ban", "python3-systemd")
        if not marker.exists() and run(CLIENT, "status", "sshd", required=False) is not None:
            return "external"
        if not marker.exists() and (jail.exists() or run(CLIENT, "status", JAIL, required=False) is not None):
            raise RuntimeError("An unmanaged jail uses the AxottleV2 name")
        data = profile(self.files[SECURITY + "/axottle-sshd.local"], ports)
        created = write_once(jail, data)
        loaded = False
        try:
            run(CLIENT, "-t")
            run("systemctl", "enable", "--now", "fail2ban.service")
            if run(CLIENT, "status", JAIL, required=False) is None:
                run(CLIENT, "reload", JAIL)
            run(CLIENT, "status", JAIL)
            loaded = True
            write_once(marker, b"axottlev2-sshd\n", 0o600)
        except (OSError, RuntimeError, ValueError):
            if created:
                jail.unlink()
                if loaded:
                    run(CLIENT, "stop", JAIL, required=False)
            raise
        return "managed"

    def install(self):
        run = self.run
        if run("getent", "group", "axottle-monitor", required=False) is None:
            run("groupadd", "--system", "axottle-monitor")
        metrics = run("getent", "passwd", "axottlev2-metrics", required=False)
        if metrics is None:
            run("useradd", "--system", "--gid", "axottle-monitor", "--no-create-home",
                "--home-dir", "/nonexistent", "--shell", "/usr/sbin/nologin", "axottlev2-metrics")
        else:
            fields = metrics.strip().split(":")
            group = run("getent", "group", "axottle-monitor").strip().split(":")
            if (len(fields) != 7 or fields[2] == "0" or len(group) != 4 or fields[3] != group[2]
                    or fields[5:] != ["/nonexistent", "/usr/sbin/nologin"]):
                raise RuntimeError("Unrelated account named axottlev2-metrics")
        user = run("getent", "passwd", "axottlev2", required=False)
        if user is None:
            run("useradd", "--system", "--user-group", "--no-create-home",
                "--home-dir", "/var/lib/axottlev2-core", "--shell", "/usr/sbin/nologin", "axottlev2")
        else:
            fields = user.strip().split(":")
            if len(fields) != 7 or fields[2] == "0" or fields[5:] != ["/var/lib/axottlev2-core", "/usr/sbin/nologin"]:
                raise RuntimeError("Unrelated account named axottlev2")
        write_once(self.path(BINARY), self.files["axottle"], 0o755)
        updates = stable(self.files["BUILD.txt"])
        for unit in UNITS + (UPDATE_UNITS if updates else ()):
            data = self.files[SECURITY + "/" + unit].replace(b"/usr/local/bin/axottle ", BINARY.encode() + b" ")
            write_once(self.path("/etc/systemd/system/" + unit), data)
        run("systemctl", "daemon-reload")
        run("systemctl", "enable", "--now", "axottlev2.service", "axottle-ssh.timer", "axottlev2-guard.timer")
        if updates:
            run("systemctl", "enable", "--now", "axottlev2-update.socket")
            run("systemctl", "is-active", "--quiet", "axottlev2-update.socket")
        status = "unavailable"
        try:
            status = self.install_guard()
        except (RuntimeError, ValueError, OSError) as exc:
            print("SSH protection incomplete:", exc, file=sys.stderr)
        run("systemctl", "start", "axottle-ssh.service")
        run("systemctl", "start", "axottlev2-guard.service")
        for unit in ("axottlev2.service", "axottle-ssh.timer", "axottlev2-guard.timer"):
            run("systemctl", "is-active", "--quiet", unit)
        return status


def validate_host():
    for path in (Path(BINARY), Path(MANAGED), Path(PROFILE), Path("/etc/systemd/system/axottlev2.service")):
        for parent in path.parents:
            if parent.is_symlink():
                raise RuntimeError("Unexpected installation symlink at " + str(parent))
            if parent.exists():
                info = parent.stat()
                if not stat.S_ISDIR(info.st_mode) or info.st_uid != 0 or info.st_mode & 0o022:
                    raise RuntimeError("Insecure installation directory " + str(parent))
        if path.exists() and path.lstat().st_uid != 0:
            raise RuntimeError("Unexpected file owner at " + str(path))
    env = Path(ENV_FILE)
    info = env.lstat()
    if not stat.S_ISREG(info.st_mode) or info.st_uid != 0 or info.st_mode & 0o077:
        raise RuntimeError("Use a private root-owned regular file at " + ENV_FILE)
    config = env.read_text()
    if not re.search(r"^AXOTTLE_DB_URL=.+$", config, re.M):
        raise RuntimeError("Set AXOTTLE_DB_URL in " + ENV_FILE)
    if re.search(r"^\s*AXOTTLE_DATA_DIR\s*=", config, re.M):
        raise RuntimeError("The managed installation uses /var/lib/axottlev2-core as its working directory")


def main():
    if sys.argv[1:] not in (["--check"], ["--local"]):
        raise ValueError("Expected --check or --local")
    files = verified(BUNDLE)
    if sys.argv[1] == "--check":
        kind = "dev " if files["BUILD.txt"].startswith(b"AxottleV2-dev-") else ""
        print(f"AxottleV2 {kind}archive checksums OK")
        return 0
    if os.geteuid() != 0 or sys.platform != "linux" or not Path("/run/systemd/system").is_dir():
        raise RuntimeError("A Linux systemd test host and root access are required")
    machine = {"x86_64": 62, "aarch64": 183}.get(platform.machine())
    if not machine or int.from_bytes(files["axottle"][18:20], "little") != machine:
        raise RuntimeError("Incorrect CPU architecture")
    validate_host()
    status = Setup(files).install()
    print("AxottleV2 service and security timers enabled. SSH protection:", status)
    return 2 if status == "unavailable" else 0


if __name__ == "__main__":
    try:
        sys.exit(main())
    except (OSError, ValueError, RuntimeError) as error:
        print("Installation incomplete:", error, file=sys.stderr)
        sys.exit(1)
