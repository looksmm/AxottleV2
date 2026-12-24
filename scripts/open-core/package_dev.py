"""Assemble the two Linux test archives. No signing, uploading or installing."""
import gzip
import hashlib
import io
from pathlib import Path
import subprocess
import tarfile
import tempfile

ROOT = Path(__file__).resolve().parents[2]
PROGRAMS = ('axottle', 'axottle-agent', 'axottle-engine')
MACHINES = {'amd64': 62, 'arm64': 183}
# install.sql includes the adjacent SQL files with psql's relative include.
# Keep the stable upgrade self-contained, without globbing local files.
WATCH_KIT = (
    'axottle-watch.service', 'install.sql', 'policy.sql', 'abuse.sql', 'probes.sql',
    'telegram.sql', 'availability.sql', 'notification_filters.sql', 'sites.sql',
)
DELIVERY_KIT = (
    'bootstrap.py', 'role.py', 'control.py', 'refresh.py', 'snapshot.cjs', 'compose.yml', 'Caddyfile',
    'axottle-subscription-bootstrap.service', 'axottle-page-refresh.service', 'axottle-page-refresh.timer',
    'axottle-subscription-check.service', 'axottle-subscription-check.timer',
    'partner_edge.py', 'partner-edge/compose.override.yaml', 'partner-edge/health.cjs',
    'partner-edge/partners.caddy',
)


def revision():
    def git(*args):
        return subprocess.check_output(['git', *args], cwd=ROOT, text=True,
                                       stderr=subprocess.DEVNULL).strip()
    try:
        commit = git('rev-parse', 'HEAD')
        return commit + (' (modified)' if git('status', '--porcelain') else '')
    except (FileNotFoundError, subprocess.CalledProcessError):
        return 'unknown'


def checksum(name, data):
    return f'{hashlib.sha256(data).hexdigest()}  {name}\n'


def add(archive, name, data):
    item = tarfile.TarInfo(name)
    item.mode = 0o755 if name in PROGRAMS or name in ('install.sh', 'axottle-watch') else 0o644
    item.size = len(data)
    archive.addfile(item, io.BytesIO(data))
    return checksum(name, data)


def build(folder, arch, commit, *, version='dev', binaries=None):
    label = f'AxottleV2-{version}-linux-{arch}'
    target = folder / (label + '.tar.gz')
    notice = f'{label}\nhttps://github.com/looksmm/AxottleV2\nSource commit {commit}\n\n'
    notice += (
        'Unsigned development binaries for isolated testing only. Local setup in docs/server-security.ru.md.\n'
        'Тестовая сборка без подписи, Xray и обновлений. Локальная установка описана в docs/server-security.ru.md. '
        'Не устанавливайте поверх действующей версии.\n'
    ) if version == 'dev' else (
        'Verify the detached archive signature before extraction. Local setup is for fresh hosts only.\n'
        'Инструкции по установке и обновлению см. в описании выпуска на GitHub.\n'
    )
    with target.open('wb') as raw, gzip.GzipFile(filename='', mode='wb', fileobj=raw,
                                                mtime=0, compresslevel=6) as stream:
        with tarfile.open(fileobj=stream, mode='w') as archive:
            sums = add(archive, 'BUILD.txt', notice.encode())
            for name in ('LICENSE', 'go.mod', 'go.sum', 'docs/components.ru.md', 'install.sh',
                         'docs/security.ru.md', 'docs/server-security.ru.md',
                         'packaging/security/install_local.py',
                         'packaging/security/axottlev2.service',
                         'packaging/security/axottlev2-guard.service',
                         'packaging/security/axottlev2-guard.timer',
                         'packaging/security/axottle-ssh.service',
                         'packaging/security/axottle-ssh.timer',
                         'packaging/security/axottle-sshd.local'):
                sums += add(archive, name, (ROOT / name).read_bytes())
            # Keep the fixed development rehearsal layout compatible with
            # earlier archives. Stable releases include the optional Watch
            # upgrade and its scoped views under the same signed digest.
            programs = PROGRAMS
            if version != 'dev':
                programs += ('axottle-watch',)
                for name in ('packaging/security/axottlev2-update.socket',
                             'packaging/security/axottlev2-update@.service',
                             'docs/regional-notifications.ru.md', 'docs/agent-monitoring.ru.md',
                             'docs/subscription-page.md', 'docs/subscription-bootstrap.ru.md',
                             'docs/subscription-lifecycle.ru.md', 'docs/partner-edge.ru.md',
                             'internal/releasechannel/release-v1.pub'):
                    sums += add(archive, name, (ROOT / name).read_bytes())
                for relative in WATCH_KIT:
                    name = 'packaging/watchdog/' + relative
                    sums += add(archive, name, (ROOT / name).read_bytes())
                for relative in DELIVERY_KIT:
                    name = 'packaging/subscription-pages/' + relative
                    sums += add(archive, name, (ROOT / name).read_bytes())
                sums += add(archive, 'packaging/subscription-pages/horizon.tar.gz',
                            (binaries / 'horizon.tar.gz').read_bytes())
            for name in programs:
                data = ((binaries or ROOT / 'bin') / ('linux-' + arch) / name).read_bytes()
                if data[:6] != b'\x7fELF\x02\x01' or int.from_bytes(data[18:20], 'little') != MACHINES[arch]:
                    raise ValueError(f'Unexpected ELF architecture for {arch}/{name}')
                sums += add(archive, name, data)
            add(archive, 'SHA256SUMS', sums.encode())
    return target


def main():
    output = ROOT / 'bin/dev'
    commit = revision()
    output.mkdir(exist_ok=True)
    with tempfile.TemporaryDirectory(dir=output) as temp:
        files = [build(Path(temp), arch, commit) for arch in MACHINES]
        sums = Path(temp) / 'SHA256SUMS'
        sums.write_text(''.join(checksum(p.name, p.read_bytes()) for p in files))
        for path in [*files, sums]:
            path.replace(output / path.name)
            print('bin/dev/' + path.name)


if __name__ == '__main__':
    main()
