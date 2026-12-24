"""Build the two native Agent artifacts and the unsigned release manifest."""
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tempfile

ROOT = Path(__file__).resolve().parents[2]
VERSION = "github.com/looksmm/AxottleV2-sdk/version"
SEQUENCE = 238


AGENT = "github.com/looksmm/AxottleV2-agent"


def stage_agent(stage, horizon):
    """Compile the pinned Agent with the same generated page as the Core archive.

    Use a private source directory. Never edit the module cache or accept a
    replacement module. Retain the dependency versions selected by Core.
    """
    directory = subprocess.check_output(
        ["go", "list", "-mod=readonly", "-f", "{{if not .Module.Replace}}{{.Module.Dir}}{{end}}",
         AGENT + "/cmd/axottle-agent"],
        cwd=ROOT, env=dict(os.environ, GOWORK="off"), text=True)
    if not directory.strip():
        raise SystemExit("Expected the pinned Agent module")
    source = Path(directory.strip())
    for name in ("cmd/axottle-agent", "internal", "siterecovery"):
        shutil.copytree(source / name, stage / name, copy_function=shutil.copyfile)
    for name in ("go.mod", "go.sum"):
        shutil.copyfile(ROOT / name, stage / name)
    subprocess.run(["go", "mod", "edit", "-module=" + AGENT, "-droprequire=" + AGENT],
                   cwd=stage, env=dict(os.environ, GOWORK="off"), check=True)
    kit = stage / "cmd/axottle-agent/deliverykit"
    verify_delivery_kit(kit, horizon)


def verify_delivery_kit(kit, horizon):
    source = ROOT / "packaging/subscription-pages"
    for name in ("bootstrap.py", "role.py", "refresh.py", "control.py", "Caddyfile", "compose.yml",
                 "snapshot.cjs", "axottle-page-refresh.service", "axottle-page-refresh.timer",
                 "axottle-subscription-bootstrap.service", "horizon.tar.gz"):
        expected = horizon if name == "horizon.tar.gz" else (source / name).read_bytes()
        actual = (kit / name).read_bytes()
        if actual != expected:
            raise SystemExit(f"Agent and Core disagree on deliverykit/{name} "
                             f"(Agent {hashlib.sha256(actual).hexdigest()}, Core {hashlib.sha256(expected).hexdigest()})")

    gateway = kit.parent / "gatewaykit"
    for name in ("partner_edge.py", "partner-edge/partners.caddy", "partner-edge/health.cjs",
                 "partner-edge/compose.override.yaml", "release-v1.pub"):
        expected = ROOT / "internal/releasechannel" / name if name == "release-v1.pub" else source / name
        if (gateway / name).read_bytes() != expected.read_bytes():
            raise SystemExit("Agent and Core disagree on gatewaykit/" + name)


def build_agent(output, flags, arch=None, horizon=None):
    env = dict(os.environ, GOWORK="off")
    release = (ROOT / "VERSION").read_text(encoding="ascii").strip()
    if not re.fullmatch(r"[0-9]+\.[0-9]+\.[0-9]+", release):
        raise SystemExit("Expected a stable version for the subscription gateway")
    flags += " -X main.gatewayDefaultRelease=" + release
    if horizon is None:
        horizon = subprocess.check_output(
            ["go", "run", "-mod=readonly", "./cmd/axottle-subscription-page"], cwd=ROOT, env=env)
    if arch:
        env.update(CGO_ENABLED="0", GOOS="linux", GOARCH=arch)
    output = Path(output).resolve()
    with tempfile.TemporaryDirectory(prefix="axottle-agent-") as work:
        stage_agent(Path(work), horizon)
        subprocess.run(["go", "build", "-mod=readonly", "-trimpath", "-buildvcs=false",
                        "-ldflags", flags, "-o", output, "./cmd/axottle-agent"],
                       cwd=work, check=True, env=env)
    if horizon not in output.read_bytes():
        raise SystemExit("Agent binary does not embed the packaged Horizon page")


def main():
    if len(sys.argv) == 5 and sys.argv[1] == "build":
        build_agent(sys.argv[2], sys.argv[3], sys.argv[4])
        return
    out = Path(sys.argv[1]).resolve()
    out.mkdir(mode=0o700, parents=True, exist_ok=False)
    os.chdir(ROOT)
    revision = subprocess.check_output(["git", "rev-parse", "HEAD"], text=True).strip()
    inputs = ["go.mod", "go.sum", "VERSION", "packaging", "cmd/axottle-agent-package", "cmd/axottle-subscription-page",
              "internal/subpage/horizon", "internal/statuspage", "internal/releasechannel", __file__]

    def clean():
        if subprocess.check_output(["git", "status", "--porcelain", "--", *inputs]):
            raise SystemExit("Commit changes to Agent build inputs before packaging")

    clean()
    env = dict(os.environ, GOWORK="off", CGO_ENABLED="0")
    horizon = subprocess.check_output(
        ["go", "run", "-mod=readonly", "./cmd/axottle-subscription-page"], env=env)
    label = "looksmm-" + revision[:12]
    metadata = {"version": label}
    for arch in ("amd64", "arm64"):
        target = out / ("looksmm-agent-linux-" + arch)
        build_agent(target, f"-s -w -X {VERSION}.Version={label} -X {VERSION}.Commit={revision}", arch, horizon)
        metadata[arch] = hashlib.sha256(target.read_bytes()).hexdigest()
    tools = subprocess.check_output(["go", "run", "-mod=readonly", "./cmd/axottle-agent-package", "node-tools"], env=env)
    subprocess.run(["bash", "-n"], input=tools, check=True)
    (out / "looksmm-node-tools.sh").write_bytes(tools)
    metadata["tools"] = hashlib.sha256(tools).hexdigest()
    clean()
    manifest = dict(sequence=SEQUENCE, repository="looksmm/AxottleV2", commit=revision, native_agent=metadata)
    (out / "fork-manifest.json").write_text(json.dumps(manifest, sort_keys=True) + "\n", encoding="ascii")


if __name__ == "__main__":
    main()
