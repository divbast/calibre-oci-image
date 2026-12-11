# SPDX-License-Identifier: GPL-3.0-only
# SPDX-FileCopyrightText: 2026 Aryan Ameri <github@aryan.ameri.coffee>

"""Import every top-level module of every distribution installed in the venv.

Run by the venv's own Python, with -I. For each *.dist-info/RECORD in the
site directories, the arguments' or else the venv's own, it lists the
top-level modules the distribution installs: a package directory, a .py
file or an extension module at the top of the tree. It imports each, and
prints a line for each that fails, naming the module, its distribution and
the error, then exits 1. --list prints the modules instead, and imports
none.
"""

import csv
import importlib
import importlib.machinery
import pathlib
import sys
import sysconfig

EXTENSIONS = tuple(importlib.machinery.EXTENSION_SUFFIXES)


def module_name(path: str) -> str | None:
    """Return the top-level module a RECORD path installs, or None."""
    parts = path.split("/")
    top, leaf = parts[0], parts[-1]
    if len(parts) > 1:
        name = top if leaf.endswith((".py", *EXTENSIONS)) else None
    elif top.endswith(".py"):
        name = top.removesuffix(".py")
    elif top.endswith(EXTENSIONS):
        name = top.split(".", 1)[0]
    else:
        name = None
    if name is None or not name.isidentifier() or name == "__pycache__":
        return None
    return name


def modules(sites: list[pathlib.Path]) -> dict[str, str]:
    """Return each top-level module the sites' distributions install, and its distribution."""
    found: dict[str, str] = {}
    for site in sites:
        for record in sorted(site.glob("*.dist-info/RECORD")):
            dist = record.parent.name.removesuffix(".dist-info").rsplit("-", 1)[0]
            for row in csv.reader(record.read_text(encoding="utf-8").splitlines()):
                name = module_name(row[0]) if row else None
                if name is not None:
                    found.setdefault(name, dist)
    return dict(sorted(found.items()))


def say(line: str) -> None:
    """Write one line to stdout, which the test reads."""
    sys.stdout.write(line + "\n")


def main() -> int:
    """Import, or with --list list, every module; return the exit status."""
    args = sys.argv[1:]
    listing = "--list" in args
    sites = [pathlib.Path(a) for a in args if a != "--list"]
    if sites:
        sys.path[:0] = [str(s) for s in sites]
    else:
        sites = sorted({pathlib.Path(sysconfig.get_path(k)) for k in ("purelib", "platlib")})
    found = modules(sites)
    if listing:
        for name, dist in found.items():
            say(f"{name} {dist}")
        return 0
    failed = 0
    for name, dist in found.items():
        try:
            importlib.import_module(name)
        # A module may fail to import with any exception, and each is reported
        except (Exception, SystemExit) as e:  # noqa: BLE001
            failed += 1
            say(f"{name} ({dist}): {type(e).__name__}: {e}")
    if failed:
        say(f"{failed} of {len(found)} modules failed to import")
        return 1
    say(f"imported {len(found)} modules from {len(set(found.values()))} distributions")
    return 0


if __name__ == "__main__":
    sys.exit(main())
