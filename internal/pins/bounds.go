// SPDX-License-Identifier: GPL-3.0-only
// SPDX-FileCopyrightText: 2026 Aryan Ameri <github@aryan.ameri.coffee>

package pins

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/BurntSushi/toml"
)

// fetchers bounds how many source releases BuildBackends fetches at once.
const fetchers = 8

// legacyBuild is what pip asks of a source release whose pyproject.toml
// has no [build-system] requires, or that has no pyproject.toml: PEP 517's
// fallback, setuptools' legacy backend.
const legacyBuild = "setuptools>=40.8.0"

// Backends reads the build backends the source releases a lock takes ask
// for, each source release once, however many locks it is asked of.
type Backends struct {
	up *Upstream
	// python is the image's Python, as major.minor.patch, which each
	// requirement's marker is judged for
	python string
	// hand are python/sources.toml's build, normalised
	hand []string
	mu   sync.Mutex
	// read is each source release read, by its sha256
	read map[string]Sdist
}

// NewBackends returns what reads the build backends of g's source
// releases from up.
func NewBackends(up *Upstream, g *Generated) *Backends {
	return &Backends{up: up, python: g.python, hand: g.hand, read: map[string]Sdist{}}
}

// asked is what one asker asks of a build backend: who asks, as a source
// release's name and version or python/sources.toml, and the version
// specifier, normalised, "" for any.
type asked struct{ who, spec string }

// backend is every ask of one build backend, by its normalised name, and
// the extras any asks for.
type backend struct {
	name   string
	extras []string
	asks   []asked
}

// For returns the dependency group build for lock, the uv.lock pyproject
// resolves to, nil before the first: one requirement for each build
// backend, in name order, whose specifier meets everything each source
// release the image builds asks of it in its pyproject.toml's
// [build-system] requires, and what python/sources.toml's build asks of
// it. The source releases are those of the app's packages that have no
// pure wheel, which the Containerfile's pip takes otherwise: each is
// fetched, checked against the sha256 lock gives it, and read, never run.
// A requirement whose marker the image's Linux CPython does not meet, on
// either architecture, is left out; one that holds on one architecture
// alone is an error, since one group serves both. A backend that is itself
// a package the image builds from source is never in the group: the
// Containerfile builds it into the build venv first, so the version lock
// holds must meet every ask, or it is an error. Asks no release can meet
// together are an error naming each asker and its ask.
func (b *Backends) For(ctx context.Context, pyproject, lock []byte) ([]string, error) {
	backends := map[string]*backend{}
	add := func(r, who string) {
		m := requirementLine.FindStringSubmatch(r)
		name := Normalize(m[1])
		be := backends[name]
		if be == nil {
			be = &backend{name: name}
			backends[name] = be
		}
		for e := range strings.SplitSeq(m[2], ",") {
			if e != "" && !slices.Contains(be.extras, e) {
				be.extras = append(be.extras, e)
			}
		}
		be.asks = append(be.asks, asked{who: who, spec: m[3]})
	}
	for _, r := range b.hand {
		add(r, SourcesPath)
	}
	if lock != nil {
		builds, err := b.fromSource(ctx, pyproject, lock)
		if err != nil {
			return nil, err
		}
		built := map[string]Locked{}
		for _, l := range builds {
			built[l.Name] = l
		}
		requires, err := b.requires(ctx, builds)
		if err != nil {
			return nil, err
		}
		for i, l := range builds {
			who := l.Name + " " + l.Version
			for _, entry := range requires[i] {
				r, keep, reqErr := b.applies(entry)
				if reqErr != nil {
					return nil, fmt.Errorf("%s's [build-system] requires: %w", who, reqErr)
				}
				if !keep {
					continue
				}
				m := requirementLine.FindStringSubmatch(r)
				if dep, ok := built[Normalize(m[1])]; ok {
					if met, satErr := satisfiesAny(dep.Version, m[3]); satErr != nil || !met {
						return nil, errors.Join(satErr, fmt.Errorf("%s's [build-system] requires %s, and %s holds %s %s, which the build makes from its source release first", who, r, LockPath, dep.Name, dep.Version))
					}
					continue
				}
				add(r, who)
			}
		}
	}
	names := make([]string, 0, len(backends))
	for name := range backends {
		names = append(names, name)
	}
	slices.Sort(names)
	out := make([]string, 0, len(names))
	var errs []error
	for _, name := range names {
		be := backends[name]
		spec, err := intersect(be)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		r := name
		if len(be.extras) > 0 {
			slices.Sort(be.extras)
			r += "[" + strings.Join(be.extras, ",") + "]"
		}
		out = append(out, r+spec)
	}
	return out, errors.Join(errs...)
}

// applies normalises r, a [build-system] requirement, and reports whether
// its marker holds for the image's Linux CPython, which must be the same
// on each architecture; the requirement is returned without its marker.
func (b *Backends) applies(r string) (req string, keep bool, err error) {
	n, err := NormalizeRequirement(r)
	if err != nil {
		return "", false, err
	}
	req, marker, ok := strings.Cut(n, " ; ")
	if !ok {
		return n, true, nil
	}
	var holds []bool
	for _, env := range DistEnvs(b.python) {
		h, evalErr := EvalMarker(marker, env)
		if evalErr != nil {
			return "", false, fmt.Errorf("%s: %w", r, evalErr)
		}
		holds = append(holds, h)
	}
	if slices.Contains(holds, !holds[0]) {
		return "", false, fmt.Errorf("%s holds on one architecture the image builds for and not the other, and one build group serves both", r)
	}
	return req, holds[0], nil
}

// satisfiesAny is Satisfies, where an empty spec is any version.
func satisfiesAny(version, spec string) (bool, error) {
	if spec == "" {
		return true, nil
	}
	return Satisfies(version, spec)
}

// fromSource returns the releases of lock the image builds from their
// source releases, in name order: the app's packages, as uv export gives
// them for the image's Python on each architecture, that have no pure
// wheel. One with no source release either is an error, since the build
// would have nothing to take.
func (b *Backends) fromSource(ctx context.Context, pyproject, lock []byte) ([]Locked, error) {
	runtime, err := Runtime(ctx, b.up, b.python, pyproject, lock)
	if err != nil {
		return nil, err
	}
	var out []Locked
	var errs []error
	for _, l := range runtime {
		switch {
		case l.PureWheel():
		case l.Sdist == nil:
			errs = append(errs, fmt.Errorf("%s %s has neither a pure wheel nor a source release in %s, so the build has nothing to take", l.Name, l.Version, LockPath))
		default:
			out = append(out, l)
		}
	}
	return out, errors.Join(errs...)
}

// requires returns the [build-system] requires of each of builds' source
// releases, in builds' order, fetching each fetchers at once, and each
// once.
func (b *Backends) requires(ctx context.Context, builds []Locked) ([][]string, error) {
	out := make([][]string, len(builds))
	errs := make([]error, len(builds))
	slots := make(chan struct{}, fetchers)
	var wg sync.WaitGroup
	for i, l := range builds {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			s, err := b.Sdist(ctx, *l.Sdist)
			if err == nil {
				out[i], err = buildRequires(s.Project)
			}
			if err != nil {
				errs[i] = fmt.Errorf("%s %s: %s: %w", l.Name, l.Version, l.Sdist.URL, err)
			}
		})
	}
	wg.Wait()
	return out, errors.Join(errs...)
}

// Sdist returns what ReadSdist reads from f, reading each source release
// once, however often it is asked for.
func (b *Backends) Sdist(ctx context.Context, f File) (Sdist, error) {
	b.mu.Lock()
	s, ok := b.read[f.SHA256]
	b.mu.Unlock()
	if ok {
		return s, nil
	}
	s, err := ReadSdist(ctx, b.up, f)
	if err != nil {
		return s, err
	}
	b.mu.Lock()
	b.read[f.SHA256] = s
	b.mu.Unlock()
	return s, nil
}

// buildRequires reads project's [build-system] requires: legacyBuild for
// a project with none, nil for none, as pip reads it.
func buildRequires(project []byte) ([]string, error) {
	var pr struct {
		BuildSystem struct {
			Requires *[]string `toml:"requires"`
		} `toml:"build-system"`
	}
	if _, err := toml.Decode(string(project), &pr); err != nil {
		return nil, fmt.Errorf("pyproject.toml: %w", err)
	}
	if pr.BuildSystem.Requires == nil {
		return []string{legacyBuild}, nil
	}
	return *pr.BuildSystem.Requires, nil
}

// Runtime returns the releases of lock the app's venv installs, the
// project's dependencies with no group, in name order: what uv export
// gives, each line's marker judged for the image's Python, python as
// major.minor.patch, on each architecture, which must give the same set,
// since the image takes one lock for both.
func Runtime(ctx context.Context, up *Upstream, python string, pyproject, lock []byte) ([]Locked, error) {
	locked, err := ReadLock(lock)
	if err != nil {
		return nil, err
	}
	exported, err := Export(ctx, up, pyproject, lock, "--no-dev")
	if err != nil {
		return nil, err
	}
	envs := DistEnvs(python)
	sets := make([][]string, len(envs))
	for line := range strings.Lines(string(exported)) {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		req, marker, _ := strings.Cut(line, ";")
		name, version, ok := strings.Cut(strings.TrimSpace(req), "==")
		if !ok {
			return nil, fmt.Errorf("uv export wrote %q, which pins no version", line)
		}
		for i, env := range envs {
			in := true
			if m := strings.TrimSpace(marker); m != "" {
				if in, err = EvalMarker(m, env); err != nil {
					return nil, fmt.Errorf("uv export: %s: %w", name, err)
				}
			}
			if in {
				sets[i] = append(sets[i], lockKey(name, version))
			}
		}
	}
	for i := range sets {
		slices.Sort(sets[i])
		if !slices.Equal(sets[i], sets[0]) {
			return nil, fmt.Errorf("the app's packages differ between %s and %s: %s on one, %s on the other; the image takes one lock for both",
				envs[0].Dist.PlatformMachine, envs[i].Dist.PlatformMachine, strings.Join(sets[0], " "), strings.Join(sets[i], " "))
		}
	}
	out := make([]Locked, 0, len(sets[0]))
	for _, k := range sets[0] {
		l, ok := locked[k]
		if !ok {
			return nil, fmt.Errorf("uv export names %s, which %s does not hold from a package index", k, LockPath)
		}
		out = append(out, l)
	}
	return out, nil
}

// edge is one end of the range a backend's asks leave: a version, whether
// it is in the range, and the ask it comes from, by its index.
type edge struct {
	version string
	in, set bool
	from    int
}

// tighter reports whether v, in or not, is a tighter end than e, which is
// a lower end when lower is set and an upper one otherwise.
func (e *edge) tighter(v string, in, lower bool) (bool, error) {
	if !e.set {
		return true, nil
	}
	c, err := compareVersions(v, e.version)
	if err != nil {
		return false, err
	}
	if !lower {
		c = -c
	}
	return c > 0 || (c == 0 && e.in && !in), nil
}

// intersect returns the version specifier that meets every ask of be: the
// tightest lower and upper bound of its >=, >, <= and < comparisons, then
// each of its ~=, == and != comparisons once, in sorted order, but a !=
// of a version those bounds leave out. Asks that
// leave no version between them are an error naming the two asks the
// range breaks on.
func intersect(be *backend) (string, error) {
	var lower, upper, lowest, highest edge
	var rest []string
	set := func(e *edge, v string, in, isLower bool, from int) error {
		t, err := e.tighter(v, in, isLower)
		if t {
			*e = edge{version: v, in: in, set: true, from: from}
		}
		return err
	}
	for i, a := range be.asks {
		if a.spec == "" {
			continue
		}
		for c := range strings.SplitSeq(a.spec, ",") {
			m := clause.FindStringSubmatch(c)
			if m == nil || strings.HasPrefix(c, "===") {
				return "", fmt.Errorf("%s asks for %s%s, and %q is no comparison this tool reads (~=, ==, !=, >=, <=, > or <)", a.who, be.name, a.spec, c)
			}
			op, v := m[1], m[2]
			var err error
			switch op {
			case ">=", ">":
				err = errors.Join(set(&lower, v, op == ">=", true, i), set(&lowest, v, op == ">=", true, i))
			case "<=", "<":
				err = errors.Join(set(&upper, v, op == "<=", false, i), set(&highest, v, op == "<=", false, i))
			default:
				if !slices.Contains(rest, c) {
					rest = append(rest, c)
				}
				// the range ~= and == imply, for the check below
				var floor, ceiling string
				floor, ceiling, err = implied(op, v)
				switch {
				case err != nil, floor == "":
				case ceiling == "":
					err = errors.Join(set(&lowest, floor, true, true, i), set(&highest, floor, true, false, i))
				default:
					err = errors.Join(set(&lowest, floor, true, true, i), set(&highest, ceiling, false, false, i))
				}
			}
			if err != nil {
				return "", fmt.Errorf("%s asks for %s%s: %w", a.who, be.name, a.spec, err)
			}
		}
	}
	var clauses []string
	if lower.set {
		clauses = append(clauses, map[bool]string{true: ">=", false: ">"}[lower.in]+lower.version)
	}
	if upper.set {
		clauses = append(clauses, map[bool]string{true: "<=", false: "<"}[upper.in]+upper.version)
	}
	// A != of a version the bounds leave out already says nothing
	bounds := strings.Join(clauses, ",")
	var kept []string
	for _, c := range rest {
		if v, ok := strings.CutPrefix(c, "!="); ok && !strings.HasSuffix(v, ".*") {
			in, err := satisfiesAny(v, bounds)
			if err != nil {
				return "", err
			}
			if !in {
				continue
			}
		}
		kept = append(kept, c)
	}
	slices.Sort(kept)
	spec := strings.Join(append(clauses, kept...), ",")
	if !lowest.set || !highest.set {
		return spec, nil
	}
	c, err := compareVersions(lowest.version, highest.version)
	if err != nil {
		return "", err
	}
	switch {
	case c > 0 || (c == 0 && (!lowest.in || !highest.in)):
		return "", conflict(be, lowest.from, highest.from)
	case c < 0:
		return spec, nil
	}
	// One version is left: it must meet every ask
	for i, a := range be.asks {
		if ok, satErr := satisfiesAny(lowest.version, a.spec); satErr != nil || !ok {
			return "", errors.Join(satErr, conflict(be, lowest.from, i))
		}
	}
	return spec, nil
}

// implied returns the range op v implies, for ~= and ==: its lowest
// version, and the version it stays below, "" for a single version; and
// for !=, which leaves a range whole, neither.
func implied(op, v string) (floor, ceiling string, err error) {
	prefix, wild := strings.CutSuffix(v, ".*")
	switch {
	case op == "!=":
		return "", "", nil
	case op == "==" && !wild:
		return v, "", nil
	case op == "==":
		_, release, relErr := releaseOf(prefix)
		if relErr != nil {
			return "", "", relErr
		}
		return prefix, bump(release), nil
	}
	_, release, err := releaseOf(v)
	if err != nil {
		return "", "", err
	}
	if len(release) < 2 {
		return "", "", fmt.Errorf("~= needs a version of two parts at least, not %s", v)
	}
	return v, bump(release[:len(release)-1]), nil
}

// bump returns release with its last part one higher: the first version
// past every one that starts with release.
func bump(release []int) string {
	parts := make([]string, len(release))
	for i, n := range release {
		if i == len(release)-1 {
			n++
		}
		parts[i] = strconv.Itoa(n)
	}
	return strings.Join(parts, ".")
}

// conflict is the error that asks i and j of be leave no version between
// them, naming them in be's order.
func conflict(be *backend, i, j int) error {
	a, b := be.asks[min(i, j)], be.asks[max(i, j)]
	if i == j || a == b {
		return fmt.Errorf("the build backend %s: %s asks for %s%s, which no release meets", be.name, a.who, be.name, a.spec)
	}
	return fmt.Errorf("the build backend %s: %s asks for %s%s, and %s asks for %s%s, and no release meets both", be.name, a.who, be.name, a.spec, b.who, be.name, b.spec)
}
