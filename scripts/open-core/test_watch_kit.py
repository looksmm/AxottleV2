"""Check the Watch upgrade as it is delivered in each stable archive."""
from pathlib import Path
import tarfile
import tempfile
import unittest

import package_dev as bundle


class WatchKitTest(unittest.TestCase):
    def test_installer_and_all_relative_includes_are_checksummed(self):
        for arch, machine in bundle.MACHINES.items():
            with self.subTest(arch=arch), tempfile.TemporaryDirectory() as work:
                root = Path(work)
                binaries = root / ('linux-' + arch)
                binaries.mkdir()
                header = b'\x7fELF\x02\x01' + bytes(12) + machine.to_bytes(2, 'little')
                for program in (*bundle.PROGRAMS, 'axottle-watch'):
                    (binaries / program).write_bytes(header)
                (root / 'horizon.tar.gz').write_bytes(b'fixture')
                archive = bundle.build(root, arch, 'a' * 40, version='1.0.0', binaries=root)
                with tarfile.open(archive, 'r:gz') as package:
                    sums = package.extractfile('SHA256SUMS').read().decode().splitlines()
                    pending = ['install.sql', 'axottle-watch.service']
                    checked = set()
                    while pending:
                        relative = pending.pop()
                        if relative in checked:
                            continue
                        checked.add(relative)
                        name = 'packaging/watchdog/' + relative
                        data = package.extractfile(name).read()
                        self.assertEqual(data, (bundle.ROOT / name).read_bytes())
                        self.assertIn(bundle.checksum(name, data).strip(), sums)
                        for line in data.decode().splitlines():
                            if line.strip().startswith(('\\ir ', '\\include_relative ')):
                                pending.append(line.split()[1])
                    self.assertEqual(checked, set(bundle.WATCH_KIT))
