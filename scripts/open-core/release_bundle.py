"""Sign or verify an offline package_dev.py archive.

Use a trusted local parent for the new output directory, and a public key
obtained independently of the archive. This is separate from auto-updates.
Host changes require explicit --apply on the Linux systemd test host.
"""
import argparse
import ctypes
import importlib.util
import hashlib
import json
import os
from pathlib import Path
import re
import stat
import subprocess
import sys
import tarfile
import tempfile
import time
from urllib.parse import parse_qsl, unquote, urlsplit
import zlib

MACHINES = {"amd64": 62, "arm64": 183}
PROGRAMS = ("axottle", "axottle-agent", "axottle-engine")
# Mirror package_dev.py's fixed layout. Names from the archive never become paths.
FILES = (
    "BUILD.txt", "LICENSE", "go.mod", "go.sum", "docs/components.ru.md",
    "install.sh", "docs/security.ru.md", "docs/server-security.ru.md",
    "packaging/security/install_local.py", "packaging/security/axottlev2.service",
    "packaging/security/axottlev2-guard.service", "packaging/security/axottlev2-guard.timer",
    "packaging/security/axottle-ssh.service", "packaging/security/axottle-ssh.timer",
    "packaging/security/axottle-sshd.local", *PROGRAMS, "SHA256SUMS",
)
MIB = 1024 * 1024
MAX_ARCHIVE = 96 * MIB
MAX_TAR = 192 * MIB
BUILD = re.compile(
    rb"AxottleV2-dev-linux-(amd64|arm64)\nhttps://github\.com/looksmm/AxottleV2\n"
    rb"Source commit ([0-9a-f]{40})\n\n"
)


def snapshot(path, limit):
    """Bound the read and pin the bytes used by both OpenSSL and the parser."""
    fd = os.open(path, os.O_RDONLY | os.O_NONBLOCK | os.O_NOFOLLOW)
    with os.fdopen(fd, "rb") as stream:
        info = os.fstat(fd)
        if not stat.S_ISREG(info.st_mode) or not 0 < info.st_size <= limit:
            raise ValueError(f"invalid input type or size: {path}")
        data = stream.read(info.st_size + 1)
        if len(data) != info.st_size:
            raise ValueError(f"input size changed: {path}")
        return data


def dgst(data, key, signature=None, env=None):
    # OpenSSL owns all access to the private key. The detached signature is
    # directly compatible with openssl dgst -sha256 -verify PUBLIC -signature SIG FILE.
    args = ["openssl", "dgst", "-sha256"]
    if signature is None:
        args.extend(["-sign", str(key.absolute())])
    else:
        # Some OpenSSL versions read only one RSA signature's worth of bytes
        # and silently ignore a suffix. Check the exact encoded size first.
        info = subprocess.run(["openssl", "rsa", "-pubin", "-in", str(key.absolute()),
                               "-noout", "-modulus"], capture_output=True, timeout=15, env=env)
        modulus = re.fullmatch(rb"Modulus=([0-9A-Fa-f]+)", info.stdout.strip())
        if info.returncode or not modulus:
            raise ValueError("invalid RSA public key")
        if signature.stat().st_size != (len(modulus[1]) + 1) // 2:
            raise ValueError("invalid RSA signature size")
        args.extend(["-verify", str(key.absolute()), "-signature", str(signature)])
    args.extend(["-sigopt", "rsa_padding_mode:pkcs1"])
    result = subprocess.run(args, input=data, capture_output=True, timeout=60, env=env)
    if result.returncode:
        raise ValueError("RSA signing failed" if signature is None else "RSA signature verification failed")
    return result.stdout


def inflate(data, stream):
    """One gzip member, including its CRC and trailer. Bound disk and memory."""
    decoder = zlib.decompressobj(16 + zlib.MAX_WBITS)
    for offset in range(0, len(data), 65536):
        chunk = data[offset:offset + 65536]
        while chunk:
            block = decoder.decompress(chunk, MIB)
            if stream.tell() + len(block) > MAX_TAR:
                raise ValueError("uncompressed archive too large")
            stream.write(block)
            if decoder.unused_data:
                raise ValueError("trailing data after gzip member")
            chunk = decoder.unconsumed_tail
    if not decoder.eof:
        raise ValueError("truncated gzip archive")
    stream.seek(0)


def build_info(payload):
    match = BUILD.match(payload)
    if not match or payload.count(b"Source commit") != 1 or b"(modified)" in payload:
        raise ValueError("expected an unmodified AxottleV2 dev build with a source commit")
    return tuple(value.decode("ascii") for value in match.groups())


def inspect(data, output=None, expected=None):
    """Parse only the canonical regular-file USTAR records made by package_dev."""
    checksums = bytearray()
    with tempfile.TemporaryFile(dir=output.parent if output else None) as stream:
        inflate(data, stream)
        for name in FILES:
            header = stream.read(tarfile.BLOCKSIZE)
            info = tarfile.TarInfo.frombuf(header, "utf-8", "strict")
            limit = 96 * MIB if name in PROGRAMS else 4 * MIB
            if name in ("BUILD.txt", "SHA256SUMS"):
                limit = 4096
            if not 0 < info.size <= limit:
                raise ValueError(f"invalid size for {name}")
            # Comparing the whole record also rejects aliases, links, sparse
            # entries, extended headers, special bits and noncanonical padding.
            wanted = tarfile.TarInfo(name)
            wanted.size = info.size
            wanted.mode = 0o755 if name in PROGRAMS or name == "install.sh" else 0o644
            if header != wanted.tobuf(format=tarfile.USTAR_FORMAT):
                raise ValueError(f"unexpected archive entry, expected {name}")
            payload = stream.read(info.size)
            pad = -info.size % tarfile.BLOCKSIZE
            if len(payload) != info.size or stream.read(pad) != bytes(pad):
                raise ValueError(f"invalid data or padding for {name}")
            if name == "BUILD.txt":
                identity = build_info(payload)
                if expected is not None and identity != expected:
                    raise ValueError("build architecture or commit mismatch")
            if name in PROGRAMS:
                if (len(payload) < 64 or payload[:7] != b"\x7fELF\x02\x01\x01"
                        or int.from_bytes(payload[18:20], "little") != MACHINES[identity[0]]):
                    raise ValueError(f"incorrect ELF architecture for {name}")
            if name == "SHA256SUMS":
                if payload != checksums:
                    raise ValueError("SHA256SUMS mismatch")
            else:
                checksums.extend(f"{hashlib.sha256(payload).hexdigest()}  {name}\n".encode("ascii"))
            if output is not None:
                target = output / name
                target.parent.mkdir(parents=True, exist_ok=True)
                with target.open("xb") as file:
                    file.write(payload)
                    os.fchmod(file.fileno(), wanted.mode)
            del payload
        # The writer emits two zero blocks and pads to a full tar record.
        end = 2 * tarfile.BLOCKSIZE
        end += -(stream.tell() + end) % tarfile.RECORDSIZE
        if stream.read(end + 1) != bytes(end):
            raise ValueError("missing tar terminator or unexpected extra files")
    return identity


def publish(source, destination):
    """Atomic rename that cannot replace even a concurrently created empty directory."""
    libc = ctypes.CDLL(None, use_errno=True)
    src, dst = os.fsencode(source), os.fsencode(destination)
    if sys.platform.startswith("linux") and hasattr(libc, "renameat2"):
        # AT_FDCWD, RENAME_NOREPLACE
        rc = libc.renameat2(-100, src, -100, dst, 1)
    elif sys.platform == "darwin" and hasattr(libc, "renamex_np"):
        rc = libc.renamex_np(src, dst, 4)  # RENAME_EXCL
    else:
        raise OSError("atomic non-replacing rename is unavailable")
    if rc:
        code = ctypes.get_errno()
        raise OSError(code, os.strerror(code), destination)


INDEX_LIFETIME = 7 * 24 * 3600


def describe(data):
    return {"size": len(data), "sha256": hashlib.sha256(data).hexdigest()}


def index_bytes(commit, sequence, issued, packages):
    # Separate from fork-manifest.json. This format cannot authorize a live update.
    doc = {"purpose": "AxottleV2-dev-rehearsal-v1", "repository": "looksmm/AxottleV2",
           "commit": commit, "sequence": sequence, "issued": issued,
           "expires": issued + INDEX_LIFETIME, "linux": packages}
    return (json.dumps(doc, sort_keys=True, separators=(",", ":")) + "\n").encode("ascii")


def prepare_index(args):
    if not 1 <= args.sequence <= 999999:
        raise ValueError("invalid release sequence")
    if os.path.lexists(args.output):
        raise FileExistsError("index destination exists")
    with tempfile.TemporaryDirectory(prefix=".index-", dir=args.output.parent) as tmp:
        stage = Path(tmp) / "index"
        stage.mkdir(mode=0o700)
        packages = {}
        for arch in MACHINES:
            path = args.archives / f"AxottleV2-dev-linux-{arch}.tar.gz"
            data = snapshot(path, MAX_ARCHIVE)
            inspect(data, expected=(arch, args.commit))
            packages[arch] = describe(data)
            (stage / (path.name + ".sig")).write_bytes(dgst(data, args.key))
        raw = index_bytes(args.commit, args.sequence, int(time.time()), packages)
        (stage / "index.json").write_bytes(raw)
        (stage / "index.sig").write_bytes(dgst(raw, args.key))
        publish(stage, args.output)


def verify_index(args, data, tmp, key, env):
    raw = snapshot(args.index / "index.json", 4096)
    signature = tmp / "index.sig"
    signature.write_bytes(snapshot(args.index / "index.sig", 2048))
    dgst(raw, key, signature, env)
    doc = json.loads(raw.decode("ascii"))
    if type(doc) is not dict:
        raise ValueError("invalid release index")
    number, issued, packages = (doc.get(field) for field in ("sequence", "issued", "linux"))
    if type(number) is not int or not 0 <= args.installed_sequence < number <= 999999:
        raise ValueError("expected a newer release sequence")
    if args.command in ("install-set", "update-set") and number != args.sequence:
        raise ValueError("unexpected release sequence")
    if type(issued) is not int or not issued <= int(time.time()) < issued + INDEX_LIFETIME:
        raise ValueError("release index outside its validity period")
    if type(packages) is not dict or packages.keys() != MACHINES.keys():
        raise ValueError("missing release architecture")
    for package in packages.values():
        if (type(package) is not dict or package.keys() != {"size", "sha256"}
                or type(package["size"]) is not int or not 0 < package["size"] <= MAX_ARCHIVE
                or type(package["sha256"]) is not str or not re.fullmatch("[0-9a-f]{64}", package["sha256"])):
            raise ValueError("invalid archive description")
    if (raw != index_bytes(args.commit, number, issued, packages)
            or packages[args.arch] != describe(data)):
        raise ValueError("release index mismatch")
    return number


HOST_ENV = {"PATH": "/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL": "C"}


def verify_archive(args, data, tmp, output):
    install = args.command in ("install-set", "update-set")
    env = HOST_ENV if install and args.apply else None
    key = args.key
    if install:
        # Both signatures must be checked with the very same trusted key.
        key = tmp / "trusted.pem"
        key.write_bytes(snapshot(args.key, 16384))
    if args.command in ("verify-set", "install-set", "update-set"):
        sequence = verify_index(args, data, tmp, key, env)
        source = args.index / f"AxottleV2-dev-linux-{args.arch}.tar.gz.sig"
    else:
        sequence = None
        source = args.signature
    signature = tmp / "signature"
    signature.write_bytes(snapshot(source, 2048))
    dgst(data, key, signature, env)
    if output is not None:
        output.mkdir(mode=0o700)
    inspect(data, output, (args.arch, args.commit))
    return sequence


def database_check(config):
    """Read only the unambiguous local URI forms supported by this first install."""
    settings = {}
    for line in config.splitlines():
        if not line.strip() or line.lstrip().startswith(("#", ";")):
            continue
        name, sep, value = line.partition("=")
        if (not sep or not re.fullmatch("[A-Z_][A-Z_0-9]*", name) or name in settings
                or name in ("AXOTTLE_LOCAL_DB_ENDPOINT", "AXOTTLE_DATA_DIR") or name.startswith("PG")
                or any(c in value for c in ("\\", "'", '"', "\0"))):
            raise ValueError("use simple, unique KEY=value settings in core.env")
        settings[name] = value
    try:
        raw = settings.get("AXOTTLE_DB_URL", "")
        url = urlsplit(raw)
        pairs = parse_qsl(url.query, strict_parsing=True, keep_blank_values=True)
        params = dict(pairs)
        if (url.scheme not in ("postgres", "postgresql") or not raw.isascii() or re.search(r"[\x00-\x20#]", raw)
                or not re.fullmatch(r"/[A-Za-z0-9_-]+", url.path) or len(params) != len(pairs)
                or params.keys() - {"host", "sslmode"} or "host" in params and url.hostname
                or not re.fullmatch(r"[A-Za-z0-9_-]+", url.username or "")
                or url.port == 0):
            raise ValueError()
        host = url.hostname or params.get("host", "")
        port = str(url.port or 5432)
        mode = params.get("sslmode", "prefer")
        if mode not in ("require", "disable", "prefer"):
            raise ValueError()
        env = dict(HOST_ENV, PGOPTIONS="-c default_transaction_read_only=on -c search_path=pg_catalog",
                   PGCONNECT_TIMEOUT="5", PGSSLMODE=mode)
        # The service account does not exist until install_local creates it.
        if re.fullmatch(r"/(?:var/)?run(?:/[A-Za-z0-9_-]+)+", host):
            prefix = ["/usr/sbin/runuser", "-u", "postgres", "--"]
            user = "postgres"
        elif host in ("127.0.0.1", "::1"):
            prefix = []
            user = url.username
            if url.password is not None:
                env["PGPASSWORD"] = unquote(url.password, errors="strict")
        else:
            raise ValueError()
    except ValueError:
        raise ValueError("expected a local PostgreSQL URI for a dedicated empty database") from None
    query = ("SELECT NOT EXISTS (SELECT FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace "
             "WHERE n.nspname !~ '^pg_' AND n.nspname <> 'information_schema') "
             "AND NOT EXISTS (SELECT FROM pg_largeobject_metadata)")
    cmd = prefix + ["/usr/bin/psql", "-XwqAt", "-h", host, "-p", port, "-U", user,
                    "-d", url.path[1:], "-c", query]
    return cmd, env


def check_host(root):
    units = [Path(name).name for name in FILES if name.endswith((".service", ".timer"))]
    units.append("axottle.service")
    conflicts = ["var/lib/axottlev2-core", "usr/local/lib/axottlev2", "etc/axottlev2/managed-ssh",
                 "etc/fail2ban/jail.d/axottlev2-sshd.local", "etc/axottle", "var/lib/axottle",
                 "var/lib/axottle-fork", "usr/local/bin/axottle"]
    for prefix in ("etc", "usr/lib", "lib", "usr/local/lib", "run"):
        folder = root / prefix / "systemd/system"
        conflicts.extend(folder / unit for unit in units)
        for unit in units:
            overrides = folder / (unit + ".d")
            if not os.path.lexists(overrides):
                continue
            # The disposable runner isolates the panel before installation.
            # No override may substitute another command, database or data dir.
            if (unit != "axottlev2.service" or overrides.is_symlink() or
                    list(overrides.iterdir()) != [overrides / "test.conf"] or
                    snapshot(overrides / "test.conf", 1024) != b"[Service]\nPrivateNetwork=yes\n"):
                raise ValueError(f"existing service override: {overrides}")
    for path in conflicts:
        if os.path.lexists(root / path):
            raise ValueError(f"existing installation or service: {path}")
    if not (root / "usr/bin/fail2ban-client").is_file():
        raise ValueError("preinstall Fail2Ban before offline setup")
    active = subprocess.run(["/usr/bin/systemctl", "list-units", "--no-legend", "--plain", "--no-pager",
                             "--state=active,activating,reloading,deactivating", *units],
                            cwd="/", env=HOST_ENV, capture_output=True, timeout=15)
    if active.returncode or active.stdout.strip():
        raise ValueError("cannot confirm absence of running Axottle services")
    settings = root / "etc/axottlev2/core.env"
    info = settings.lstat()
    if not stat.S_ISREG(info.st_mode) or info.st_uid != os.geteuid() or info.st_mode & 0o077:
        raise ValueError("expected a private, root-owned core.env")
    cmd, env = database_check(snapshot(settings, 65536).decode())
    check = subprocess.run(cmd, cwd="/", env=env, capture_output=True, timeout=15)
    if check.returncode or check.stdout.strip() != b"t":
        raise ValueError("cannot confirm an empty PostgreSQL database")


def host_module():
    # -I deliberately excludes the working directory. Load the companion
    # only from the same trusted tools directory, never from the archive.
    path = Path(__file__).resolve().with_name("release_host.py")
    spec = importlib.util.spec_from_file_location("release_host", path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def first_install(stage, release, root=Path("/")):
    return host_module().Host(root).first_install(stage, release, check_host)


def require_host():
    if (sys.platform != "linux" or not sys.flags.isolated or os.geteuid() != 0
            or not Path("/run/systemd/system").is_dir()):
        raise ValueError("use sudo /usr/bin/python3 -I on a Linux systemd test host")


def install_set(args):
    if args.apply:
        require_host()
        if {"x86_64": "amd64", "aarch64": "arm64"}.get(os.uname().machine) != args.arch:
            raise ValueError("host architecture mismatch")
        if args.command == "update-set":
            host = host_module().Host()
            with host.locked():
                installed, pending = host.read()
                if pending:
                    raise ValueError("unfinished operation, use recover-set")
                args.installed_sequence = installed["sequence"]
    data = snapshot(args.archive, MAX_ARCHIVE)
    with tempfile.TemporaryDirectory(prefix=".release-", dir="/var/tmp" if args.apply else None) as tmp:
        stage = Path(tmp) / "bundle" if args.apply else None
        sequence = verify_archive(args, data, Path(tmp), stage)
        print(f"verified arch={args.arch} commit={args.commit} sequence={sequence} "
              f"sha256={hashlib.sha256(data).hexdigest()}", flush=True)
        if args.apply:
            release = host_module().release_info(args, stage, (Path(tmp) / "trusted.pem").read_bytes(), data)
            if args.command == "update-set":
                return host.update(stage, release)
            return first_install(stage, release)
        print("Check only. No installation performed.")
        return 0


def run(args):
    if args.command == "recover-set":
        require_host()
        return host_module().Host().recover()
    if args.command in ("install-set", "update-set"):
        return install_set(args)
    if args.command == "prepare":
        prepare_index(args)
        print(f"prepared sequence={args.sequence} commit={args.commit}")
        return
    signing = args.command == "sign"
    destination = args.signature if signing else args.output
    if os.path.lexists(destination):
        raise FileExistsError(f"destination exists: {destination}")
    if signing and args.archive.samefile(args.key):
        raise ValueError("archive and signing key must be separate files")
    data = snapshot(args.archive, MAX_ARCHIVE)
    with tempfile.TemporaryDirectory(prefix=".release-", dir=destination.parent) as tmp:
        stage = Path(tmp) / "bundle"
        if signing:
            arch, commit = inspect(data)
            stage.write_bytes(dgst(data, args.key))
        else:
            sequence = verify_archive(args, data, Path(tmp), stage)
            arch, commit = args.arch, args.commit
        publish(stage, destination)
    extra = f" sequence={sequence}" if args.command == "verify-set" else ""
    print(f"{args.command} arch={arch} commit={commit} sha256={hashlib.sha256(data).hexdigest()}{extra}")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="command", required=True)
    recovery = commands.add_parser("recover-set", allow_abbrev=False)
    recovery.add_argument("--apply", action="store_true", required=True,
                          help="restore the previous release after an interrupted offline update")
    for action in ("sign", "verify", "prepare", "verify-set", "install-set", "update-set"):
        command = commands.add_parser(action, allow_abbrev=False)
        command.add_argument("--archives" if action == "prepare" else "--archive", required=True, type=Path)
        command.add_argument("--key", required=True, type=Path,
                             help="external RSA private key" if action in ("sign", "prepare") else "trusted RSA public key")
        if action in ("sign", "verify"):
            command.add_argument("--signature", required=True, type=Path)
        if action in ("prepare", "install-set", "update-set"):
            command.add_argument("--sequence", required=True, type=int)
        if action in ("verify-set", "install-set", "update-set"):
            command.add_argument("--index", required=True, type=Path)
        if action == "verify-set":
            command.add_argument("--installed-sequence", required=True, type=int)
        if action in ("install-set", "update-set"):
            command.set_defaults(installed_sequence=0)
            command.add_argument("--apply", action="store_true",
                                 help="apply to an isolated Linux systemd test host (default: package verification only)")
        if action in ("verify", "verify-set", "install-set", "update-set"):
            command.add_argument("--arch", required=True, choices=MACHINES)
        if action != "sign":
            command.add_argument("--commit", required=True, type=str.lower)
        if action in ("prepare", "verify", "verify-set"):
            command.add_argument("--output", required=True, type=Path)
    args = parser.parse_args()
    if args.command not in ("sign", "recover-set") and not re.fullmatch(r"[a-f0-9]{40}", args.commit):
        parser.error("--commit requires the full 40-digit hexadecimal source commit")
    try:
        sys.exit(run(args))
    except (OSError, ValueError, RecursionError, tarfile.TarError, zlib.error, subprocess.SubprocessError) as error:
        parser.exit(1, f"release_bundle: {error}\n")


if __name__ == "__main__":
    main()
