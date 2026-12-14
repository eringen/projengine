#!/usr/bin/env python3
"""Fast-forward the configured Markdown workspace checkout; never run hooks or discard edits."""
import argparse
from contextlib import ExitStack, contextmanager
from datetime import datetime, timezone
import fcntl
import json
import os
from pathlib import Path
import subprocess
import tempfile


def git(repo, *args, check=True):
    env = {**os.environ, "GIT_TERMINAL_PROMPT": "0", "GIT_OPTIONAL_LOCKS": "0"}
    return subprocess.run(
        ["git", "-c", "core.hooksPath=/dev/null", "-c", "maintenance.auto=false",
         "-C", str(repo), *args], env=env, text=True, stdout=subprocess.PIPE,
        stderr=subprocess.PIPE, timeout=10, check=check)


@contextmanager
def lock(path):
    fd = os.open(path, os.O_CREAT | os.O_RDWR | os.O_NOFOLLOW, 0o600)
    try:
        fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
        yield
    finally:
        os.close(fd)


def sync(checkout, origin, workspace_lock, branch="main", queue_lock=None):
    git(origin, "check-ref-format", "--branch", branch)
    if git(origin, "rev-parse", "--is-bare-repository").stdout.strip() != "true":
        return "error"
    if Path(git(checkout, "rev-parse", "--show-toplevel").stdout.strip()).resolve() != checkout:
        return "error"
    if Path(git(checkout, "remote", "get-url", "origin").stdout.strip()).resolve() != origin:
        return "error"
    # A writer holding the lock need not show a pending update when main matches.
    current_branch = git(checkout, "symbolic-ref", "--quiet", "--short", "HEAD", check=False).stdout.strip()
    remote = git(origin, "rev-parse", "--verify", f"refs/heads/{branch}^{{commit}}").stdout.strip()
    remote_ref = f"refs/remotes/origin/{branch}"
    matches = current_branch == branch and git(checkout, "rev-parse", "HEAD").stdout.strip() == remote
    if matches and git(checkout, "rev-parse", "--verify", remote_ref, check=False).stdout.strip() == remote:
        return "current"
    with ExitStack() as locks:
        try:
            locks.enter_context(lock(workspace_lock))
            locks.enter_context(lock(queue_lock or checkout / ".projengine.lock"))
        except BlockingIOError:
            return "current" if matches else "busy"
        if git(checkout, "symbolic-ref", "--quiet", "--short", "HEAD", check=False).stdout.strip() != branch:
            return "branch"
        remote = git(origin, "rev-parse", "--verify", f"refs/heads/{branch}^{{commit}}").stdout.strip()
        local = git(checkout, "rev-parse", "HEAD").stdout.strip()
        # A web push targets the bare path directly. HEAD may already match
        # while origin/<branch> still points at the pre-save commit.
        if local != remote and git(checkout, "status", "--porcelain", "--untracked-files=all").stdout.strip():
            return "dirty"
        git(checkout, "fetch", "--no-tags", "--no-recurse-submodules", "--no-write-fetch-head",
            str(origin), f"refs/heads/{branch}:{remote_ref}")
        if local == remote:
            # Only the tracking ref needed an update. A concurrent new push
            # can be reconciled on the next pass after checking for drafts.
            return "current"
        # Local commits may already contain all published work. Never rewind them.
        if git(checkout, "merge-base", "--is-ancestor", remote_ref, "HEAD", check=False).returncode == 0:
            return "current"
        if git(checkout, "merge-base", "--is-ancestor", "HEAD", remote_ref, check=False).returncode != 0:
            return "diverged"
        git(checkout, "merge", "--ff-only", "--no-edit", "--no-stat", remote_ref)
        return "current"


def save_status(path, state):
    payload = {"state": state, "checkedAt": datetime.now(timezone.utc).isoformat()}
    # Parent directories are provisioned at install time, outside both repos.
    fd, name = tempfile.mkstemp(prefix=".sync-", dir=path.parent)
    try:
        with os.fdopen(fd, "w") as stream:
            json.dump(payload, stream)
            stream.write("\n")
        os.replace(name, path)
    finally:
        if os.path.exists(name):
            os.unlink(name)


def run_once(checkout, origin, workspace_lock, status, request=None, branch="main", queue_lock=None):
    # Consume before reading Git. A push during this run leaves a new marker;
    # systemd PathExists sees it after exit and immediately starts another run.
    if request is not None:
        request.unlink(missing_ok=True)
    try:
        state = sync(checkout.resolve(), origin.resolve(), workspace_lock, branch, queue_lock)
    except (OSError, subprocess.SubprocessError):
        # Never copy Git output, file contents, or environment data to the board.
        state = "error"
    save_status(status, state)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--checkout", required=True, type=Path)
    parser.add_argument("--origin", required=True, type=Path)
    parser.add_argument("--lock", required=True, type=Path)
    parser.add_argument("--status", required=True, type=Path)
    parser.add_argument("--request", type=Path)
    parser.add_argument("--branch", default="main")
    parser.add_argument("--queue-lock", type=Path)
    args = parser.parse_args()
    run_once(args.checkout, args.origin, args.lock, args.status, args.request, args.branch, args.queue_lock)


if __name__ == "__main__":
    main()
