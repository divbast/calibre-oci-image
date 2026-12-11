// SPDX-License-Identifier: GPL-3.0-only
// SPDX-FileCopyrightText: 2026 Aryan Ameri <github@aryan.ameri.coffee>

package pins

import (
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
)

// TestPyproject checks pyproject.toml reads back as uv reads it: the
// dependencies in order, markers and quotes kept, the build group,
// requires-python the image's minor, and every resolve held back 3 days,
// for the image's platform alone.
func TestPyproject(t *testing.T) {
	t.Parallel()
	deps := []string{"six==1.17.0", `requests>=2 ; python_version >= "3.8"`, `odd\name`}
	data, err := Pyproject(&Project{Python: "3.15", Dependencies: deps, Build: []string{"setuptools"}, Drop: []string{"nose"}})
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Project struct {
			Name           string   `toml:"name"`
			RequiresPython string   `toml:"requires-python"`
			Dependencies   []string `toml:"dependencies"`
		} `toml:"project"`
		Groups map[string][]string `toml:"dependency-groups"`
		Tool   struct {
			UV struct {
				Package      bool     `toml:"package"`
				ExcludeNewer string   `toml:"exclude-newer"`
				Environments []string `toml:"environments"`
				Overrides    []string `toml:"override-dependencies"`
			} `toml:"uv"`
		} `toml:"tool"`
	}
	if _, err := toml.Decode(string(data), &got); err != nil {
		t.Fatalf("pyproject.toml is no TOML: %v\n%s", err, data)
	}
	if strings.Join(got.Project.Dependencies, "|") != strings.Join(deps, "|") {
		t.Errorf("dependencies = %q, want %q", got.Project.Dependencies, deps)
	}
	if got.Project.RequiresPython != "==3.15.*" || got.Groups["build"][0] != "setuptools" || got.Tool.UV.Package ||
		got.Tool.UV.ExcludeNewer != "3 days" || len(got.Tool.UV.Environments) != 1 || got.Tool.UV.Environments[0] != Environments ||
		len(got.Tool.UV.Overrides) != 1 || got.Tool.UV.Overrides[0] != "nose ; sys_platform == 'never'" {
		t.Errorf("pyproject.toml =\n%s", data)
	}
	if _, err := Pyproject(&Project{Python: "3.15", Dependencies: []string{"six\n"}}); err == nil {
		t.Error("Pyproject() took a requirement with a newline")
	}
}
