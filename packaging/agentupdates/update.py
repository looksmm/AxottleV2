#!/usr/bin/python3
"""Node identity, local diagnostic workers and the managed WireGuard hook."""
import hashlib
import json
import os
from pathlib import Path
import platform
import re
import stat
import subprocess
import sys
import tempfile
from urllib.parse import urlsplit
from urllib.request import build_opener, HTTPRedirectHandler, Request

STATE = Path('/var/lib/axottle-agent')
MANAGER_VERSION = '2026.12.21'
RUNTIME = 'looksmm'
# A fixed diagnostic dependency, pinned below by architecture and digest.
PROBE_RELEASES = 'https://github.com/looksmm/axottle/releases/download/'
GITHUB = {'github.com', 'release-assets.githubusercontent.com', 'objects.githubusercontent.com'}
ARCH = {'x86_64': 'amd64', 'aarch64': 'arm64'}.get(platform.machine())


def download(url, hosts, state=None, proof=None):
    def allowed(u):
        a = urlsplit(u)
        return a.scheme == 'https' and a.hostname in hosts and not a.username and not a.password
    class Redirect(HTTPRedirectHandler):
        def redirect_request(self, req, fp, code, msg, headers, newurl):
            if not allowed(newurl) or (proof and newurl != url):
                raise ValueError('unexpected redirect')
            return super().redirect_request(req, fp, code, msg, headers, newurl)
    if not allowed(url):
        raise ValueError('unexpected download source')
    headers = {'User-Agent':'Axottle-node-update/1'}
    if state: headers['X-Axottle-Update-State'] = state
    if proof:
        headers['X-Axottle-Update-Proof'] = proof
        headers['X-Axottle-Manager-Version'] = MANAGER_VERSION
        # A standalone schedule install does not replace the old driver.
        driver = Path('/opt/axottle-looksmm/native/install.sh')
        if driver.is_file() and b'# AXOTTLE_UPDATE_CHANNEL=axottlev2' in driver.read_bytes().splitlines():
            headers['X-Axottle-Agent-Channel'] = 'axottlev2'
        if Path('/etc/systemd/system/timers.target.wants/axottle-region.timer').is_file(): headers['X-Axottle-Region-Check']='1'
        if state in ('current', 'disabled'):
            from_health = Path('/run/axottle-looksmm-agent/ready.json')
            try:
                ready = json.loads(from_health.read_bytes())
                pid = int(ready['pid'])
                live = Path('/proc/%d/exe' % pid).resolve(strict=True)
                root = Path('/opt/axottle-looksmm/native')
                if pid > 1 and live == (root/'current/axottle-agent').resolve(strict=True):
                    headers['X-Axottle-Running-SHA256'] = digest(live)
                    count = sum(1 for path in (root/'releases').glob('flow-*') if path.is_dir())
                    headers['X-Axottle-Release-Count'] = str(count)
                    headers['X-Axottle-Old-Directory'] = str(int(Path('/opt/axottle-agent').exists()))
            except (OSError, KeyError, TypeError, ValueError):
                pass
        if WARP_HOOK.is_file(): headers['X-Axottle-Warp-Hook']='1'
    return build_opener(Redirect).open(Request(url,headers=headers),timeout=20)


def document(url, hosts, proof=None, state=None):
    with download(url, hosts, state, proof) as response:
        data = response.read((1 << 20) + 1)
    if len(data) > 1 << 20:
        raise ValueError('metadata too large')
    return json.loads(data)


def digest(path):
    h = hashlib.sha256()
    with path.open('rb') as f:
        for chunk in iter(lambda: f.read(1 << 20), b''):
            h.update(chunk)
    return h.hexdigest()


def identity():
    state = json.loads((STATE / 'state.json').read_text())
    aid = state.get('agent_id') or state.get('id')
    if not isinstance(aid,str) or not re.fullmatch(r'ag_[a-zA-Z0-9_-]{1,70}',aid):
        raise ValueError('node enrollment missing')
    env = Path('/etc/axottle-agent/agent.env').read_text().splitlines()
    base, = [x.partition('=')[2].strip().strip('"').strip("'").rstrip('/') for x in env if x.startswith('AXE_URL=')]
    u = urlsplit(base)
    if u.scheme != 'https' or not u.hostname or u.username or u.password or u.query or u.fragment or u.path:
        raise ValueError('invalid panel URL')
    node, token = state.get('node_id',''), state.get('auth_token','')
    if not re.fullmatch(r'[A-Za-z0-9_-]{1,80}',node) or len(token)<12:
        raise ValueError('incomplete node identity')
    key = hashlib.sha256(('/'.join(('axottle-agent-policy-v1',aid,node,token[:12]))).encode()).hexdigest()
    proof = hashlib.sha256(('/'.join(('axottle-agent-poll-v1',aid,node,token[:12]))).encode()).hexdigest()
    return base + '/agent-policy/v1/' + key, {u.hostname}, proof


def system(*args, check=True):
    return subprocess.run(['systemctl', *args], check=check, capture_output=True, text=True, timeout=30)


# wg-quick's Table=off deliberately preserves the node's main default route.
# Strict reverse-path filtering would therefore reject replies received on warp.
WARP_HOOK = Path('/etc/systemd/system/wg-quick@.service.d/60-axottle-managed-warp.conf')


def prepare_warp_interface(name, config=Path('/etc/wireguard'), proc=Path('/proc/sys/net/ipv4/conf')):
    if not re.fullmatch(r'[a-zA-Z0-9_=+.-]{1,15}', name) or name in ('.','..','all','default'):
        return
    conf = config / (name + '.conf')
    try:
        mode = conf.lstat()
        if not stat.S_ISREG(mode.st_mode) or mode.st_uid != 0 or mode.st_mode & 0o022:
            return
        lines = conf.read_text().splitlines()
    except FileNotFoundError:
        return
    if '# axottle-managed-warp-native-v1' not in lines or not any(re.fullmatch(r'\s*Table\s*=\s*off\s*',line) for line in lines):
        return
    setting = proc / name / 'rp_filter'
    try:
        current = int(setting.read_text().strip())
        global_mode = int((proc/'all'/'rp_filter').read_text().strip())
        if max(current,global_mode) == 1:
            setting.write_text('2\n')
            if setting.read_text().strip() != '2':
                raise RuntimeError('WARP interface filter write did not persist')
            print('Set loose reverse path validation on managed WireGuard interface '+name,flush=True)
    except FileNotFoundError:
        return  # Interface disappeared while the system was changing.


def reconcile_active_warp():
    config = Path('/etc/wireguard')
    if not config.is_dir():
        return
    for interface in Path('/proc/sys/net/ipv4/conf').iterdir():
        prepare_warp_interface(interface.name)


# File hashes travel in the signed manager. Old installations with a region
# timer gain the same diagnostic on their next selected manager update.
REALITY_TAG = 'flow-97'
REALITY_HASHES = {
    'amd64':'cefd4bb1a784091be14f61a2fc9b6656ba6ce96ee20782c3f0af39b0a8266b84',
    'arm64':'ed081437794644e0d8ba6c3312fef0bb55300a12f420b8a3dd7ca8ecd113a789',
}
REGION_WORKER_SHA = 'dde86f9f0b0fdeb18aec834b02474af9bfd4f2ab12772db487042eee13bbf2d4'


def setup_reality():
    directory = Path(__file__).resolve().parent
    worker = directory / 'region.py'
    if directory != Path('/usr/local/lib/axottle-agent-schedule') or ARCH not in REALITY_HASHES or not worker.is_file():
        return
    # region.py ships in the same signed bundle. Never replace it from an older tag.
    if digest(worker) != REGION_WORKER_SHA:
        raise ValueError('reinstall signed node tools: region.py checksum mismatch')
    for tag, name, local, expected, limit, mode in (
        (REALITY_TAG, 'axottle-reality-probe-linux-' + ARCH, directory/'reality-probe', REALITY_HASHES[ARCH], 12 << 20, 0o755),
    ):
        if local.is_file() and digest(local) == expected:
            continue
        with tempfile.TemporaryDirectory(dir=directory) as tmp:
            stage = Path(tmp)/'download'
            with download(PROBE_RELEASES + tag + '/' + name, GITHUB) as res, stage.open('wb') as out:
                data = res.read(limit + 1)
                if len(data) > limit or hashlib.sha256(data).hexdigest() != expected:
                    raise ValueError('invalid signed diagnostic asset')
                out.write(data)
            stage.chmod(mode)
            os.replace(stage, local)


if __name__ == '__main__':
    if sys.argv[1:] == ['--setup-reality']:
        setup_reality()
        sys.exit(0)
    if len(sys.argv)==3 and sys.argv[1]=='--warp-up':
        prepare_warp_interface(sys.argv[2])
        sys.exit(0)
    if len(sys.argv)==2 and sys.argv[1]=='--active-warp':
        reconcile_active_warp()
        sys.exit(0)
    sys.exit('Use source-schedule.py for signed agent updates.')
