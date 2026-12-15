import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import unittest

STARTER = Path(__file__).resolve().parents[1] / "examples/workspace"


class DirectoryTest(unittest.TestCase):
    def test_preview_resolve_and_capture(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            for folder in ("tasks", "templates"):
                shutil.copytree(STARTER / folder, root / folder)
            helper = root / "tools/tasks.py"
            helper.parent.mkdir()
            shutil.copyfile(os.getenv("TASK_HELPER", STARTER / "tools/tasks.py"), helper)

            def run(*args, fail=False):
                result = subprocess.run([sys.executable, str(helper), *args],
                                        capture_output=True, text=True)
                self.assertEqual(result.returncode, int(fail), result.stderr)
                return result.stdout.strip()

            self.assertEqual(run("projects", "Docs Portal"), "docs-portal")
            run("projects", "unknown", fail=True)
            directory = {"version": 1, "projects": [
                {"id": "book-fair", "name": "Book Fair", "aliases": ["Festival"],
                 "systems": ["stalls", "stage"], "default": "stalls"}],
                "repositories": {"design": "stage"}}
            preview = root / "preview.json"
            preview.write_text(json.dumps(directory))
            config = root / "projengine.json"
            self.assertIn("Book Fair", run("projects", "--preview", str(preview)))
            self.assertFalse(config.exists())
            preview.rename(config)
            for name in ["Book Fair", "book-fair", "BOOK_FAIR", "festival", "stalls"]:
                self.assertEqual(run("projects", name), "stalls")
            self.assertEqual(run("projects", "--repo", "design"), "stage")
            self.assertEqual(run("projects", "stage"), "stage")
            run("projects", "stalls", "--repo", "design", fail=True)
            args = ("new", "flyers", "--title", "Print flyers", "--area", "docs")
            run(*args, "--system", "festival-extra", fail=True)
            run(*args, "--system", "Festival")
            self.assertIn('system: "stalls"', (root/"tasks/inbox/flyers.md").read_text())
            run("new", "garden", "--title", "Plant", "--area", "ops",
                "--system", "garden", "--new-project")
            self.assertIn("Review · garden", run("projects"))
            del directory["projects"][0]["default"]
            config.write_text(json.dumps(directory))
            run("projects", "Festival", fail=True)
            directory["projects"][0]["systems"].append("stage")
            config.write_text(json.dumps(directory))
            run("projects", fail=True)
            run("check", fail=True)
