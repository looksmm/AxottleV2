#!/usr/bin/env python3
"""Verify an offline Xray matrix against synthetic loopback traffic.

The manifest is a trusted input. Use one reviewed SHA-256 per uncompressed
executable for the local architecture. No automatic download or PATH fallback.
"""
import argparse
from concurrent.futures import ThreadPoolExecutor
import hashlib
import json
import os
from pathlib import Path
import platform
import re
import shutil
import subprocess
import tempfile


ROOT = Path(__file__).resolve().parents[2]
BASELINE = {"26.3.27", "26.7.28", "26.11.9", "26.12.22", "26.12.31"}
CASES = {
    "TestXrayInjected", "TestXrayIssuedFlowTemplate", "TestXrayTransitAndProxyOutbounds", "TestManagedEntryScope",
    "TestManagedRealityTransports", "TestManagedTLSTransports", "TestHysteriaHealth",
    "TestDirectXHTTPTLSProbe", "TestWebSocketManagedProbe", "TestYandexRoute",
    "TestXrayTransferAndRecovery", "TestXrayOriginIsolation", "TestXrayUDP443",
}
REQUIRED_SUBTESTS = {
    "TestXrayIssuedFlowTemplate/parser", "TestXrayIssuedFlowTemplate/converted", "TestXrayTransitAndProxyOutbounds/parser",
    "TestXrayOriginIsolation/raw", "TestXrayOriginIsolation/xhttp",
    "TestXrayUDP443/flow=", "TestXrayUDP443/flow=xtls-rprx-vision",
} | {"TestXrayTransferAndRecovery/" + name for name in (
    "raw-reality", "raw-tls", "grpc-reality", "grpc-tls", "ws-tls", "xhttp-reality-auto",
    "xhttp-tls-auto", "xhttp-tls-stream-up", "xhttp-reality-packet-up", "xhttp-tls-stream-one",
)}


def local_checksums():
    system, arch = platform.system().lower(), platform.machine().lower()
    arch = {"aarch64": "arm64", "x86_64": "amd64"}.get(arch, arch)
    return Path(__file__).parent / "xray-lab" / f"{system}-{arch}.sha256"


def manifest(text):
    sums = {}
    for line in text.splitlines():
        match = re.fullmatch(r"([a-f0-9]{64})  xray-(\d+\.\d+\.\d+)", line)
        if not match or match[2] in sums:
            raise ValueError("invalid or duplicate Xray checksum entry")
        sums[match[2]] = match[1]
    if not BASELINE.issubset(sums):
        raise ValueError("incomplete Xray version matrix")
    return sums


def stage(source, work, sums):
    # Never run anything from the input directory. The private copy also
    # prevents files next to the executable from supplying missing geo data.
    bins = {}
    for version, want in sums.items():
        path = source / ("xray-" + version)
        if not path.is_file() or path.is_symlink() or path.stat().st_size > 160 << 20:
            raise ValueError(f"{path}: expected a local Xray executable")
        target = work / path.name
        shutil.copyfile(path, target)
        with target.open("rb") as f:
            if hashlib.file_digest(f, "sha256").hexdigest() != want:
                raise ValueError(f"{path}: SHA-256 mismatch")
        target.chmod(0o500)
        bins[version] = target
    for version, path in bins.items():
        output = subprocess.check_output([path, "version"], env={"GOMAXPROCS": "2"},
                                         cwd=work, timeout=10, text=True)
        if output.split()[:2] != ["Xray", version]:
            raise ValueError(f"{path.name}: wrong Xray version")
    return bins


def verify_events(events, cases):
    passed = set()
    for event in events:
        name, action = event.get("Test"), event["Action"]
        if not name:
            continue
        if action in ("skip", "fail"):
            raise ValueError(f"{name}: {action}")
        if action == "pass":
            passed.add(name)
    if missing := (cases | REQUIRED_SUBTESTS) - passed:
        raise ValueError("missing tests: " + ", ".join(sorted(missing)))
    return len(passed)


def run(entry, quick):
    version, binary = entry
    cases = CASES if quick else CASES | {"TestXrayMobileIdle"}
    selector = "^(" + "|".join(sorted(cases)) + ")$"
    env = dict(os.environ, XRAY_BIN=str(binary), AXOTTLE_TEST_XRAY_IDLE="0" if quick else "1",
               GOPROXY="off", GONOPROXY="none", GOVCS="*:off")
    test = subprocess.run(["go", "test", "-mod=readonly", "-count=1", "-json", "-timeout=9m",
                           "-run", selector, "./internal/flowtools", "./internal/flowprobe"],
                          cwd=ROOT, env=env, stdout=subprocess.PIPE, text=True, timeout=720)
    events = [json.loads(line) for line in test.stdout.splitlines()]
    try:
        total = verify_events(events, cases)
        test.check_returncode()
    except (ValueError, subprocess.CalledProcessError) as err:
        lines = [e.get("Output", "") for e in events if e["Action"] == "output"]
        raise RuntimeError(f"Xray {version}: {err}\n" + "".join(lines)[-2400:]) from err
    print(f"Xray {version}: {len(cases)} tests passed ({total} including subtests)", flush=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("directory", type=Path, help="directory with xray-VERSION executables")
    parser.add_argument("--checksums", type=Path, default=local_checksums())
    parser.add_argument("--jobs", type=int, choices=range(1, 6), default=2)
    parser.add_argument("--quick", action="store_true", help="omit the 305-second idle test")
    args = parser.parse_args()
    if not args.checksums.is_file():
        parser.error("no checksum manifest for this host, specify a reviewed --checksums file")
    sums = manifest(args.checksums.read_text(encoding="ascii"))
    with tempfile.TemporaryDirectory(prefix="axottle-xray-") as tmp:
        bins = stage(args.directory, Path(tmp), sums)
        print(f"Verified {len(bins)} SHA-256 digests and versions. "
              + ("Quick run, idle test omitted." if args.quick else "Including idle test."), flush=True)
        with ThreadPoolExecutor(max_workers=args.jobs) as pool:
            list(pool.map(lambda entry: run(entry, args.quick), bins.items()))


if __name__ == "__main__":
    main()
