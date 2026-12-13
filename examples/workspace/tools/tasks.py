#!/usr/bin/env python3
"""Local Markdown task queue. Python 3 standard library; no network operations."""

import argparse
from contextlib import contextmanager
from datetime import date
import fcntl
import json
from pathlib import Path
import re
import sys

ROOT = Path(__file__).resolve().parent.parent
STATES = ("inbox", "ready", "active", "done")
FIELDS = ("id", "title", "area", "system", "owner", "created", "updated")
SECTIONS = ("Outcome", "Context", "Scope", "Approach", "Completion checks", "Handoff", "Result", "Evidence")
SLUG = re.compile(r"[a-z0-9]+(?:-[a-z0-9]+)*\Z")


def read_task(path):
    text = path.read_text(encoding="utf-8")
    parts = text.split("---\n", 2)
    if len(parts) != 3 or parts[0]:
        raise ValueError(f"{path.name}: missing frontmatter")
    meta = {}
    for line in parts[1].splitlines():
        key, sep, value = line.partition(":")
        if not sep or key in meta or key not in FIELDS:
            raise ValueError(f"{path.name}: invalid or duplicate field {key!r}")
        # JSON-quoted strings are a small, unambiguous subset of YAML scalars.
        meta[key] = json.loads(value.strip())
        if not isinstance(meta[key], str):
            raise ValueError(f"{path.name}: {key} must be a quoted string")
    if set(meta) != set(FIELDS):
        raise ValueError(f"{path.name}: frontmatter must contain {', '.join(FIELDS)}")
    return meta, parts[2]


def section(body, name):
    match = re.search(r"^## " + re.escape(name) + r"\s*\n(.*?)(?=^## |\Z)", body, re.M | re.S)
    return re.sub(r"<!--.*?-->", "", match.group(1), flags=re.S).strip() if match else ""


def tasks():
    return [(path, *read_task(path)) for state in STATES
            for path in sorted((ROOT / "tasks" / state).glob("*.md"))]


def validate(path, meta, body, state=None):
    state = state or path.parent.name
    if not SLUG.fullmatch(meta["id"]) or path.stem != meta["id"]:
        raise ValueError(f"{path.name}: ID must match its safe lowercase filename")
    for key in ("title", "area", "system"):
        if not meta[key].strip():
            raise ValueError(f"{path.name}: {key} is required")
    for key in ("created", "updated"):
        date.fromisoformat(meta[key])
    if meta["updated"] < meta["created"]:
        raise ValueError(f"{path.name}: updated precedes created")
    for name in SECTIONS:
        if not re.search(r"^## " + re.escape(name) + r"\s*$", body, re.M):
            raise ValueError(f"{path.name}: missing {name} section")
    if state in ("ready", "active", "done"):
        for name in ("Outcome", "Approach", "Completion checks"):
            if not section(body, name):
                raise ValueError(f"{path.name}: fill {name} before moving to {state}")
    if state == "active" and not meta["owner"].strip():
        raise ValueError(f"{path.name}: active tasks need an owner")
    if state == "done":
        for name in ("Result", "Evidence"):
            if not section(body, name):
                raise ValueError(f"{path.name}: fill {name} before closing")


@contextmanager
def queue_lock():
    with (ROOT / ".projengine.lock").open("a") as handle:
        try:
            fcntl.flock(handle, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            raise ValueError("Another process is updating this checkout's queue; retry shortly.")
        try:
            yield
        finally:
            fcntl.flock(handle, fcntl.LOCK_UN)


def write_task(path, meta, body):
    text = "---\n" + "".join(f"{k}: {json.dumps(meta[k], ensure_ascii=False)}\n" for k in FIELDS)
    path.parent.mkdir(parents=True, exist_ok=True)
    temporary = path.with_suffix(".tmp")
    temporary.write_text(text + "---\n" + body, encoding="utf-8")
    temporary.replace(path)


def check():
    seen, claimed = set(), {}
    records = tasks()
    for path, meta, body in records:
        validate(path, meta, body)
        if meta["id"] in seen:
            raise ValueError(f"Duplicate task ID: {meta['id']}")
        seen.add(meta["id"])
        if path.parent.name == "active":
            if meta["system"] in claimed:
                raise ValueError(f"Active scope conflict: {meta['system']}")
            claimed[meta["system"]] = meta["id"]
    print(f"OK: {len(records)} tasks; IDs, ownership, sections, and evidence fields are valid.")
    print("This structural check does not prove that completion evidence is true or sufficient.")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    sub = parser.add_subparsers(dest="command", required=True)
    sub.add_parser("status", help="Show the queue without changing files")
    sub.add_parser("check", help="Validate task structure and active ownership")
    new = sub.add_parser("new", help="Capture a task in inbox")
    new.add_argument("id")
    for key in ("title", "area", "system"):
        new.add_argument("--" + key, required=True)
    move = sub.add_parser("move", help="Move a task between states")
    move.add_argument("id")
    move.add_argument("state", choices=STATES)
    move.add_argument("--owner", default="")
    args = parser.parse_args()
    if args.command == "status":
        records = tasks()
        for state in STATES:
            group = [(p, m) for p, m, _ in records if p.parent.name == state]
            print(f"{state.upper()} ({len(group)})")
            for path, meta in group:
                owner = f"; owner={meta['owner']}" if meta["owner"] else ""
                print(f"  {meta['id']} — {meta['title']} [{meta['system']}{owner}]")
        return
    with queue_lock():
        if args.command == "check":
            check()
            return
        if not SLUG.fullmatch(args.id):
            raise ValueError("Use a lowercase task ID with letters, digits, and hyphens.")
        records = tasks()
        matches = [(p, m, b) for p, m, b in records if m["id"] == args.id]
        if args.command == "new":
            if matches:
                raise ValueError(f"Task already exists: {args.id}")
            meta = {"id": args.id, "title": args.title, "area": args.area,
                    "system": args.system, "owner": "", "created": date.today().isoformat(),
                    "updated": date.today().isoformat()}
            template = (ROOT / "templates" / "task.md").read_text(encoding="utf-8")
            body = template.split("---\n", 2)[2]
            path = ROOT / "tasks" / "inbox" / f"{args.id}.md"
            validate(path, meta, body)
            write_task(path, meta, body)
            print(path.relative_to(ROOT))
            return
        if len(matches) != 1:
            raise ValueError(f"Expected one task named {args.id}; found {len(matches)}")
        source, meta, body = matches[0]
        current = source.parent.name
        if current == args.state:
            raise ValueError(f"{args.id} is already {args.state}")
        allowed = {"inbox": {"ready"}, "ready": {"inbox", "active"},
                   "active": {"inbox", "ready", "done"}, "done": {"inbox"}}
        if args.state not in allowed[current]:
            raise ValueError(f"Invalid transition {current} -> {args.state}")
        if current == "active" and args.owner != meta["owner"]:
            raise ValueError(f"Owned by {meta['owner']}; coordinate handoff and supply that --owner.")
        if args.state == "active":
            if not args.owner.strip():
                raise ValueError("Supply --owner when claiming a task")
            conflicts = [m["id"] for p, m, _ in records
                         if p.parent.name == "active" and m["system"] == meta["system"]]
            if conflicts:
                raise ValueError(f"System {meta['system']} is claimed by {', '.join(conflicts)}")
            meta["owner"] = args.owner
        elif args.state != "done":
            meta["owner"] = ""
        meta["updated"] = date.today().isoformat()
        target = ROOT / "tasks" / args.state / source.name
        if target.exists():
            raise ValueError(f"Destination already exists: {target}")
        validate(target, meta, body)
        # Persist ownership before moving into active; never create duplicate IDs.
        write_task(source, meta, body)
        target.parent.mkdir(parents=True, exist_ok=True)
        source.rename(target)
        print(target.relative_to(ROOT))


if __name__ == "__main__":
    try:
        main()
    except (ValueError, OSError) as exc:
        print(f"Error: {exc}", file=sys.stderr)
        sys.exit(1)
