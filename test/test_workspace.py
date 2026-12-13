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
            subprocess.run(["python3", str(workspace / "tools/tasks.py"), "check"], check=True, capture_output=True)

    def test_demo_is_explicit_and_valid(self):
        with tempfile.TemporaryDirectory() as directory:
            workspace = Path(directory) / "workspace"
            starter.create(workspace, demo=True)
            self.assertEqual(len(list((workspace / "tasks").rglob("*.md"))), 6)
            subprocess.run(["python3", str(workspace / "tools/tasks.py"), "check"], check=True, capture_output=True)


if __name__ == "__main__":
    unittest.main()
