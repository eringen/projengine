import importlib.util
from pathlib import Path
import subprocess
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[1]
spec = importlib.util.spec_from_file_location("init_workspace", ROOT / "scripts/init-workspace.py")
starter = importlib.util.module_from_spec(spec)
spec.loader.exec_module(starter)


class WorkspaceTest(unittest.TestCase):
    def test_clean_starter_and_missing_stage_creation(self):
        with tempfile.TemporaryDirectory() as directory:
            workspace = Path(directory) / "workspace"
            starter.create(workspace)
            self.assertFalse(list((workspace / "tasks").rglob("*.md")))
            self.assertTrue((workspace / "AGENTS.md").is_file())
            with self.assertRaises(ValueError):
                starter.create(workspace)
            # Git can remove an empty stage; creating a new task must recover.
            (workspace / "tasks/inbox/.gitkeep").unlink()
            (workspace / "tasks/inbox").rmdir()
            subprocess.run(["python3", str(workspace / "tools/tasks.py"), "new", "first-task",
                "--title", "First task", "--area", "docs", "--system", "demo"], check=True, capture_output=True)
            self.assertTrue((workspace / "tasks/inbox/first-task.md").exists())
            auto = subprocess.run(["python3", str(workspace / "tools/tasks.py"), "new",
                "--title", "Auto ID task", "--area", "code", "--system", "demo"], check=True, capture_output=True, text=True)
            auto_path = auto.stdout.strip()
            self.assertRegex(auto_path, r"^tasks/inbox/tsk-[a-z0-9]+\.md$")
            self.assertTrue((workspace / auto_path).exists())
            subprocess.run(["python3", str(workspace / "tools/tasks.py"), "check"], check=True, capture_output=True)

    def test_named_templates(self):
        with tempfile.TemporaryDirectory() as directory:
            workspace = Path(directory) / "workspace"
            starter.create(workspace)
            cmd = ["python3", str(workspace / "tools/tasks.py"), "new", "release",
                   "--title", "Release", "--system", "demo", "--area", "code", "--template"]
            for name in ("../task", "release"):
                self.assertNotEqual(subprocess.run(cmd + [name], capture_output=True).returncode, 0)
            subprocess.run(cmd + ["release", "--var", "version=v2"], check=True, capture_output=True)
            body = (workspace / "tasks/inbox/release.md").read_text()
            self.assertIn("Release v2 on ", body)
            self.assertNotIn("{{", body)

    def test_admin_setup_preserves_private_credentials(self):
        with tempfile.TemporaryDirectory() as directory:
            config, state = Path(directory) / "config", Path(directory) / "state"
            command = ["python3", str(ROOT / "scripts/init-admin.py"), "--config-dir", str(config), "--state-dir", str(state)]
            first = subprocess.run(command, check=True, capture_output=True)
            password = (config / "admin-password").read_bytes()
            secret = (config / "session-secret").read_bytes()
            self.assertNotEqual(password, secret)
            self.assertNotIn(password.strip(), first.stdout)
            subprocess.run(command, check=True, capture_output=True)
            self.assertEqual((config / "admin-password").read_bytes(), password)
            self.assertEqual((config / "session-secret").stat().st_mode & 0o777, 0o600)
            self.assertEqual((state / "backups").stat().st_mode & 0o777, 0o700)
            (config / "admin-password").chmod(0o644)
            self.assertNotEqual(subprocess.run(command, capture_output=True).returncode, 0)

    def test_demo_is_explicit_and_valid(self):
        with tempfile.TemporaryDirectory() as directory:
            workspace = Path(directory) / "workspace"
            starter.create(workspace, demo=True)
            self.assertEqual(len(list((workspace / "tasks").rglob("*.md"))), 6)
            subprocess.run(["python3", str(workspace / "tools/tasks.py"), "check"], check=True, capture_output=True)


if __name__ == "__main__":
    unittest.main()
