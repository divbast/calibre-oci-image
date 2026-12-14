// SPDX-License-Identifier: GPL-3.0-only
// SPDX-FileCopyrightText: 2026 Aryan Ameri <github@aryan.ameri.coffee>

package pins

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/BurntSushi/toml"
)

// SourcesPath is where the app's Python requirements come from, by its
// path in the repository.
const SourcesPath = "python/sources.toml"

// Sources is python/sources.toml: what the image's Python packages are
// resolved from.
type Sources struct {
	// Requirements are the URLs of upstream's own requirements files, each
	// https, at a full commit, with the Containerfile's ARGs as ${NAME}.
	Requirements []string `toml:"requirements"`
	// Extra are the requirements the app adds to upstream's, each with the
	// reason it is there.
	Extra []Extra `toml:"extra"`
	// LeaveOut are the packages upstream's requirements name that the
	// image does not install, each with the reason.
	LeaveOut []LeaveOut `toml:"leave_out"`
	// Drop are the packages a package of the set requires but never
	// imports, which the image does not install, each with the reason.
	Drop []Drop `toml:"drop"`
	// Build are the build backends the source releases need, which never
	// ship: the dependency group build.
	Build []string `toml:"build"`
}

// Extra is one requirement the app adds, and why.
type Extra struct {
	Requirement string `toml:"requirement"`
	Reason      string `toml:"reason"`
}

// packageName is a package's name, as a requirement starts with it.
var packageName = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9._-]*[A-Za-z0-9])?$`)

// LeaveOut is one package of upstream's that the image does not install,
// by its name, and why.
type LeaveOut struct {
	Name   string `toml:"name"`
	Reason string `toml:"reason"`
}

// Drop is one package another requires, by its name, that the image does
// not install, and why. uv never resolves it: pyproject.toml overrides it
// with a marker no platform meets.
type Drop struct {
	Name   string `toml:"name"`
	Reason string `toml:"reason"`
}

// ParseSources reads python/sources.toml. A key it does not know, a
// missing list, or an extra, a leave_out or a drop with no reason is an error,
// since a typo would otherwise drop or keep a requirement without a word.
func ParseSources(data []byte) (Sources, error) {
	var s Sources
	md, err := toml.Decode(string(data), &s)
	if err != nil {
		return Sources{}, fmt.Errorf("%s: %w", SourcesPath, err)
	}
	var errs []error
	if keys := md.Undecoded(); len(keys) > 0 {
		names := make([]string, 0, len(keys))
		for _, k := range keys {
			names = append(names, k.String())
		}
		errs = append(errs, fmt.Errorf("%s: unknown key(s) %s: it holds requirements, extra, leave_out, drop and build alone", SourcesPath, strings.Join(names, ", ")))
	}
	for _, key := range []string{"requirements", "extra", "leave_out", "drop", "build"} {
		if !md.IsDefined(key) {
			errs = append(errs, fmt.Errorf("%s: no %s: write %s = [] when there is none", SourcesPath, key, key))
		}
	}
	for i, e := range s.Extra {
		if strings.TrimSpace(e.Requirement) == "" || strings.TrimSpace(e.Reason) == "" {
			errs = append(errs, fmt.Errorf("%s: extra %d needs both a requirement and the reason it is there", SourcesPath, i+1))
		}
	}
	for i, l := range s.LeaveOut {
		if !packageName.MatchString(l.Name) || strings.TrimSpace(l.Reason) == "" {
			errs = append(errs, fmt.Errorf("%s: leave_out %d needs both a package's name and the reason it is left out", SourcesPath, i+1))
		}
	}
	for i, d := range s.Drop {
		if !packageName.MatchString(d.Name) || strings.TrimSpace(d.Reason) == "" {
			errs = append(errs, fmt.Errorf("%s: drop %d needs both a package's name and the reason it is dropped", SourcesPath, i+1))
		}
	}
	if err := errors.Join(errs...); err != nil {
		return Sources{}, err
	}
	return s, nil
}
