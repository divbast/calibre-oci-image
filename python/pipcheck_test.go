// SPDX-License-Identifier: GPL-3.0-only
// SPDX-FileCopyrightText: 2026 Aryan Ameri <github@aryan.ameri.coffee>

// Package python tests pip_check.py, which the Containerfile's deps stage
// runs on the app's venv, with the host's python3 and a stand-in for pip
// that prints what it is told and exits with the code it is told.
package python

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// pyproject drops nose, as the image's does.
const pyproject = `[tool.uv]
override-dependencies = [
    "nose ; sys_platform == 'never'",
]
`

// TestPipCheck runs pip_check.py on each answer pip check can give, and
// checks which pass.
func TestPipCheck(t *testing.T) {
	t.Parallel()
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Fatalf("the test runs pip_check.py with the host's python3, which mise.toml pins: %v", err)
	}
	dir := t.TempDir()
	project := filepath.Join(dir, "pyproject.toml")
	if err = os.WriteFile(project, []byte(pyproject), 0o600); err != nil {
		t.Fatal(err)
	}
	// pip stands in for pip: it prints its first argument and exits with
	// its second
	pip := filepath.Join(dir, "pip.py")
	if err = os.WriteFile(pip, []byte("import sys\nsys.stdout.write(sys.argv[1])\nsys.exit(int(sys.argv[2]))\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, tt := range map[string]struct {
		out  string
		code int
		pass bool
	}{
		"clean":               {"No broken requirements found.\n", 0, true},
		"dropped-missing":     {"goodreads 0.3.2 requires nose, which is not installed.\n", 1, true},
		"dropped-other-case":  {"goodreads 0.3.2 requires Nose, which is not installed.\n", 1, true},
		"other-missing":       {"goodreads 0.3.2 requires rauth, which is not installed.\n", 1, false},
		"dropped-and-other":   {"goodreads 0.3.2 requires nose, which is not installed.\nx 1 requires y, which is not installed.\n", 1, false},
		"version-conflict":    {"x 1 has requirement y>2, but you have y 1.\n", 1, false},
		"empty-failing":       {"", 1, false},
		"empty-passing":       {"", 0, false},
		"exit-0-with-missing": {"goodreads 0.3.2 requires nose, which is not installed.\n", 0, false},
		"dropped-but-exit-2":  {"goodreads 0.3.2 requires nose, which is not installed.\n", 2, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cmd := exec.CommandContext(t.Context(), py, "-I", "-B", "pip_check.py", project, py, "-I", pip, tt.out, strconv.Itoa(tt.code)) //nolint:gosec // G204: the package's own script, on the test's fixtures
			var out, errs strings.Builder
			cmd.Stdout, cmd.Stderr = &out, &errs
			runErr := cmd.Run()
			if (runErr == nil) != tt.pass || out.String() != tt.out {
				t.Errorf("pip_check.py = %v, stdout %q, stderr %q; want passing %v, and pip's own output", runErr, out.String(), errs.String(), tt.pass)
			}
			if !tt.pass && !strings.Contains(errs.String(), "ERROR: pip check:") {
				t.Errorf("stderr %q; want the failure named", errs.String())
			}
		})
	}
}
