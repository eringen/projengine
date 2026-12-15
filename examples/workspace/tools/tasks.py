#!/usr/bin/env python3
"""Local Markdown task queue. Python 3 standard library; no network operations."""

import argparse
from contextlib import contextmanager
from datetime import date
import fcntl
import json
from pathlib import Path
import re
import secrets
import sys
import time

ROOT = Path(__file__).resolve().parent.parent
STATES = ("inbox", "ready", "active", "done")
FIELDS = ("id", "title", "area", "system", "owner", "created", "updated")
LISTS = ("blocked_by", "tags")
OPTIONAL = ("priority", "mode", "parent", *LISTS, "blocked_reason", "unblock_owner", "unblock_action", "blocked_since")
SECTIONS = ("Outcome", "Context", "Scope", "Approach", "Completion checks", "Handoff", "Result", "Evidence")
SLUG = re.compile(r"[a-z0-9]+(?:-[a-z0-9]+)*\Z")
BASE36 = "0123456789abcdefghijklmnopqrstuvwxyz"


def to_base36(value):
    if value == 0:
        return "0"
    digits = []
    while value:
        value, rem = divmod(value, 36)
        digits.append(BASE36[rem])
    return "".join(reversed(digits))


def generate_task_id():
    ts = to_base36(int(time.time() * 1000))
    rs = to_base36(secrets.randbelow(36**6)).rjust(6, "0")
    return f"tsk-{ts}{rs}"


def read_task(path):
    text = path.read_text(encoding="utf-8")
    parts = text.split("---\n", 2)
    if len(parts) != 3 or parts[0]:
        raise ValueError(f"{path.name}: missing frontmatter")
    meta = {}
    for line in parts[1].splitlines():
        key, sep, value = line.partition(":")
        if not sep or key in meta or key not in FIELDS + OPTIONAL:
            raise ValueError(f"{path.name}: invalid or duplicate field {key!r}")
        # JSON-quoted strings are a small, unambiguous subset of YAML scalars.
        meta[key] = json.loads(value.strip())
        if key in LISTS:
            items = meta[key]
            if (not isinstance(items, list) or any(not isinstance(v, str) or not SLUG.fullmatch(v)
                                                   for v in items) or len(items) != len(set(items))):
                raise ValueError(f"{path.name}: {key} requires unique lowercase slugs")
        elif not isinstance(meta[key], str):
            raise ValueError(f"{path.name}: {key} must be a quoted string")
    if not set(FIELDS).issubset(meta):
        raise ValueError(f"{path.name}: frontmatter must contain {', '.join(FIELDS)}")
    validate_metadata(meta)
    return meta, parts[2]


def validate_metadata(meta):
    if meta.get("priority", "") not in ("", "low", "normal", "high", "urgent"):
        raise ValueError("Invalid priority")
    if meta.get("mode", "") not in ("", "execute", "plan", "research"):
        raise ValueError("Invalid mode")
    if meta.get("parent") and not SLUG.fullmatch(meta["parent"]):
        raise ValueError("Invalid parent ID")
    if any(meta.get(k) for k in ("blocked_reason", "unblock_owner", "unblock_action", "blocked_since")):
        action = meta.get("unblock_action", "")
        if (not re.fullmatch(r"[a-z0-9][a-z0-9._-]{0,63}", meta.get("unblock_owner", ""))
                or not action.strip() or len(action) > 2000):
            raise ValueError("Manual waits require an account and a next action of up to 2000 characters")
        if meta.get("blocked_since"):
            if date.fromisoformat(meta["blocked_since"]).isoformat() != meta["blocked_since"]:
                raise ValueError("Invalid wait date")


def check_links(records):
    by_id = {m["id"]: m for _, m, _ in records}
    if len(by_id) != len(records):
        raise ValueError("Duplicate task ID")
    for field in ("parent", "blocked_by"):
        # Remove leaves iteratively so long chains never exhaust the Python stack.
        inbound = {key: 0 for key in by_id}
        edges = {}
        for key, m in by_id.items():
            targets = m.get(field, [])
            if field == "parent":
                targets = [targets] if targets else []
            edges[key] = targets
            for target in targets:
                if target not in by_id or by_id[target]["system"] != m["system"]:
                    raise ValueError("dependency target not found in project " + m["system"])
                inbound[target] += 1
        free = [key for key, count in inbound.items() if not count]
        while free:
            for target in edges[free.pop()]:
                inbound[target] -= 1
                if not inbound[target]:
                    free.append(target)
        if any(inbound.values()):
            raise ValueError("Task links cannot refer to themselves or form a cycle")


def set_metadata(args, records, source, meta, body):
    previous = meta.copy()
    for field in OPTIONAL:
        value = getattr(args, field)
        if value is None:
            continue
        value = value.strip()
        if field in LISTS:
            value = [v.strip() for v in value.split(",") if v.strip()]
            if any(not SLUG.fullmatch(v) for v in value) or len(value) != len(set(value)):
                raise ValueError(f"{field} requires unique lowercase slugs")
        if value:
            meta[field] = value
        else:
            meta.pop(field, None)
    validate_metadata(meta)
    validate(source, meta, body)
    check_links(records)
    if meta != previous:
        meta["updated"] = max(date.today().isoformat(), meta["created"])
        write_task(source, meta, body)
    print(source.relative_to(ROOT))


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
    if state == "done" and meta.get("unblock_owner"):
        raise ValueError("Clear the manual wait before closing")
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
    # Keep untouched JSON spelling, line endings, comments and optional fields.
    eol, previous = "\n", {}
    if path.exists():
        raw = path.read_bytes().decode("utf-8")
        if raw.startswith("---\r\n"):
            eol = "\r\n"
        for line in raw.split("---" + eol, 2)[1].splitlines():
            previous[line.partition(":")[0]] = line
    lines = []
    for key in dict.fromkeys((*previous, *FIELDS, *OPTIONAL)):
        if key not in meta:
            continue
        old = previous.get(key)
        if old and json.loads(old.partition(":")[2]) == meta[key]:
            lines.append(old)
        else:
            lines.append(f"{key}: {json.dumps(meta[key], ensure_ascii=False)}")
    text = eol.join(["---", *lines, "---", body.replace("\n", eol)])
    path.parent.mkdir(parents=True, exist_ok=True)
    temporary = path.with_suffix(".tmp")
    temporary.write_bytes(text.encode("utf-8"))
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
    check_links(records)
    print(f"OK: {len(records)} tasks; IDs, ownership, sections, and evidence fields are valid.")
    print("This structural check does not prove that completion evidence is true or sufficient.")


def template_body(name, variables):
    if not SLUG.fullmatch(name):
        raise ValueError("Use a lowercase template slug.")
    path = ROOT / "templates" / "tasks" / (name + ".md")
    if any(p.is_symlink() for p in (path.parent.parent, path.parent, path)) or not path.is_file():
        raise ValueError("Task template unavailable")
    if path.stat().st_size > 65536:
        raise ValueError("Task template exceeds 64 KiB")
    values = {"date": date.today().isoformat()}
    for item in variables:
        key, sep, value = item.partition("=")
        if not sep or not re.fullmatch("[A-Za-z][A-Za-z0-9_]*", key) or key in values or not value.strip() or len(value) > 200 or len(value.splitlines()) != 1 or value != value.rstrip("\r\n"):
            raise ValueError("Supply each named --var key=value once, on one line.")
        values[key] = value

    def expand(match):
        key = match.group(1)
        if key not in values:
            raise ValueError(f"Missing --var {key}=value")
        return values[key]

    source = path.read_text(encoding="utf-8")
    body = "\n" + "\n\n".join("## " + key + "\n\n" + section(source, key) for key in SECTIONS)
    return re.sub(r"\{\{([A-Za-z][A-Za-z0-9_]*)\}\}", expand, body) + "\n"


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    sub = parser.add_subparsers(dest="command", required=True)
    sub.add_parser("status", help="Show the queue without changing files")
    sub.add_parser("check", help="Validate task structure and active ownership")
    new = sub.add_parser("new", help="Capture a task in inbox")
    new.add_argument("--template")
    new.add_argument("--var", action="append", default=[])
    new.add_argument("id", nargs="?", default="")
    for key in ("title", "area", "system"):
        new.add_argument("--" + key, required=True)
    move = sub.add_parser("move", help="Move a task between states")
    move.add_argument("id")
    move.add_argument("state", choices=STATES)
    move.add_argument("--owner", default="")
    edit = sub.add_parser("set", help="Update optional metadata. Use empty values to remove fields.")
    edit.add_argument("id")
    for field in OPTIONAL:
        edit.add_argument("--" + field.replace("_", "-"), help="Comma-separated IDs or tags" if field in LISTS else None)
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
        records = tasks()
        if args.command == "new":
            task_id = args.id
            if not task_id:
                existing = {m["id"] for _, m, _ in records}
                for _ in range(8):
                    candidate = generate_task_id()
                    if candidate not in existing:
                        task_id = candidate
                        break
                if not task_id:
                    raise ValueError("Could not allocate a unique task ID.")
            if not SLUG.fullmatch(task_id):
                raise ValueError("Use a lowercase task ID with letters, digits, and hyphens.")
            if any(m["id"] == task_id for _, m, _ in records):
                raise ValueError(f"Task already exists: {task_id}")
            meta = {"id": task_id, "title": args.title, "area": args.area,
                    "system": args.system, "owner": "", "created": date.today().isoformat(),
                    "updated": date.today().isoformat()}
            if args.template:
                body = template_body(args.template, args.var)
            else:
                if args.var:
                    raise ValueError("--var requires --template")
                template = (ROOT / "templates" / "task.md").read_text(encoding="utf-8")
                body = template.split("---\n", 2)[2]
            path = ROOT / "tasks" / "inbox" / f"{task_id}.md"
            validate(path, meta, body)
            write_task(path, meta, body)
            print(path.relative_to(ROOT))
            return
        if not SLUG.fullmatch(args.id):
            raise ValueError("Use a lowercase task ID with letters, digits, and hyphens.")
        matches = [(p, m, b) for p, m, b in records if m["id"] == args.id]
        if len(matches) != 1:
            raise ValueError(f"Expected one task named {args.id}; found {len(matches)}")
        source, meta, body = matches[0]
        if args.command == "set":
            set_metadata(args, records, source, meta, body)
            return
        check_links(records)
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
            if meta.get("unblock_owner"):
                raise ValueError("Clear the manual wait before claiming")
            states = {m["id"]: p.parent.name for p, m, _ in records}
            for target_id in meta.get("blocked_by", []):
                if states[target_id] != "done":
                    raise ValueError(f"Complete prerequisite {target_id} first")
            if not args.owner.strip():
                raise ValueError("Supply --owner when claiming a task")
            conflicts = [m["id"] + " owned by " + m["owner"] for p, m, _ in records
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
        message = str(exc)
        code, boundary, who, step = ("invalid_input", "validation", "editor",
                                     "Correct the indicated fields and retry.")
        if "is claimed by" in message:
            code, boundary, who, step = ("project_busy", "one active task per project",
                                         "claim owner", "Finish or release the active task.")
        elif "Owned by" in message:
            code, boundary, who, step = ("forbidden", "claim ownership", "claim owner",
                                         "Coordinate a handoff with the current owner.")
        elif "prerequisite" in message or "manual wait" in message:
            code, boundary, who, step = ("blocked", "prerequisites", "project editor",
                                         "Resolve the blockers before claiming.")
        elif isinstance(exc, OSError):
            code, boundary, who, step = ("storage", "checkout", "workspace operator",
                                         "Check checkout permissions and sync status.")
        print(json.dumps(dict(error=message, code=code, boundary=boundary,
                              whoCanAct=who, nextStep=step)), file=sys.stderr)
        sys.exit(1)
