# SPDX-License-Identifier: BSD-2-Clause
# SPDX-FileCopyrightText: 2026 Aryan Ameri <github@aryan.ameri.coffee>

"""Read the image's own SBOMs for divbast/ci's check-licences.py.

The libcheck stage copies this file beside check-licences.py, which loads
it and calls arguments and gather. Each --bundle is a CycloneDX SBOM the
image carries: Calibre's bundle, with its libraries and the Python
packages it freezes, and the tools. A component with a PyPI purl is a
frozen Python package, whose licence divbast-pins reads from its metadata
and writes into sbom/frozen.json, which sboms.py gives the SBOM: it joins
the label as the venv's packages do. Every other component's licence is
one divbast-pins cannot read before the build, so it goes to the table's
other list.
"""

import json
import pathlib
lazy import argparse
lazy from typing import Any


def arguments(parser: argparse.ArgumentParser) -> None:
    """Add --bundle, one SBOM the image carries, repeatable."""
    parser.add_argument(
        "--bundle",
        type=pathlib.Path,
        action="append",
        default=[],
        help="an SBOM the image carries, whose PyPI components divbast-pins reads",
    )


# check is check-licences.py's Check, which no import can name: the script
# is loaded by its path, and its file name is no module name
def gather(check: Any, args: argparse.Namespace) -> None:  # noqa: ANN401
    """Add the licence of every component of each --bundle."""
    names = check.table["sbom"]
    for path in args.bundle:
        for component in json.loads(path.read_text()).get("components", []):
            other = not str(component.get("purl", "")).startswith("pkg:pypi/")
            what = f"{path.name}, {component['name']}"
            for licence in component.get("licenses", []):
                if "expression" in licence:
                    check.add(licence["expression"], what, other=other)
                    continue
                body = licence.get("license", {})
                if "id" in body:
                    check.add(body["id"], what, other=other)
                elif body.get("name") in names:
                    check.add(names[body["name"]], f"build/licences.json's SPDX name for {body['name']!r}", other=other)
                else:
                    check.errors.append(
                        f"ERROR: {what} has the licence {body.get('name')!r}, "
                        "which build/licences.json's sbom table has no SPDX name for"
                    )
