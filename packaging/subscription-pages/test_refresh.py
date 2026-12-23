import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

import refresh


class RefreshTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.directory = Path(tmp.name)
        self.loaded = self.directory / "loaded"
        self.loaded.write_text("before")
        for target in ["snapshot", "reload_worker", "time.sleep"]:
            stub = patch("refresh." + target)
            setattr(self, target.split(".")[-1], stub.start())
            self.addCleanup(stub.stop)

    def test_idle(self):
        self.snapshot.return_value = ("before", 2)
        refresh.refresh(self.directory)
        self.reload_worker.assert_not_called()

    def test_new_page_edit_and_removal(self):
        for state in [("added", 3), ("edited", 3), ("removed", 2)]:
            self.snapshot.return_value = state
            refresh.refresh(self.directory)
            refresh.refresh(self.directory)
            self.reload_worker.assert_called_once_with(state[1])
            self.assertEqual(self.loaded.read_text().strip(), state[0])
            self.reload_worker.reset_mock()

    def test_interrupted_or_unstable_read(self):
        self.snapshot.side_effect = [refresh.CheckFailed(), ("one", 3), ("two", 3)]
        with self.assertRaises(refresh.CheckFailed):
            refresh.refresh(self.directory)
        refresh.refresh(self.directory)
        self.reload_worker.assert_not_called()
        self.assertEqual(self.loaded.read_text(), "before")

    def test_failed_reload_not_marked_successful_or_retried_in_a_loop(self):
        self.snapshot.return_value = ("after", 3)
        self.reload_worker.side_effect = refresh.CheckFailed()
        with self.assertRaises(refresh.CheckFailed):
            refresh.refresh(self.directory)
        refresh.refresh(self.directory)
        self.assertFalse(self.loaded.exists())
        self.reload_worker.assert_called_once()

    def test_change_during_reload(self):
        self.snapshot.side_effect = [("one", 3), ("one", 3), ("before", 2)]
        with self.assertRaises(refresh.CheckFailed):
            refresh.refresh(self.directory)
        self.assertFalse(self.loaded.exists())
        self.assertFalse((self.directory / "attempt").exists())

    def test_corrected_digest_skips_failed_attempt_cooldown(self):
        self.snapshot.return_value = ("invalid", 3)
        self.reload_worker.side_effect = [refresh.CheckFailed(), None]
        with self.assertRaises(refresh.CheckFailed):
            refresh.refresh(self.directory)
        refresh.refresh(self.directory)
        self.snapshot.return_value = ("corrected", 4)
        refresh.refresh(self.directory)
        self.assertEqual(self.reload_worker.call_count, 2)
        self.assertEqual(self.loaded.read_text().strip(), "corrected")
        self.assertFalse((self.directory / "attempt").exists())


if __name__ == "__main__":
    unittest.main()
