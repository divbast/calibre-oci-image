// SPDX-License-Identifier: GPL-3.0-only
// SPDX-FileCopyrightText: 2026 Aryan Ameri <github@aryan.ameri.coffee>

// Command divbast-pins writes the image's Python project and its lock
// from what the repository names, and the Containerfile's checksums and
// IMAGE_PAIR.
//
// Usage:
//
//	go run ./cmd/divbast-pins [-check] [-C DIR]
//
// It reads, in DIR, the repository's root by default:
//   - the Containerfile's dhi.io/python images, which must be one Python;
//   - python/sources.toml: requirements, the URLs of Calibre-Web's own
//     requirements files, each https at a full commit, written with the
//     Containerfile's ARGs as ${NAME}; extra, the requirements the image
//     adds, each with its reason; leave_out, the packages of upstream's
//     the image does not install, each with its reason; drop, packages
//     another requires that nothing imports, each with its reason; and
//     build, the build backends no source release names, or bounds the
//     image adds to those they do.
//
// It downloads each file whose checksum ARG it holds the build to, and
// fetches each requirements file, and each its -r lines name, and each
// source release uv.lock takes, each with three attempts, and writes:
//   - the Containerfile, with each empty checksum ARG of the downloads the
//     image checks set to the sha256 of the file its URL serves, and
//     IMAGE_PAIR, the Calibre version and the first seven characters of
//     Calibre-Web's commit. A checksum already set is never rewritten: one
//     the file no longer matches is an error;
//   - pyproject.toml: upstream's requirements, normalised, less
//     leave_out's, then extra's, as the project's dependencies; as the
//     dependency group build, one requirement for each build backend
//     that build names, or that a source release of the app's packages
//     uv.lock takes, one with no pure wheel, asks for in its
//     pyproject.toml's [build-system] requires, under a marker the
//     image's Linux CPython meets: its range the one that meets every
//     ask, and asks no release meets together an error naming both; a
//     backend the image itself builds from source is left out, and the
//     release uv.lock holds must meet its asks; requires-python the
//     Containerfile's Python; [tool.uv] exclude-newer = "3 days", so no
//     resolve takes a release younger; and override-dependencies, each of
//     drop's packages under the marker sys_platform == 'never', so uv
//     never resolves it. A drop the dependencies name themselves is an
//     error;
//   - uv.lock, which uv lock resolves from it, keeping every version the
//     uv.lock already there allows; then, while the build group the new
//     lock's source releases ask for differs from the one it was locked
//     with, it locks again with that group, four times at most. A set uv
//     cannot resolve fails with uv's own message, and nothing is written.
//     Each drop must still be needed: uv resolves the set without the
//     overrides too, and a drop that resolve does not hold is an error;
//   - ty.toml, when DIR has one: its python-version, set to that Python;
//   - when DIR has build/licences.json: LICENSES, the Containerfile's
//     licences label, as build/check-licences.py computes it, from the
//     table's own and other terms and the core metadata of each package
//     the venv installs, its source release's PKG-INFO when the image
//     builds it, else its pure wheel's, which PyPI serves beside it, and of
//     each package Calibre freezes, which the pyproject.toml at its tag
//     pins; the table, with each entry a package's own License-Expression,
//     or its absence, no longer needs taken out; and sbom/frozen.json, the
//     licence of each frozen package, which sbom/sboms.py writes into the
//     bundle's SBOM; and python/renovate-bounds.json, a Renovate preset
//     holding each of pyproject.toml's packages to what the Requires-Dist
//     of those venv packages asks of it, so Renovate proposes no release
//     uv cannot lock.
//
// uv comes from PATH, as mise.toml pins it, and needs that Python, which
// mise.toml pins too; uv lock downloads one where none is found.
//
// It writes every file or none: a download, a fetch or uv that fails
// leaves each as it was.
//
// Renovate runs it in each pull request that moves Calibre, Calibre-Web,
// Ghostscript, the DHI Python or uv.lock. With -check it writes nothing:
// it prints a unified diff of the Containerfile, pyproject.toml, ty.toml,
// build/licences.json, sbom/frozen.json and python/renovate-bounds.json
// where they differ from what
// the sources, the packages' metadata and the source releases the
// uv.lock there takes give, and then has uv check, offline, that
// uv.lock is what pyproject.toml resolves to; it exits 1 if any is stale.
//
// Exit codes:
//
//	0  the files written, or, with -check, already current
//	1  a file is stale, with -check; or the sources, a download's or a
//	   requirements file's server or uv refused what the files need, or
//	   a file could not be read or written
//	2  the command line is wrong
package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/signal"
	"syscall"

	"github.com/divbast/calibre-oci-image/internal/pins"
)

const name = "divbast-pins"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], pins.DefaultUpstream(os.Stderr), os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

// run is the command, reading upstream through up.
func run(ctx context.Context, args []string, up *pins.Upstream, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	flags.SetOutput(stderr)
	check := flags.Bool("check", false, "write nothing; print a diff of each stale file, have uv check uv.lock, and exit 1 if any is stale")
	dir := flags.String("C", ".", "the repository's root `DIR`")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if flags.NArg() > 0 {
		complain(stderr, "unexpected argument %q", flags.Arg(0))
		flags.Usage()
		return 2
	}
	root, err := os.OpenRoot(*dir)
	if err != nil {
		complain(stderr, "%v", err)
		return 1
	}
	defer func() { _ = root.Close() }() // every write is checked where it is made
	g, err := pins.Generate(ctx, up, root)
	if err != nil {
		complain(stderr, "%v", err)
		return 1
	}
	for _, n := range g.Notes {
		complain(stderr, "note: %s", n)
	}
	old := map[string][]byte{}
	for _, p := range []string{pins.ContainerfilePath, pins.PyprojectPath, pins.TyPath, pins.LockPath, pins.LicencesPath, pins.FrozenPath, pins.BoundsPath} {
		data, readErr := root.ReadFile(p)
		if readErr != nil && !errors.Is(readErr, fs.ErrNotExist) {
			complain(stderr, "%v", readErr)
			return 1
		}
		old[p] = data
	}
	backends := pins.NewBackends(up, g)
	var lock []byte
	if *check {
		// the build group the committed lock's source releases ask for
		build, forErr := backends.For(ctx, g.Pyproject, old[pins.LockPath])
		if forErr == nil {
			forErr = g.Render(build)
		}
		if forErr != nil {
			complain(stderr, "the build backends of %s's source releases cannot be read from it: run go run ./cmd/%s, and commit what it writes\n%v", pins.LockPath, name, forErr)
			return 1
		}
	} else if lock, err = pins.Settle(ctx, up, g, backends, old[pins.LockPath]); err != nil {
		complain(stderr, "%v", err)
		return 1
	}
	licenceLock := lock
	if *check {
		licenceLock = old[pins.LockPath]
	}
	licences, notes, err := pins.LicenceFiles(ctx, up, root, backends, g, licenceLock)
	if err != nil {
		complain(stderr, "%v", err)
		return 1
	}
	for _, n := range notes {
		complain(stderr, "note: %s", n)
	}
	files := map[string][]byte{pins.ContainerfilePath: g.Containerfile, pins.PyprojectPath: g.Pyproject}
	maps.Copy(files, licences)
	if g.Ty != nil {
		files[pins.TyPath] = g.Ty
	}
	if *check {
		return checkFiles(ctx, up, *dir, files, old, stdout, stderr)
	}
	if err = pins.CheckDrops(ctx, up, g, lock); err != nil {
		complain(stderr, "%v", err)
		return 1
	}
	files[pins.LockPath] = lock
	// Every checksum is filled and uv has resolved the set, so every file
	// is written, or the first write that fails is named
	for _, p := range []string{pins.ContainerfilePath, pins.PyprojectPath, pins.LockPath, pins.TyPath, pins.LicencesPath, pins.FrozenPath, pins.BoundsPath} {
		data, ok := files[p]
		if !ok || bytes.Equal(old[p], data) {
			continue
		}
		if err = root.WriteFile(p, data, 0o644); err != nil {
			complain(stderr, "%v", err)
			return 1
		}
		if _, err = fmt.Fprintf(stdout, "wrote %s\n", p); err != nil {
			complain(stderr, "write what was written: %v", err)
			return 1
		}
	}
	return 0
}

// checkFiles prints a diff of each of files that differs from old, and
// when none does, has uv check uv.lock in dir; it returns 1 if anything
// is stale.
func checkFiles(ctx context.Context, up *pins.Upstream, dir string, files, old map[string][]byte, stdout, stderr io.Writer) int {
	stale := 0
	for _, p := range []string{pins.ContainerfilePath, pins.PyprojectPath, pins.TyPath, pins.LicencesPath, pins.FrozenPath, pins.BoundsPath} {
		data, ok := files[p]
		if !ok || bytes.Equal(old[p], data) {
			continue
		}
		stale++
		if _, err := io.WriteString(stdout, pins.Diff(p, old[p], data)); err != nil {
			complain(stderr, "write the diff: %v", err)
			return 1
		}
	}
	switch {
	case stale > 0:
		complain(stderr, "%d file(s) do not match python/sources.toml, the Containerfile and what its downloads serve: run go run ./cmd/%s, and commit what it writes", stale, name)
		return 1
	case old[pins.LockPath] == nil:
		complain(stderr, "there is no %s: run go run ./cmd/%s, and commit what it writes", pins.LockPath, name)
		return 1
	}
	if err := up.UV.Check(ctx, dir); err != nil {
		complain(stderr, "%s is not what %s resolves to: run go run ./cmd/%s, and commit what it writes\n%v", pins.LockPath, pins.PyprojectPath, name, err)
		return 1
	}
	return 0
}

// complain writes one line to stderr, after the command's name.
func complain(stderr io.Writer, format string, args ...any) {
	// A failed write to stderr leaves nowhere better to report it.
	_, _ = fmt.Fprintln(stderr, name+":", fmt.Sprintf(format, args...))
}
