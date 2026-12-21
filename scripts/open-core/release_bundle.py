"""Sign or verify an offline package_dev.py archive. Never run its contents.

Use a trusted local parent for the new output directory, and a public key
obtained independently of the archive. This is separate from auto-updates.
"""
import argparse
import ctypes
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


def dgst(data, key, signature=None):
    # OpenSSL owns all access to the private key. The detached signature is
    # directly compatible with openssl dgst -sha256 -verify PUBLIC -signature SIG FILE.
    args = ["openssl", "dgst", "-sha256"]
    if signature is None:
        args.extend(["-sign", str(key.absolute())])
    else:
        # Some OpenSSL versions read only one RSA signature's worth of bytes
        # and silently ignore a suffix. Check the exact encoded size first.
        info = subprocess.run(["openssl", "rsa", "-pubin", "-in", str(key.absolute()),
                               "-noout", "-modulus"], capture_output=True, timeout=15)
        modulus = re.fullmatch(rb"Modulus=([0-9A-Fa-f]+)", info.stdout.strip())
        if info.returncode or not modulus:
            raise ValueError("invalid RSA public key")
        if signature.stat().st_size != (len(modulus[1]) + 1) // 2:
            raise ValueError("invalid RSA signature size")
        args.extend(["-verify", str(key.absolute()), "-signature", str(signature)])
    args.extend(["-sigopt", "rsa_padding_mode:pkcs1"])
    result = subprocess.run(args, input=data, capture_output=True, timeout=60)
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
    with tempfile.TemporaryFile() as stream:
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


def verify_index(args, data, tmp):
    raw = snapshot(args.index / "index.json", 4096)
    signature = tmp / "index.sig"
    signature.write_bytes(snapshot(args.index / "index.sig", 2048))
    dgst(raw, args.key, signature)
    doc = json.loads(raw.decode("ascii"))
    if type(doc) is not dict:
        raise ValueError("invalid release index")
    number, issued, packages = (doc.get(field) for field in ("sequence", "issued", "linux"))
    if type(number) is not int or not 0 <= args.installed_sequence < number <= 999999:
        raise ValueError("expected a newer release sequence")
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


def run(args):
    if args.command == "prepare":
        prepare_index(args)
        print(f"prepared sequence={args.sequence} commit={args.commit}")
        return
    signing = args.command == "sign"
    indexed = args.command == "verify-set"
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
            signature = Path(tmp) / "signature"
            if indexed:
                sequence = verify_index(args, data, Path(tmp))
                source = args.index / f"AxottleV2-dev-linux-{args.arch}.tar.gz.sig"
            else:
                source = args.signature
            signature.write_bytes(snapshot(source, 2048))
            dgst(data, args.key, signature)
            stage.mkdir(mode=0o700)
            arch, commit = inspect(data, stage, (args.arch, args.commit.lower()))
        publish(stage, destination)
    extra = f" sequence={sequence}" if indexed else ""
    print(f"{args.command} arch={arch} commit={commit} sha256={hashlib.sha256(data).hexdigest()}{extra}")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="command", required=True)
    for action in ("sign", "verify", "prepare", "verify-set"):
        command = commands.add_parser(action)
        command.add_argument("--archives" if action == "prepare" else "--archive", required=True, type=Path)
        command.add_argument("--key", required=True, type=Path,
                             help="external RSA private key" if action in ("sign", "prepare") else "trusted RSA public key")
        if action in ("sign", "verify"):
            command.add_argument("--signature", required=True, type=Path)
        if action == "prepare":
            command.add_argument("--sequence", required=True, type=int)
        if action == "verify-set":
            command.add_argument("--index", required=True, type=Path)
            command.add_argument("--installed-sequence", required=True, type=int)
        if action in ("verify", "verify-set"):
            command.add_argument("--arch", required=True, choices=MACHINES)
        if action != "sign":
            command.add_argument("--commit", required=True, type=str.lower)
            command.add_argument("--output", required=True, type=Path)
    args = parser.parse_args()
    if args.command != "sign" and not re.fullmatch(r"[a-f0-9]{40}", args.commit):
        parser.error("--commit requires the full 40-digit hexadecimal source commit")
    try:
        run(args)
    except (OSError, ValueError, RecursionError, tarfile.TarError, zlib.error, subprocess.SubprocessError) as error:
        parser.exit(1, f"release_bundle: {error}\n")


if __name__ == "__main__":
    main()
