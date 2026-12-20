"""Materialize the pinned web module without writing to the Go module cache."""
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import tempfile

MODULE = 'github.com/looksmm/AxottleV2-web'


def module_source(root):
    env = dict(os.environ, GOWORK='off')
    info = json.loads(subprocess.check_output(
        ['go', 'list', '-m', '-mod=readonly', '-json', MODULE], cwd=root, env=env))
    if info.get('Replace') or not info.get('Version'):
        raise ValueError('The UI must use a pinned module without replacements')
    lock = (root / 'go.sum').read_text().splitlines()
    module = json.loads(subprocess.check_output(
        ['go', 'mod', 'download', '-json', MODULE], cwd=root, env=env))
    version = info['Version']
    if (module['Version'] != version or
            f"{MODULE} {version} {module['Sum']}" not in lock or
            f"{MODULE} {version}/go.mod {module['GoModSum']}" not in lock):
        raise ValueError('Missing or inconsistent web module checksums')
    # Check extracted files too, before executing any code from the UI.
    subprocess.run(['go', 'mod', 'verify'], cwd=root, env=env, check=True,
                   stdout=subprocess.DEVNULL)
    return Path(module['Dir'])


def source_digest(ui):
    digest = hashlib.sha256()
    generated_dirs = {'node_modules', '.next', 'out', 'lib/generated', 'public/_assets'}
    sources = []
    for directory, directories, filenames in os.walk(ui):
        root = Path(directory)
        for name in directories + filenames:
            if (root / name).is_symlink():
                raise ValueError('UI source symlinks are not allowed.')
        directories[:] = [name for name in directories
                          if (root / name).relative_to(ui).as_posix() not in generated_dirs]
        for name in filenames:
            if name == '.DS_Store':
                continue
            if root == ui and name in {'next-env.d.ts', 'tsconfig.tsbuildinfo'}:
                continue
            file = root / name
            if file.is_file():
                sources.append(file)
    for file in sorted(sources):
        digest.update(str(file.relative_to(ui)).encode() + b'\0' + file.read_bytes())
    return digest.hexdigest()


def prepare_web(root):
    source = module_source(root)
    web = root / 'web'
    ui = web / 'admin'
    marker = web / '.admin-source'
    if web.is_symlink() or ui.is_symlink() or marker.is_symlink():
        raise ValueError('Web build paths must not be symlinks')
    web.mkdir(exist_ok=True)
    digest = source_digest(source)
    if ui.exists():
        if not marker.is_file() or source_digest(ui) != marker.read_text().strip():
            raise ValueError('Local web/admin changes detected. Move them aside before rebuilding.')
        if marker.read_text().strip() == digest:
            return ui
    # Node needs a writable copy. Keep the previous tree intact until the new
    # source is complete, including when a module download or copy fails.
    with tempfile.TemporaryDirectory(dir=web) as temp:
        stage = Path(temp) / 'admin'
        for file in source.rglob('*'):
            if file.is_file():
                dest = stage / file.relative_to(source)
                dest.parent.mkdir(parents=True, exist_ok=True)
                shutil.copyfile(file, dest)
        if source_digest(stage) != digest:
            raise ValueError('Web source copy is incomplete')
        previous = Path(temp) / 'previous'
        if ui.exists():
            ui.rename(previous)
        try:
            stage.rename(ui)
        except BaseException:
            if previous.exists():
                previous.rename(ui)
            raise
        marker.write_text(digest + '\n')
    return ui


if __name__ == '__main__':
    print(prepare_web(Path(__file__).resolve().parents[2]))
