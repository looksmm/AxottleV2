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

    def test_symlink_refused(self):
        (self.root / 'web').symlink_to(self.source)
        with self.assertRaises(ValueError):
            prepare_web(self.root)
