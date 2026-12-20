#!/usr/bin/env python3
"""Build a release payload and sign it with the maintainer's local Keychain identity."""
import argparse
import hashlib
import json
import os
import re
from pathlib import Path
import subprocess
import tarfile
import keyring
from cryptography.hazmat.primitives import hashes, serialization
from cryptography.hazmat.primitives.asymmetric import padding

parser=argparse.ArgumentParser()
parser.add_argument("sequence", type=int)
parser.add_argument("output", type=Path)
parser.add_argument("--agent-from",type=int,help="keep installed nodes and enrollment on a previous signed Agent build")
args=parser.parse_args()
if not 1<=args.sequence<=999999:
    parser.error("sequence out of range")
args.output.mkdir(exist_ok=True,parents=True)
base="v2.0.5"
rev=subprocess.check_output(["git","rev-parse","HEAD"],text=True).strip()
version=(Path(__file__).resolve().parents[2]/"VERSION").read_text().strip()
if not re.fullmatch(r"(?:0|[1-9][0-9]{0,7})(?:\.(?:0|[1-9][0-9]{0,7})){2}",version):
    parser.error("VERSION must contain MAJOR.MINOR.PATCH")
manifest=dict(repository="looksmm/axottle",sequence=args.sequence,version=version,base=base,commit=rev)
if args.agent_from is not None:
    if not 1<=args.agent_from<args.sequence:
        parser.error("--agent-from must refer to a previous release")
    ref=f"refs/tags/flow-{args.agent_from}^{{commit}}"
    commit=subprocess.check_output(["git","rev-parse","--verify",ref],text=True).strip()
    subprocess.run(["git","merge-base","--is-ancestor",commit,rev],check=True)
    manifest["panel_agent"]=dict(sequence=args.agent_from,commit=commit)
package="github.com/looksmm/AxottleV2/internal/"
for arch in ("amd64","arm64"):
    name="axottle-core-linux-"+arch
    binary=args.output/name
    flags=f"-s -w -X github.com/looksmm/AxottleV2-sdk/version.Version={version} -X github.com/looksmm/AxottleV2-sdk/version.Release=axottle@{version} -X github.com/looksmm/AxottleV2-sdk/version.EngineBase={base} -X github.com/looksmm/AxottleV2-sdk/version.EngineRequired=embedded -X github.com/looksmm/AxottleV2-sdk/version.Commit={rev} -X {package}flowtools.Build={args.sequence}"
    if args.agent_from is not None:
        flags += f" -X {package}flowtools.agentBuild={args.agent_from} -X {package}flowtools.agentCommit={commit}"
    if args.sequence == 1:
        flags += f" -X {package}flowtools.ChannelOnly=true"
    subprocess.run(["go","build","-mod=readonly","-trimpath","-ldflags",flags,"-o",str(binary),"./cmd/axottle-core"],
                   env={**os.environ,"CGO_ENABLED":"0","GOOS":"linux","GOARCH":arch},check=True)
    manifest["linux-"+arch]=hashlib.sha256(binary.read_bytes()).hexdigest()
native_version='looksmm-'+rev[:12]
native=dict(version=native_version)
for arch in ('amd64','arm64'):
    binary=args.output/('looksmm-agent-linux-'+arch)
    flags=f"-s -w -X github.com/looksmm/AxottleV2-sdk/version.Version={native_version} -X github.com/looksmm/AxottleV2-sdk/version.Commit={rev}"
    subprocess.run(['go','build','-mod=readonly','-trimpath','-ldflags',flags,'-o',str(binary),'github.com/looksmm/AxottleV2-agent/cmd/axottle-agent'],
                   env={**os.environ,'CGO_ENABLED':'0','GOOS':'linux','GOARCH':arch},check=True)
    native[arch]=hashlib.sha256(binary.read_bytes()).hexdigest()
tools=subprocess.check_output(['go','run','./cmd/axottle-agent-package','node-tools'])
(args.output/'looksmm-node-tools.sh').write_bytes(tools)
native['tools']=hashlib.sha256(tools).hexdigest()
manifest['native_agent']=native
manifest['watch']={}
for arch in ('amd64','arm64'):
    binary=args.output/('axottle-watch-linux-'+arch)
    subprocess.run(['go','build','-mod=readonly','-trimpath','-ldflags','-s -w','-o',str(binary),'./cmd/axottle-watch'],
                   env={**os.environ,'CGO_ENABLED':'0','GOOS':'linux','GOARCH':arch},check=True)
    manifest['watch'][arch]=hashlib.sha256(binary.read_bytes()).hexdigest()
frontend=subprocess.check_output(["go","run","./cmd/axottle-subscription-page"])
(args.output/"subscription-page-horizon.tar.gz").write_bytes(frontend)
manifest["subscription_page_sha256"]=hashlib.sha256(frontend).hexdigest()
archive=args.output/"fork-bootstrap.tar.gz"
with tarfile.open(archive, "w:gz") as target:
    for name in ("install.sh", "channel.py", "start.sh", "upgrade.sh"):
        target.add(Path(__file__).with_name(name), arcname=name)
manifest["bootstrap_sha256"]=hashlib.sha256(archive.read_bytes()).hexdigest()
agent_dir=Path(__file__).resolve().parents[1]/"agentupdates"
agent_release=json.loads((agent_dir/"release.json").read_text())
agent=(agent_dir/"update.py").read_bytes()
if ("MANAGER_VERSION = '"+agent_release["version"]+"'").encode() not in agent.splitlines() or ("RUNTIME = '"+agent_release["runtime"]+"'").encode() not in agent.splitlines():
    raise ValueError("node package metadata does not match the manager")
installer=subprocess.check_output(["go","run","./cmd/axottle-agent-package"])
manifest["agent_manager"]=dict(**agent_release, sha256=hashlib.sha256(agent).hexdigest(),
                               installer_sha256=hashlib.sha256(installer).hexdigest())
raw=(json.dumps(manifest,sort_keys=True)+"\n").encode()
pem=keyring.get_password("looksmm/axottle release signing","stable-v1")
key=serialization.load_pem_private_key(pem.encode(),password=None)
public=Path(__file__).with_name("release.pub").read_bytes()
if key.public_key().public_bytes(serialization.Encoding.PEM,serialization.PublicFormat.SubjectPublicKeyInfo)!=public:
    raise ValueError("release key does not match pinned public key")
(args.output/"fork-manifest.json").write_bytes(raw)
(args.output/"fork-manifest.sig").write_bytes(key.sign(raw,padding.PKCS1v15(),hashes.SHA256()))
