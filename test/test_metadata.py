"""Run the same fictional queue through a workspace helper in a temporary tree."""
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import unittest

STARTER = Path(__file__).resolve().parents[1] / "examples/workspace"


class MetadataTest(unittest.TestCase):
    def test_task_metadata_and_claims(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            shutil.copytree(STARTER / "tasks", root / "tasks")
            helper = root / "tools/tasks.py"
            helper.parent.mkdir()
            shutil.copyfile(os.getenv("TASK_HELPER", STARTER / "tools/tasks.py"), helper)

            def run(*args, fail=False):
                result = subprocess.run([sys.executable, str(helper), *args], capture_output=True, text=True)
                self.assertEqual(result.returncode, int(fail), result.stderr)

            guide, search = "onboarding-guide", "search-shortcuts"
            file = root / "tasks/active/onboarding-guide.md"
            run("set", guide, "--priority", "high", "--blocked-by", search, "--tags", "docs,web")
            run("set", guide, "--priority", "invalid", fail=True)
            run("set", search, "--blocked-by", guide, fail=True)
            run("set", search, "--parent", "missing", fail=True)
            file.write_bytes(file.read_bytes().replace(b'["docs", "web"]', b'[ "docs", "web" ]').replace(b'\n', b'\r\n'))
            before = file.read_bytes()
            run("set", guide, "--tags", "docs,web")
            self.assertEqual(file.read_bytes(), before)
            run("move", guide, "ready", "--owner", "alex")
            ready = root / "tasks/ready/onboarding-guide.md"
            self.assertIn(b'tags: [ "docs", "web" ]\r\n', ready.read_bytes())
            run("move", guide, "active", "--owner", "alex", fail=True)
            run("set", guide, "--blocked-by", "", "--unblock-owner", "alex", "--unblock-action", "Review")
            run("move", guide, "active", "--owner", "alex", fail=True)
            run("set", guide, "--unblock-owner", "", "--unblock-action", "", "--tags", "")
            self.assertNotIn("tags:", ready.read_text())
            run("move", guide, "active", "--owner", "alex")
            self.assertIn('priority: "high"', file.read_text())
            run("check")
