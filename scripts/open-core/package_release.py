"""Rebuild Linux archives from a clean Git revision. No access to signing keys."""
import hashlib
import importlib.util
import json
from pathlib import Path
import re
import subprocess
import tempfile

spec = importlib.util.spec_from_file_location('package_dev', Path(__file__).with_name('package_dev.py'))
bundle = importlib.util.module_from_spec(spec)
spec.loader.exec_module(bundle)
ROOT = bundle.ROOT
SEQUENCE = 44
# Reviewed minimum sequence for an atomic Core-only update with binary rollback.
# Raise this for incompatible schema/service changes, or set to 0 for manual releases.
CORE_UPDATE_FROM = 25


def main():
    version = (ROOT / 'VERSION').read_text(encoding='ascii').strip()
    commit = bundle.revision()
    if not re.fullmatch(r'(?:0|[1-9][0-9]{0,7})(?:\.(?:0|[1-9][0-9]{0,7})){2}', version):
        raise SystemExit('Expected a stable version in VERSION')
    if not re.fullmatch(r'[0-9a-f]{40}', commit):
        raise SystemExit('Release builds require a clean Git checkout')
    output = ROOT / 'bin/release'
    output.mkdir(parents=True, exist_ok=True)
    metadata = dict(purpose='AxottleV2-release-v1', repository='looksmm/AxottleV2',
                    version=version, sequence=SEQUENCE, commit=commit, base='v2.0.5', core_update_from=CORE_UPDATE_FROM, linux={})
    with tempfile.TemporaryDirectory(dir=output) as temp:
        stage = Path(temp)
        archives = []
        with (stage / 'horizon.tar.gz').open('xb') as horizon:
            subprocess.run(['go', 'run', '-mod=readonly', './cmd/axottle-subscription-page'],
                           cwd=ROOT, stdout=horizon, check=True)
        horizon = (stage / 'horizon.tar.gz').read_bytes()
        for arch in bundle.MACHINES:
            target = stage / ('linux-' + arch)
            target.mkdir()
            subprocess.run(['make', 'release-binaries', f'RELEASE_OUT={target}',
                            f'RELEASE_VERSION={version}', f'RELEASE_COMMIT={commit}',
                            f'RELEASE_ARCH={arch}', f'RELEASE_BUILD={SEQUENCE}'], cwd=ROOT, check=True)
            if horizon not in (target / 'axottle-agent').read_bytes():
                raise SystemExit("Agent and Core disagree on deliverykit/horizon.tar.gz")
            path = bundle.build(stage, arch, commit, version=version, binaries=stage)
            archives.append(path)
            metadata['linux'][arch] = dict(archive=path.name, size=path.stat().st_size,
                                           sha256=hashlib.sha256(path.read_bytes()).hexdigest())
        if bundle.revision() != commit:
            raise SystemExit('Working tree changed during compilation')
        sums, manifest = stage / 'SHA256SUMS', stage / 'fork-manifest.json'
        sums.write_text(''.join(bundle.checksum(p.name, p.read_bytes()) for p in archives), encoding='ascii')
        manifest.write_text(json.dumps(metadata, sort_keys=True, separators=(',', ':')) + '\n', encoding='ascii')
        for path in [*archives, sums, manifest]:
            path.replace(output / path.name)
            print('bin/release/' + path.name)


if __name__ == '__main__':
    main()
