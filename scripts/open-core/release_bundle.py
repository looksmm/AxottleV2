"""Sign or verify an offline package_dev.py archive. Never run its contents.

Use a trusted local parent for the new output directory, and a public key
obtained independently of the archive. This is separate from auto-updates.
"""
import argparse
import ctypes
import hashlib
import os
from pathlib import Path
import re
import stat
import subprocess
import sys
import tarfile
import tempfile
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


def run(args):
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
            signature = Path(tmp) / "signature"
            signature.write_bytes(snapshot(args.signature, 2048))
            dgst(data, args.key, signature)
            stage.mkdir(mode=0o700)
            arch, commit = inspect(data, stage, (args.arch, args.commit.lower()))
        publish(stage, destination)
    print(f"{args.command} arch={arch} commit={commit} sha256={hashlib.sha256(data).hexdigest()}")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="command", required=True)
    for action in ("sign", "verify"):
        command = commands.add_parser(action)
        command.add_argument("--archive", required=True, type=Path)
        command.add_argument("--key", required=True, type=Path,
                             help="external RSA private key" if action == "sign" else "trusted RSA public key")
        command.add_argument("--signature", required=True, type=Path)
        if action == "verify":
            command.add_argument("--arch", required=True, choices=MACHINES)
            command.add_argument("--commit", required=True)
            command.add_argument("--output", required=True, type=Path)
    args = parser.parse_args()
    if args.command == "verify" and not re.fullmatch(r"[a-fA-F0-9]{40}", args.commit):
        parser.error("--commit requires the full 40-digit hexadecimal source commit")
    try:
        run(args)
    except (OSError, ValueError, tarfile.TarError, zlib.error, subprocess.SubprocessError) as error:
        parser.exit(1, f"release_bundle: {error}\n")


if __name__ == "__main__":
    main()
