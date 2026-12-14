"""Retire obsolete, recognized files after native installer confirmation."""
import hashlib
import os
from pathlib import Path
import re
import stat
import subprocess
import tarfile
import tempfile

BASE = Path('/opt/axottle-looksmm/native')
FILES = {'axottle-agent', 'SHA256', 'VERSION', 'node-tools.sh', 'TOOLS_SHA256', 'axottle-agent.service'}
OLD_HELPERS = {
    'axottle-warp-install.sh': {
        '9fe9944bd0e556abfe38e81807b5b434b641463992920b53ba838235aa7a41f9',
        'f4c621b48ddb11bb8f397f073e5aaaee052add6248ee5e17ec9c35ba85c2c31a',
    },
    'wgcf': {'2ff97f2201972ce582a424455d50a3719a380eef0cd1f3144f7779348e122a2c'},
}


def owned(path, directory=False):
    st = path.lstat()
    kind = stat.S_ISDIR(st.st_mode) if directory else stat.S_ISREG(st.st_mode) and st.st_nlink == 1
    return kind and st.st_uid == os.geteuid() and not st.st_mode & 0o022


def digest(path):
    with path.open('rb') as f:
        h = hashlib.sha256()
        for block in iter(lambda: f.read(1 << 20), b''):
            h.update(block)
    return h.hexdigest()


def release(path):
    return (re.fullmatch(r'flow-[1-9][0-9]{0,5}', path.name) and owned(path, True)
            and set(p.name for p in path.iterdir()) == FILES
            and all(owned(path / name) for name in FILES)
            and re.fullmatch('looksmm-[0-9a-f]{12}', (path / 'VERSION').read_text().strip())
            and digest(path / 'axottle-agent') == (path / 'SHA256').read_text().strip()
            and digest(path / 'node-tools.sh') == (path / 'TOOLS_SHA256').read_text().strip())


def prune(base, running):
    # Both links are written under the installer's exclusive lock.
    releases = base / 'releases'
    if (base / 'pending').exists() or not owned(base, True) or not owned(releases, True):
        return
    keep = []
    for name in ('current', 'previous'):
        link = base / name
        if not link.is_symlink() or not re.fullmatch(r'releases/flow-[1-9][0-9]{0,5}', os.readlink(link)):
            return
        target = base / os.readlink(link)
        if not release(target):
            return
        keep.append(target)
    current, previous = keep
    if current == previous or current / 'axottle-agent' not in running:
        return
    for path in releases.iterdir():
        if path in keep or path / 'axottle-agent' in running or not release(path):
            continue
        if int(path.name[5:]) >= int(current.name[5:]):
            continue
        for name in FILES:
            (path / name).unlink()
        path.rmdir()


def retire_helpers(running):
    # Only the obsolete packaged CLI, never credentials, profiles or live WARP.
    root = Path('/opt/axottle-agent')
    link = Path('/usr/local/bin/axottle-warp-install.sh')
    if not root.exists() or not link.is_symlink() or os.readlink(link) != str(root / 'bin' / link.name):
        return
    if not owned(root, True) or not owned(root / 'bin', True) or set(root.iterdir()) != {root / 'bin'}:
        return
    files = list((root / 'bin').iterdir())
    if not link.is_file() or any(p in running or not owned(p) or digest(p) not in OLD_HELPERS.get(p.name, ()) for p in files):
        return
    paths = [p for p in ('/etc/systemd/system', '/etc/cron.d', '/etc/wireguard', '/var/spool/cron',
                         '/usr/local/sbin', '/etc/init.d', '/etc/crontab') if Path(p).exists()]
    if not paths or subprocess.run(['grep', '-rIlE', '/opt/axottle-agent/|/usr/local/bin/axottle-warp-install', *paths],
                                   stdout=subprocess.DEVNULL, timeout=15).returncode != 1:
        return
    for cmd in Path('/proc').glob('[0-9]*/cmdline'):
        try:
            if b'axottle-warp-install.sh' in cmd.read_bytes():
                return
        except FileNotFoundError:
            continue
    with tempfile.NamedTemporaryFile(dir='/var/backups', prefix='axottle-retired-', suffix='.tar.gz', delete=False) as f:
        with tarfile.open(fileobj=f, mode='w:gz') as backup:
            for p in files + [link]:
                backup.add(p, arcname=str(p)[1:], recursive=False)
        f.flush()
        os.fsync(f.fileno())
    with tarfile.open(f.name, 'r:gz') as backup:
        if any(backup.extractfile(str(p)[1:]).read() != p.read_bytes() for p in files):
            raise OSError('helper archive did not verify')
    link.unlink()
    for p in files:
        p.unlink()
    (root / 'bin').rmdir()
    root.rmdir()


def maintain():
    if os.geteuid() or not Path('/proc/self/fd/8').exists() or not (BASE / 'install.lock').samefile('/proc/self/fd/8'):
        return
    pid = int(subprocess.check_output(['systemctl', 'show', '-p', 'MainPID', '--value', 'axottle-agent.service']))
    if pid <= 1 or not (BASE / 'current/axottle-agent').samefile('/proc/%d/exe' % pid):
        return
    running = set()
    for exe in Path('/proc').glob('[0-9]*/exe'):
        try:
            running.add(exe.resolve(strict=True))
        except FileNotFoundError:
            continue
    prune(BASE, running)
    retire_helpers(running)


if __name__ == '__main__':
    maintain()
