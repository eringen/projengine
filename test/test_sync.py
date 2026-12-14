"""Real temporary Git repositories exercise safe push-to-checkout updates."""
import fcntl
import importlib.util
import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import patch

ROOT = Path(__file__).resolve().parents[1]
spec = importlib.util.spec_from_file_location("sync_workspace", ROOT / "deploy/sync-workspace.py")
syncer = importlib.util.module_from_spec(spec)
spec.loader.exec_module(syncer)


def git(repo, *args):
    return subprocess.check_output(["git", "-C", str(repo), *args], stderr=subprocess.DEVNULL, text=True).strip()


class SyncTest(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name).resolve()
        self.origin, self.writer, self.checkout = [self.root / name for name in ("origin.git", "writer", "checkout")]
        self.writer.mkdir()
        git(self.writer, "init", "-q", "-b", "main")
        # Fixture-only identity; tests are portable without a real signing key.
        for key, value in [("user.name", "Test fixture"), ("user.email", "fixture@example.invalid"), ("commit.gpgsign", "false")]:
            git(self.writer, "config", key, value)
        (self.writer / ".gitignore").write_text(".projengine.lock\n")
        (self.writer / "task.md").write_text("queued\n")
        self.commit("Initial fixture")
        subprocess.run(["git", "clone", "--bare", str(self.writer), str(self.origin)], check=True, capture_output=True)
        git(self.writer, "remote", "add", "origin", str(self.origin))
        subprocess.run(["git", "clone", str(self.origin), str(self.checkout)], check=True, capture_output=True)
        self.lock = self.root / "workspace.lock"

    def commit(self, message):
        git(self.writer, "add", "-A")
        git(self.writer, "commit", "-q", "-m", message)

    def publish(self):
        (self.writer / "task.md").unlink()
        self.commit("Remove queued task")
        git(self.writer, "push", "origin", "main")

    def sync(self):
        return syncer.sync(self.checkout, self.origin, self.lock)

    def test_push_deletion_fast_forwards(self):
        self.publish()
        self.assertEqual(self.sync(), "current")
        self.assertFalse((self.checkout / "task.md").exists())
        self.assertEqual(git(self.checkout, "rev-parse", "HEAD"), git(self.origin, "rev-parse", "main"))
        self.assertEqual(git(self.checkout, "status", "--porcelain"), "")

    def test_web_push_refreshes_tracking_ref_without_touching_drafts(self):
        before = git(self.checkout, "rev-parse", "origin/main")
        self.publish()
        # A push by path advances the bare branch and local HEAD only.
        git(self.checkout, "fetch", str(self.origin), "main")
        git(self.checkout, "merge", "--ff-only", "FETCH_HEAD")
        self.assertEqual(git(self.checkout, "rev-parse", "origin/main"), before)
        draft = self.checkout / "draft.md"
        draft.write_text("private draft")
        git(self.checkout, "add", "draft.md")
        draft.write_text("newer draft")
        with self.lock.open("w") as stream:
            fcntl.flock(stream, fcntl.LOCK_EX)
            self.assertEqual(self.sync(), "current")
            self.assertEqual(git(self.checkout, "rev-parse", "origin/main"), before)
        self.assertEqual(self.sync(), "current")
        self.assertEqual(git(self.checkout, "rev-parse", "origin/main"), git(self.origin, "rev-parse", "main"))
        self.assertEqual(git(self.checkout, "show", ":draft.md"), "private draft")
        self.assertEqual(draft.read_text(), "newer draft")

    def test_dirty_files_are_preserved_and_retry_recovers(self):
        self.publish()
        task = self.checkout / "task.md"
        task.write_text("human draft\n")
        self.assertEqual(self.sync(), "dirty")
        self.assertEqual(task.read_text(), "human draft\n")
        task.write_text("queued\n")
        self.assertEqual(self.sync(), "current")
        self.assertFalse(task.exists())

    def test_each_writer_lock_blocks_then_retries(self):
        self.publish()
        for path in (self.lock, self.checkout / ".projengine.lock"):
            with path.open("w") as stream:
                fcntl.flock(stream, fcntl.LOCK_EX)
                self.assertEqual(self.sync(), "busy")
                self.assertTrue((self.checkout / "task.md").exists())
        self.assertEqual(self.sync(), "current")

    def test_existing_queue_lock_is_respected(self):
        self.publish()
        queue = self.root / "existing-queue.lock"
        with queue.open("w") as stream:
            fcntl.flock(stream, fcntl.LOCK_EX)
            self.assertEqual(syncer.sync(self.checkout, self.origin, self.lock, queue_lock=queue), "busy")
            self.assertTrue((self.checkout / "task.md").exists())
        self.assertEqual(syncer.sync(self.checkout, self.origin, self.lock, queue_lock=queue), "current")
        self.assertFalse((self.checkout / ".projengine.lock").exists())

    def test_unexpected_branch_and_divergence_are_preserved(self):
        self.publish()
        git(self.checkout, "checkout", "-q", "-b", "editing")
        self.assertEqual(self.sync(), "branch")
        git(self.checkout, "checkout", "-q", "main")
        for key, value in [("user.name", "Test fixture"), ("user.email", "fixture@example.invalid"), ("commit.gpgsign", "false")]:
            git(self.checkout, "config", key, value)
        (self.checkout / "local.md").write_text("local work\n")
        git(self.checkout, "add", "local.md")
        git(self.checkout, "commit", "-q", "-m", "Local fixture")
        before = git(self.checkout, "rev-parse", "HEAD")
        self.assertEqual(self.sync(), "diverged")
        self.assertEqual(git(self.checkout, "rev-parse", "HEAD"), before)

    def test_main_hook_only_notifies_and_status_is_private(self):
        home = self.root / "home"
        state = home / ".local/state/projengine"
        state.mkdir(parents=True)
        hook = ROOT / "deploy/post-receive"
        env = {**os.environ, "HOME": str(home)}
        git(self.origin, "config", "projengine.notifyFile", str(state / "sync-request"))
        git(self.origin, "config", "projengine.branch", "main")
        subprocess.run(["sh", str(hook)], input="old new refs/heads/topic\n", text=True, env=env, cwd=self.origin, check=True)
        self.assertFalse((state / "sync-request").exists())
        subprocess.run(["sh", str(hook)], input="old new refs/heads/main\n", text=True, env=env, cwd=self.origin, check=True)
        self.assertEqual((state / "sync-request").read_text(), "new\n")
        status = state / "sync-status.json"
        syncer.save_status(status, "current")
        self.assertEqual(json.loads(status.read_text())["state"], "current")
        self.assertEqual(status.stat().st_mode & 0o777, 0o600)

    def test_push_during_sync_remains_queued(self):
        request, status = self.root / "request", self.root / "status.json"
        request.write_text("first push\n")
        def next_push(*args):
            self.assertFalse(request.exists())
            request.write_text("new push while syncing\n")
            return "current"
        with patch.object(syncer, "sync", side_effect=next_push):
            syncer.run_once(self.checkout, self.origin, self.lock, status, request)
        self.assertEqual(request.read_text(), "new push while syncing\n")
        syncer.run_once(self.checkout, self.origin, self.lock, status, request)
        self.assertFalse(request.exists())

    def test_custom_branch_and_portable_configuration(self):
        git(self.writer, "branch", "-m", "trunk")
        git(self.writer, "push", "origin", "trunk")
        git(self.checkout, "branch", "-m", "trunk")
        (self.writer / "task.md").unlink()
        self.commit("Remove fixture on trunk")
        git(self.writer, "push", "origin", "trunk")
        self.assertEqual(syncer.sync(self.checkout, self.origin, self.lock, "trunk"), "current")
        self.assertFalse((self.checkout / "task.md").exists())
        units, state = self.root / "user units", self.root / "private state"
        queue = self.root / "existing-queue.lock"
        queue.touch()
        command = ["python3", str(ROOT / "deploy/configure-sync.py"), "--checkout", str(self.checkout),
            "--origin", str(self.origin), "--branch", "trunk", "--unit-dir", str(units), "--state-dir", str(state), "--queue-lock", str(queue)]
        subprocess.run(command, check=True, capture_output=True)
        self.assertEqual(git(self.origin, "config", "projengine.branch"), "trunk")
        self.assertIn('"trunk"', (units / "projengine-sync.service").read_text())
        self.assertIn('"--queue-lock" "' + str(queue) + '"', (units / "projengine-sync.service").read_text())
        self.assertIn('PathExists=' + str(state / "sync-request"), (units / "projengine-sync.path").read_text())
        hook = self.origin / "hooks/post-receive"
        hook.write_text("#!/bin/sh\n# custom hook\n")
        result = subprocess.run(command, capture_output=True)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("custom hook", hook.read_text())


if __name__ == "__main__":
    unittest.main()
