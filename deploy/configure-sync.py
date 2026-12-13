#!/usr/bin/env python3
"""Prepare a local Git hook and portable systemd user units; do not start them."""
import argparse
import os
from pathlib import Path
import shutil
import subprocess
import sys

HERE = Path(__file__).resolve().parent


def git(repo, *args):
    return subprocess.check_output(["git", "-C", str(repo), *args], text=True, stderr=subprocess.PIPE).strip()


def quote(value):
    value = str(value)
    if any(c in value for c in "\n\r\0"):
        raise ValueError("Paths must not contain line breaks or NUL")
    return '"' + value.replace("\\", "\\\\").replace('"', '\\"').replace("%", "%%").replace("$", "$$") + '"'


def configure(checkout, origin, state, lock, units, branch="main", queue_lock=None):
    for path in (checkout, origin, state, lock, units, HERE):
        quote(path)
    if queue_lock is not None:
        quote(queue_lock)
        if queue_lock == lock or queue_lock.is_symlink() or not queue_lock.is_file():
            raise ValueError("Queue lock must be an existing regular file distinct from the workspace lock")
    git(origin, "check-ref-format", "--branch", branch)
    if git(origin, "rev-parse", "--is-bare-repository") != "true":
        raise ValueError("Origin must be a local bare Git repository")
    if Path(git(checkout, "rev-parse", "--show-toplevel")).resolve() != checkout:
        raise ValueError("Checkout must be a Git repository root")
    if Path(git(checkout, "remote", "get-url", "origin")).resolve() != origin:
        raise ValueError("Checkout origin must point to the supplied local bare repository")
    if any(path.is_relative_to(repo) for path in (state, lock, units) for repo in (checkout, origin)):
        raise ValueError("State, lock, and units must be outside the Git repositories")
    hook = origin / "hooks/post-receive"
    body = (HERE / "post-receive").read_bytes()
    if hook.is_symlink() or hook.exists() and hook.read_bytes() != body:
        raise ValueError("Existing post-receive hook was preserved; integrate it manually")
    state.mkdir(parents=True, exist_ok=True, mode=0o700)
    state.chmod(0o700)
    lock.parent.mkdir(parents=True, exist_ok=True, mode=0o700)
    fd = os.open(lock, os.O_CREAT | os.O_RDWR | os.O_NOFOLLOW, 0o600)
    os.close(fd)
    units.mkdir(parents=True, exist_ok=True)
    request, status = state / "sync-request", state / "sync-status.json"
    request.touch(mode=0o600)
    request.chmod(0o600)
    hook.write_bytes(body)
    hook.chmod(0o755)
    git(origin, "config", "projengine.notifyFile", str(request))
    git(origin, "config", "projengine.branch", branch)
    command = [sys.executable, HERE / "sync-workspace.py", "--checkout", checkout,
        "--origin", origin, "--lock", lock, "--status", status, "--request", request, "--branch", branch]
    if queue_lock is not None:
        command += ["--queue-lock", queue_lock]
    git_bin = Path(shutil.which("git")).parent
    service = f'''[Unit]
Description=Sync published Markdown workspace changes

[Service]
Type=oneshot
ExecStart={" ".join(quote(part) for part in command)}
Environment={quote("PATH=" + str(git_bin) + ":/usr/local/bin:/usr/bin:/bin")}
TimeoutStartSec=45
NoNewPrivileges=yes
PrivateTmp=yes
PrivateDevices=yes
ProtectSystem=strict
ProtectHome=read-only
ReadWritePaths={quote(checkout)} {quote(state)} {quote(lock)}{(" " + quote(queue_lock)) if queue_lock is not None else ""}
RestrictSUIDSGID=yes
LockPersonality=yes
RestrictAddressFamilies=AF_UNIX
CapabilityBoundingSet=
UMask=0077
MemoryMax=128M
CPUQuota=25%
'''
    path_unit = f'''[Unit]
Description=Wake ProjEngine sync after a Git push

[Path]
PathExists={str(request).replace("%", "%%")}
Unit=projengine-sync.service

[Install]
WantedBy=default.target
'''
    timer = '''[Unit]
Description=Retry delayed ProjEngine sync

[Timer]
OnBootSec=3s
OnUnitInactiveSec=5s
AccuracySec=1s
Unit=projengine-sync.service

[Install]
WantedBy=timers.target
'''
    for name, content in {"projengine-sync.service": service, "projengine-sync.path": path_unit, "projengine-sync.timer": timer}.items():
        (units / name).write_text(content)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--checkout", type=Path, required=True)
    parser.add_argument("--origin", type=Path, required=True)
    parser.add_argument("--branch", default="main")
    parser.add_argument("--state-dir", type=Path, default=Path.home() / ".local/state/projengine")
    parser.add_argument("--lock", type=Path)
    parser.add_argument("--unit-dir", type=Path, default=Path.home() / ".config/systemd/user")
    parser.add_argument("--queue-lock", type=Path)
    args = parser.parse_args()
    lock = args.lock or args.state_dir / "workspace.lock"
    try:
        configure(args.checkout.resolve(), args.origin.resolve(), args.state_dir.resolve(), lock.resolve(), args.unit_dir.resolve(), args.branch, args.queue_lock.resolve() if args.queue_lock else None)
    except (OSError, ValueError, subprocess.CalledProcessError):
        parser.exit(1, "Configuration refused. Check repository paths, local origin, branch, and existing hooks; no existing hook is replaced.\n")
    print(f"Prepared hook and units in {args.unit_dir}. Review them, then run:")
    print("systemctl --user daemon-reload")
    print("systemctl --user enable --now projengine-sync.path projengine-sync.timer")


if __name__ == "__main__":
    main()
