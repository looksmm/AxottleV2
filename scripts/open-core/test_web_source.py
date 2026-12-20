from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

from web_source import prepare_web


class WebSourceTest(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.source = self.root / 'module'
        self.source.mkdir()
        (self.source / 'package.json').write_text('v1')
        mock = patch('web_source.module_source', return_value=self.source)
        mock.start()
        self.addCleanup(mock.stop)

    def test_reuse_and_upgrade(self):
        ui = prepare_web(self.root)
        (ui / 'node_modules').mkdir()
        self.assertEqual(prepare_web(self.root), ui)
        self.assertTrue((ui / 'node_modules').is_dir())
        (self.source / 'package.json').write_text('v2')
        self.assertEqual((prepare_web(self.root) / 'package.json').read_text(), 'v2')
        self.assertFalse((ui / 'node_modules').exists())

    def test_local_changes_survive(self):
        ui = prepare_web(self.root)
        (ui / 'package.json').write_text('local')
        with self.assertRaises(ValueError):
            prepare_web(self.root)
        self.assertEqual((ui / 'package.json').read_text(), 'local')

    def test_finder_metadata_does_not_change_build_id(self):
        ui = prepare_web(self.root)
        (ui / '.DS_Store').write_bytes(b'local metadata')
        self.assertEqual(prepare_web(self.root), ui)

    def test_symlink_refused(self):
        (self.root / 'web').symlink_to(self.source)
        with self.assertRaises(ValueError):
            prepare_web(self.root)

    def test_build_paths_cannot_redirect_writes(self):
        ui = prepare_web(self.root)
        for name in ('node_modules', '.next', 'out', 'lib/generated', 'public/_assets', 'next-env.d.ts'):
            with self.subTest(path=name):
                link = ui / name
                link.parent.mkdir(parents=True, exist_ok=True)
                link.symlink_to(self.source if name != 'next-env.d.ts' else self.source / 'package.json')
                with self.assertRaisesRegex(ValueError, 'symlinks'):
                    prepare_web(self.root)
                link.unlink()

    def test_unrelated_generated_directory_is_preserved(self):
        ui = prepare_web(self.root)
        local = ui / 'src/generated/notes'
        local.parent.mkdir(parents=True)
        local.write_text('local')
        (self.source / 'package.json').write_text('v2')
        with self.assertRaisesRegex(ValueError, 'Local web/admin changes'):
            prepare_web(self.root)
        self.assertEqual(local.read_text(), 'local')
