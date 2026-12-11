# SPDX-License-Identifier: GPL-3.0-only
# SPDX-FileCopyrightText: 2026 Aryan Ameri <github@aryan.ameri.coffee>

"""Run pip check, and pass only what python/sources.toml's drop allows.

Usage: pip_check.py PYPROJECT PIP [ARG...]

It runs PIP with its ARGs, pip check on the app's venv, and prints what pip
prints. pip knows nothing of uv's override-dependencies, so a package the
project drops is reported missing. It passes when pip exits 0 and prints
only "No broken requirements found.", or when pip exits 1 and each line it
prints is a requirement that is not installed on a package PYPROJECT's
[tool.uv] override-dependencies names. Anything else fails, naming each
line: a version conflict, any other missing package, no output at all.
"""

import re
import subprocess
import sys
import tomllib

CLEAN = "No broken requirements found."
MISSING = re.compile(r"\S+ \S+ requires (\S+), which is not installed\.")


def normalize(name: str) -> str:
    """Return a package name as the Python packaging specifications compare it."""
    return re.sub(r"[-_.]+", "-", name).lower()


def dropped(pyproject: str) -> set[str]:
    """Return the names pyproject's override-dependencies names, normalised."""
    with open(pyproject, "rb") as f:  # noqa: PTH123 # the one file, read once
        overrides = tomllib.load(f).get("tool", {}).get("uv", {}).get("override-dependencies", [])
    return {normalize(re.split(r"[\s;<>=!~\[]", o, maxsplit=1)[0]) for o in overrides}


def problems(code: int, lines: list[str], drops: set[str]) -> list[str]:
    """Return what is wrong with pip check's exit code and lines, or nothing."""
    if code == 0:
        return [] if lines == [CLEAN] else [f"pip check exited 0, but printed {lines!r}, not only {CLEAN!r}"]
    if code != 1 or not lines:
        return [f"pip check exited {code}, printing {lines!r}"]
    return [line for line in lines if not ((m := MISSING.fullmatch(line)) and normalize(m[1]) in drops)]


def main() -> int:
    """Run pip check and judge it; return the exit status."""
    if len(sys.argv) < 3:  # noqa: PLR2004 # PYPROJECT and PIP
        sys.stderr.write(__doc__ or "")
        return 2
    drops = dropped(sys.argv[1])
    run = subprocess.run(sys.argv[2:], capture_output=True, text=True, check=False)  # noqa: S603 # the build's own pip
    sys.stdout.write(run.stdout)
    sys.stderr.write(run.stderr)
    bad = problems(run.returncode, run.stdout.splitlines(), drops)
    for line in bad:
        sys.stderr.write(f"ERROR: pip check: {line}\n")
    return 1 if bad else 0


if __name__ == "__main__":
    sys.exit(main())
