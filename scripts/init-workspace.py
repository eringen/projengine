#!/usr/bin/env python3
"""Create a new Markdown workspace without touching an existing directory."""
import argparse
from pathlib import Path
import shutil


def create(destination, demo=False):
    source = Path(__file__).resolve().parents[1] / "examples/workspace"
    if destination.exists():
        raise ValueError("Destination already exists; choose a new directory")
    destination.mkdir(parents=True)
    for path in source.rglob("*"):
        relative = path.relative_to(source)
        if path.is_symlink() or not path.is_file() or path.name == ".projengine.lock" or "__pycache__" in relative.parts:
            continue
        if not demo and relative.parts[0] in {"tasks", "history", "handoffs", "systems"}:
            continue
        target = destination / relative
        target.parent.mkdir(parents=True, exist_ok=True)
        shutil.copyfile(path, target)
    for state in ("inbox", "ready", "active", "done"):
        folder = destination / "tasks" / state
        folder.mkdir(parents=True, exist_ok=True)
        (folder / ".gitkeep").touch()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("destination", type=Path)
    parser.add_argument("--demo", action="store_true", help="Include fictional sample tasks and records")
    args = parser.parse_args()
    try:
        create(args.destination, args.demo)
    except (OSError, ValueError) as exc:
        parser.exit(1, str(exc) + "\n")
    print(f"Created {args.destination}. Initialize Git there and review the guidance before using it.")


if __name__ == "__main__":
    main()
