from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch
import update as u


import retention


class NativeTools(unittest.TestCase):
    def test_signed_bundle(self):
        self.assertEqual(u.REGION_WORKER_SHA, u.digest(Path(u.__file__).with_name("region.py")))
        self.assertEqual(u.RUNTIME, 'looksmm')
        self.assertNotIn('Axottle/axottle-agent-releases', Path(u.__file__).read_text())

    def test_retention(self):
        with tempfile.TemporaryDirectory() as d:
            base = Path(d)
            root = base / 'releases'
            root.mkdir()
            for n in range(1, 8):
                r = root / ('flow-%d' % n)
                r.mkdir()
                for name in retention.FILES:
                    (r / name).write_text('looksmm-' + 'a'*12)
                for name, md in [('axottle-agent','SHA256'), ('node-tools.sh','TOOLS_SHA256')]:
                    (r / md).write_text(u.digest(r / name))
            (base / 'current').symlink_to('releases/flow-6')
            (base / 'previous').symlink_to('releases/flow-5')
            (root / 'flow-4/extra').touch()
            (root / 'flow-3/SHA256').write_text('bad')
            (root / 'flow-8').symlink_to(root / 'flow-1')
            live = {root / 'flow-6/axottle-agent', root / 'flow-2/axottle-agent'}
            (base / 'pending').touch()
            retention.prune(base, live)
            self.assertTrue((root / 'flow-1').exists())
            (base / 'pending').unlink()
            retention.prune(base, set())
            self.assertTrue((root / 'flow-1').exists())
            retention.prune(base, live)
            self.assertEqual({p.name for p in root.iterdir()}, {'flow-%d' % n for n in range(2, 9)})


class WarpInterface(unittest.TestCase):
    def test_only_managed_table_off_tunnel_gets_an_interface_override(self):
        from types import SimpleNamespace
        with tempfile.TemporaryDirectory() as d:
            root=Path(d)
            conf=root/'cfg'
            conf.mkdir()
            proc=root/'proc'
            for interface in ('all','default','ens3','warp'):
                (proc/interface).mkdir(parents=True)
                (proc/interface/'rp_filter').write_text('1\n')
            managed='# axottle-managed-warp-native-v1\n[Interface]\nTable = off\n'
            (conf/'warp.conf').write_text(managed)
            original=Path.lstat
            def owned(path):
                st=original(path)
                return SimpleNamespace(st_uid=0,st_mode=st.st_mode)
            with patch.object(Path,'lstat',owned):
                for invalid in ['../../ens3','all','default','ens3','']:
                    u.prepare_warp_interface(invalid,conf,proc)
                setting=proc/'warp'/'rp_filter'
                for config,g,i,expected in [(managed,1,1,2),(managed,1,0,2),(managed,0,0,0),(managed,2,1,1),
                                            (managed.replace('off','auto'),1,1,1),(managed.split('\n',1)[1],1,1,1)]:
                    (conf/'warp.conf').write_text(config)
                    (proc/'all'/'rp_filter').write_text(str(g))
                    setting.write_text(str(i))
                    u.prepare_warp_interface('warp',conf,proc)
                    self.assertEqual(int(setting.read_text()),expected)
                    self.assertEqual(int((proc/'all'/'rp_filter').read_text()),g)
            self.assertEqual((proc/'ens3'/'rp_filter').read_text(),'1\n')
            self.assertEqual((proc/'default'/'rp_filter').read_text(),'1\n')
