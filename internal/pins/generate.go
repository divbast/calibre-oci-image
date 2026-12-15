// SPDX-License-Identifier: GPL-3.0-only
// SPDX-FileCopyrightText: 2026 Aryan Ameri <github@aryan.ameri.coffee>

// Package pins generates the image's Python project, pyproject.toml, from
// what python/sources.toml names and the DHI Python the Containerfile
// pins, and has uv lock it into uv.lock.
//
// Upstream's own requirements files are Calibre-Web's requirements, at the
// commit the Containerfile builds, less the packages the image leaves out,
// each with its reason. uv resolves the whole set, so nothing here chooses
// a version.
//
// It also fills the Containerfile's empty checksums, and writes the tag
// IMAGE_PAIR.
package pins

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// The files Generate reads and writes, by their paths in the repository.
const (
	ContainerfilePath = "Containerfile"
	PyprojectPath     = "pyproject.toml"
	LockPath          = "uv.lock"
)

// maxIncludes bounds how many requirements files one source's -r lines
// may reach, so a loop of them ends.
const maxIncludes = 16

// pinnedByCommit is a full commit SHA, as a path segment of a URL.
var pinnedByCommit = regexp.MustCompile(`/[0-9a-f]{40}/`)

// Generated is what the files Generate reads must hold, but uv.lock,
// which Settle writes from Pyproject.
type Generated struct {
	// Containerfile has each empty checksum of Fills filled in, and
	// IMAGE_PAIR set from CALIBRE_VERSION and CALIBRE_WEB_COMMIT.
	Containerfile []byte
	Pyproject     []byte
	// Ty is ty.toml with its python-version the Containerfile's Python,
	// or nil when the repository has none.
	Ty []byte
	// Drop are sources.toml's drop, normalised, and Undropped is
	// pyproject.toml without their overrides, which CheckDrops resolves.
	Drop      []string
	Undropped []byte
	// Notes are what a person should know though nothing failed: each
	// checksum filled in.
	Notes []string
	// Build is the dependency group build Pyproject holds.
	Build []string
	// project is pyproject.toml's, but for its build group; python the
	// Containerfile's Python, as major.minor.patch; and hand sources.toml's
	// build, normalised.
	project Project
	python  string
	hand    []string
}

// Render sets g's Pyproject and Undropped to hold build as the dependency
// group build.
func (g *Generated) Render(build []string) error {
	p := g.project
	p.Build = build
	var err error
	if g.Undropped, err = Pyproject(&p); err != nil {
		return err
	}
	p.Drop = g.Drop
	if g.Pyproject, err = Pyproject(&p); err != nil {
		return err
	}
	g.Build = build
	return nil
}

// Generate reads the Containerfile, sources.toml and ty.toml in root, and
// returns what each must hold. It downloads each file of Fills whose
// checksum it checks or fills in, and fetches each requirements file
// sources.toml names, and those their -r lines name. It runs nothing:
// Lock does. It returns every file or none.
func Generate(ctx context.Context, up *Upstream, root *os.Root) (*Generated, error) {
	cf, err := root.ReadFile(ContainerfilePath)
	if err != nil {
		return nil, err
	}
	args, err := ReadArgs(cf)
	if err != nil {
		return nil, err
	}
	g := &Generated{}
	g.Ty, err = root.ReadFile(TyPath)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		g.Ty = nil
	case err != nil:
		return nil, err
	default:
		if g.Ty, err = TyConfig(g.Ty, args.PythonVersion); err != nil {
			return nil, err
		}
	}
	data, err := root.ReadFile(SourcesPath)
	if err != nil {
		return nil, err
	}
	src, err := ParseSources(data)
	if err != nil {
		return nil, err
	}
	if g.Containerfile, g.Notes, err = up.FillHashes(ctx, cf, Fills); err != nil {
		return nil, err
	}
	pair, err := imagePair(g.Containerfile)
	if err != nil {
		return nil, err
	}
	if g.Containerfile, err = SetArg(g.Containerfile, "IMAGE_PAIR", pair); err != nil {
		return nil, err
	}
	var deps []string
	add := func(r string) {
		if !slices.Contains(deps, r) {
			deps = append(deps, r)
		}
	}
	for _, raw := range src.Requirements {
		u, expandErr := Expand(cf, raw)
		if expandErr != nil {
			return nil, fmt.Errorf("%s: requirements %s: %w", SourcesPath, raw, expandErr)
		}
		reqs, fetchErr := up.requirements(ctx, u)
		if fetchErr != nil {
			return nil, fetchErr
		}
		for _, r := range reqs {
			add(r)
		}
	}
	if deps, err = leaveOut(deps, src.LeaveOut); err != nil {
		return nil, err
	}
	for _, e := range src.Extra {
		r, reqErr := NormalizeRequirement(e.Requirement)
		if reqErr != nil {
			return nil, fmt.Errorf("%s: extra: %w", SourcesPath, reqErr)
		}
		add(r)
	}
	var build []string
	for _, b := range src.Build {
		r, reqErr := NormalizeRequirement(b)
		switch {
		case reqErr != nil:
			return nil, fmt.Errorf("%s: build: %w", SourcesPath, reqErr)
		case strings.Contains(r, " ; "):
			return nil, fmt.Errorf("%s: build: %q has a marker: the build group serves the image's one platform, so write the backend without one", SourcesPath, b)
		}
		if !slices.Contains(build, r) {
			build = append(build, r)
		}
	}
	for _, d := range src.Drop {
		n := Normalize(d.Name)
		for _, r := range deps {
			if Normalize(requirementName(r)) == n {
				return nil, fmt.Errorf("%s: drop %s: the project's own dependencies name it, so it cannot be dropped: leave it out of upstream's with leave_out, or take it out of extra", SourcesPath, d.Name)
			}
		}
		if !slices.Contains(g.Drop, n) {
			g.Drop = append(g.Drop, n)
		}
	}
	g.project = Project{Python: args.PythonVersion, Dependencies: deps}
	g.python, g.hand = args.PythonFullVersion, build
	// sources.toml's build alone, each backend once, until a lock gives
	// the source releases' own
	hand, err := NewBackends(up, g).For(ctx, nil, nil)
	if err != nil {
		return nil, err
	}
	if renderErr := g.Render(hand); renderErr != nil {
		return nil, renderErr
	}
	return g, nil
}

// leaveOut returns deps without each requirement for a package out names.
// A name that no requirement in deps has is an error, so one upstream has
// dropped is not kept for nothing.
func leaveOut(deps []string, out []LeaveOut) ([]string, error) {
	var errs []error
	for _, l := range out {
		name := Normalize(l.Name)
		n := len(deps)
		deps = slices.DeleteFunc(deps, func(r string) bool { return requirementName(r) == name })
		if len(deps) == n {
			errs = append(errs, fmt.Errorf("%s leaves out %s, which upstream's requirements do not name: remove it", SourcesPath, l.Name))
		}
	}
	return deps, errors.Join(errs...)
}

// requirementName is the package a normalised requirement names.
func requirementName(r string) string {
	return requirementLine.FindStringSubmatch(r)[1]
}

// requirements fetches the requirements file at u, which must be https at
// a full commit, and each one its -r lines name, relative to it, and
// returns their requirements, in order.
func (up *Upstream) requirements(ctx context.Context, u string) ([]string, error) {
	var out, seen []string
	queue := []string{u}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if slices.Contains(seen, cur) {
			continue
		}
		if seen = append(seen, cur); len(seen) > maxIncludes {
			return nil, fmt.Errorf("%s: its -r lines reach more than %d files", u, maxIncludes)
		}
		switch {
		case !strings.HasPrefix(cur, "https://"):
			return nil, fmt.Errorf("%s names %s, which is not https", SourcesPath, cur)
		case !pinnedByCommit.MatchString(cur):
			return nil, fmt.Errorf("%s names %s, at no full commit: name one by the Containerfile's ARG, as ${APP_COMMIT}", SourcesPath, cur)
		}
		text, err := up.get(ctx, cur)
		if err != nil {
			return nil, err
		}
		reqs, includes, err := ParseRequirements(text)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", cur, err)
		}
		out = append(out, reqs...)
		base, err := url.Parse(cur)
		if err != nil {
			return nil, err
		}
		for _, inc := range includes {
			ref, err := url.Parse(inc)
			if err != nil {
				return nil, fmt.Errorf("%s: -r %s: %w", cur, inc, err)
			}
			queue = append(queue, base.ResolveReference(ref).String())
		}
	}
	return out, nil
}

// maxLocks bounds how many times Settle has uv lock the project.
const maxLocks = 4

// Settle has uv lock g's project, starting from lock, the uv.lock there is
// now, nil for none, and keeping every version it allows, with the build
// group b gives for lock; then reads the build group the new lock's
// source releases ask for, and locks again, until the group stays: the
// lock picks the source releases, they give the group's bounds, and the
// bounds hold the lock. It sets g's Pyproject to the last, and returns
// the uv.lock it resolves to.
func Settle(ctx context.Context, up *Upstream, g *Generated, b *Backends, lock []byte) ([]byte, error) {
	build, err := b.For(ctx, g.Pyproject, lock)
	if err != nil {
		return nil, err
	}
	for range maxLocks {
		if renderErr := g.Render(build); renderErr != nil {
			return nil, renderErr
		}
		if lock, err = Lock(ctx, up, g.Pyproject, lock); err != nil {
			return nil, err
		}
		next, forErr := b.For(ctx, g.Pyproject, lock)
		if forErr != nil {
			return nil, forErr
		}
		if slices.Equal(next, build) {
			return lock, nil
		}
		build = next
	}
	return nil, fmt.Errorf("the build group did not settle after %d locks: each lock moved a source release whose [build-system] then asked for other backends, last %s", maxLocks, strings.Join(build, ", "))
}

// inProject writes pyproject and lock, nil for none, into a directory of
// its own, runs f there, and removes it, so uv writes nothing in the
// repository.
func inProject(pyproject, lock []byte, f func(dir string) error) error {
	dir, err := os.MkdirTemp("", "divbast-pins-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }() // a temporary copy, nothing to lose
	if writeErr := os.WriteFile(filepath.Join(dir, PyprojectPath), pyproject, 0o600); writeErr != nil {
		return writeErr
	}
	if lock != nil {
		if writeErr := os.WriteFile(filepath.Join(dir, LockPath), lock, 0o600); writeErr != nil {
			return writeErr
		}
	}
	return f(dir)
}

// Lock resolves pyproject, the contents of pyproject.toml, with uv,
// starting from lock, the uv.lock there is now, nil for none, so that
// every version it allows stays. It returns the uv.lock uv writes, and
// writes nothing in the repository, so a set uv cannot resolve leaves
// every file as it was.
func Lock(ctx context.Context, up *Upstream, pyproject, lock []byte) ([]byte, error) {
	var out []byte
	err := inProject(pyproject, lock, func(dir string) error {
		if err := up.UV.Lock(ctx, dir); err != nil {
			return err
		}
		var err error
		out, err = os.ReadFile(filepath.Join(dir, LockPath)) //nolint:gosec // G304: the file uv just wrote in this function's own directory
		return err
	})
	return out, err
}

// Export runs uv export on pyproject and lock, with args, from the lock
// alone.
func Export(ctx context.Context, up *Upstream, pyproject, lock []byte, args ...string) ([]byte, error) {
	var out []byte
	err := inProject(pyproject, lock, func(dir string) error {
		var err error
		out, err = up.UV.Export(ctx, dir, args...)
		return err
	})
	return out, err
}

// CheckDrops fails if any of g's drops is no longer needed: it has uv
// lock g.Undropped, keeping lock's versions, and each dropped package
// must be in what uv resolves, so some package still requires it. A
// resolve that fails is an error too: it cannot say.
func CheckDrops(ctx context.Context, up *Upstream, g *Generated, lock []byte) error {
	if len(g.Drop) == 0 {
		return nil
	}
	undropped, err := Lock(ctx, up, g.Undropped, lock)
	if err != nil {
		return fmt.Errorf("resolve without %s's drop, to see each is still needed: %w", SourcesPath, err)
	}
	var stale []string
	for _, n := range g.Drop {
		if !bytes.Contains(undropped, []byte("[[package]]\nname = \""+n+"\"\n")) {
			stale = append(stale, n)
		}
	}
	if len(stale) > 0 {
		return fmt.Errorf("%s: drop %s is no longer needed: no package of the set requires it, so take it out", SourcesPath, strings.Join(stale, ", "))
	}
	return nil
}
