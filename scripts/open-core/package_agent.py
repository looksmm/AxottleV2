"""Build the two native Agent artifacts and the unsigned release manifest."""
import hashlib
import json
import os
from pathlib import Path
import subprocess
import sys

ROOT = Path(__file__).resolve().parents[2]
VERSION = "github.com/looksmm/AxottleV2-sdk/version"
SEQUENCE = 231


def main():
    out = Path(sys.argv[1]).resolve()
    out.mkdir(mode=0o700, parents=True, exist_ok=False)
    os.chdir(ROOT)
    revision = subprocess.check_output(["git", "rev-parse", "HEAD"], text=True).strip()
    inputs = ["go.mod", "go.sum", "packaging", "cmd/axottle-agent-package", "internal/releasechannel", __file__]

    def clean():
        if subprocess.check_output(["git", "status", "--porcelain", "--", *inputs]):
            raise SystemExit("Commit changes to Agent build inputs before packaging")

    clean()
    env = dict(os.environ, GOWORK="off", CGO_ENABLED="0")
    label = "looksmm-" + revision[:12]
    metadata = {"version": label}
    for arch in ("amd64", "arm64"):
        target = out / ("looksmm-agent-linux-" + arch)
        subprocess.run(["go", "build", "-mod=readonly", "-trimpath", "-buildvcs=false",
                        "-ldflags", f"-s -w -X {VERSION}.Version={label} -X {VERSION}.Commit={revision}",
                        "-o", target, "github.com/looksmm/AxottleV2-agent/cmd/axottle-agent"],
                       check=True, env=dict(env, GOOS="linux", GOARCH=arch))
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
