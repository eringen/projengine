#!/usr/bin/env python3
"""Create private admin credentials without printing or replacing secrets."""
import argparse
import os
from pathlib import Path
import secrets


def provision(config, state):
    config.mkdir(parents=True, exist_ok=True, mode=0o700)
    config.chmod(0o700)
    for name in ("admin-password", "session-secret"):
        target = config / name
        try:
            fd = os.open(target, os.O_CREAT | os.O_EXCL | os.O_WRONLY, 0o600)
        except FileExistsError:
            if target.is_symlink() or not target.is_file() or target.stat().st_mode & 0o077:
                raise ValueError("Existing credential is not a private regular file")
        else:
            with os.fdopen(fd, "w") as stream:
                stream.write(secrets.token_urlsafe(48) + "\n")
                stream.flush()
                os.fsync(stream.fileno())
    backup = state / "backups"
    backup.mkdir(parents=True, exist_ok=True, mode=0o700)
    state.chmod(0o700)
    backup.chmod(0o700)
    fd = os.open(state / "workspace.lock", os.O_CREAT | os.O_RDWR | os.O_NOFOLLOW, 0o600)
    os.close(fd)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--config-dir", type=Path, default=Path.home() / ".config/projengine")
    parser.add_argument("--state-dir", type=Path, default=Path.home() / ".local/state/projengine")
    args = parser.parse_args()
    try:
        provision(args.config_dir, args.state_dir)
    except (OSError, ValueError) as exc:
        parser.exit(1, str(exc) + "\n")
    print("Admin credentials and backup storage are ready. Existing secrets were preserved.")


if __name__ == "__main__":
    main()
