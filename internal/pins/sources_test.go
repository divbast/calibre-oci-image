// SPDX-License-Identifier: GPL-3.0-only
// SPDX-FileCopyrightText: 2026 Aryan Ameri <github@aryan.ameri.coffee>

package pins

import (
	"slices"
	"strings"
	"testing"
)

func TestParseSources(t *testing.T) {
	t.Parallel()
	const text = `requirements = ["https://example.com/${APP_COMMIT}/requirements.txt"]
extra = [{ requirement = "psycopg2>=2.9.5", reason = "PostgreSQL support the image enables" }]
leave_out = [{ name = "PyDrive2", reason = "Google Drive support is not in the image" }]
build = ["setuptools", "wheel"]
`
	s, err := ParseSources([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Requirements) != 1 || len(s.Extra) != 1 || s.Extra[0].Requirement != "psycopg2>=2.9.5" ||
		len(s.LeaveOut) != 1 || s.LeaveOut[0].Name != "PyDrive2" || !slices.Equal(s.Build, []string{"setuptools", "wheel"}) {
		t.Errorf("ParseSources() = %+v", s)
	}
	// Each mistake that would drop a requirement without a word is refused
	for name, tt := range map[string]struct{ text, want string }{
		"unknown-key":   {text + "extras = []\n", "unknown key(s) extras"},
		"unknown-field": {"requirements = []\nbuild = []\nleave_out = []\nextra = [{ requirement = \"x\", reason = \"y\", why = \"z\" }]\n", "extra.why"},
		"missing-list":  {"requirements = []\nextra = []\nleave_out = []\n", "no build"},
		"no-leave-out":  {"requirements = []\nextra = []\nbuild = []\n", "no leave_out"},
		"no-reason":     {"requirements = []\nbuild = []\nleave_out = []\nextra = [{ requirement = \"x\" }]\n", "reason"},
		"leave-out-why": {"requirements = []\nbuild = []\nextra = []\nleave_out = [{ name = \"x\" }]\n", "leave_out 1 needs"},
		"leave-out-bad": {"requirements = []\nbuild = []\nextra = []\nleave_out = [{ name = \"x>=1\", reason = \"y\" }]\n", "leave_out 1 needs"},
		"not-toml":      {"requirements = [\n", "sources.toml"},
	} {
		if _, err := ParseSources([]byte(tt.text)); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: ParseSources() = %v; want an error naming %q", name, err, tt.want)
		}
	}
}
