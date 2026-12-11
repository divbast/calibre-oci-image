// SPDX-License-Identifier: GPL-3.0-only
// SPDX-FileCopyrightText: 2026 Aryan Ameri <github@aryan.ameri.coffee>

// Package imports imports, in the image, every top-level module of every
// distribution installed in the app's venv, so a set of packages that
// cannot import together fails the pull request, not the app at run time.
// The list comes from each distribution's RECORD in /app/venv, which is
// what uv.lock installed. imports.py does the work, run by the venv's own
// Python under the contract's confinement with no network; the unit tests
// run it with the host's python3 against fixture site directories, and see
// each way it can fail fail.
//
// With IMAGE unset there is no image, and TestImports skips.
package imports

import (
	_ "embed"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/divbast/ci/harness"
)

//go:embed imports.py
var script string

// tmpfsSize is the /tmp the contract gives the image, as the acceptance
// suite runs it.
const tmpfsSize = "2g"

// venvPython is the Python the app runs on, in the venv the build makes.
const venvPython = "/app/venv/bin/python"

// imported is the line imports.py ends on when every module imported.
var imported = regexp.MustCompile(`(?m)^imported \d+ modules from \d+ distributions\n\z`)

// TestImports imports every module the venv's distributions install, in
// the image, and fails naming each that does not import and its
// distribution.
func TestImports(t *testing.T) {
	t.Parallel()
	image := os.Getenv("IMAGE")
	if image == "" {
		t.Skip("IMAGE is unset, so there is no image to test: just acceptance sets it, and ENGINE, to the image just build wrote")
	}
	e, err := harness.EngineFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	res, err := e.Run(t.Context(), t, &harness.RunSpec{
		Image: image, Network: "none", Confine: harness.Contract(tmpfsSize),
		// -OO, as the image's ENTRYPOINT runs the app, and as the build
		// compiled the venv's bytecode: a module that needs its docstrings
		// or asserts fails here as it would in the app
		Entrypoint: []string{venvPython}, Args: []string{"-I", "-OO", "-c", script},
	})
	if err != nil {
		t.Fatal(err)
	}
	checks := harness.NewChecks(t)
	harness.Equal(checks, "the venv's Python exits 0", 0, res.Code)
	checks.True("every module imports", imported.Match(res.Stdout), string(res.Stdout))
	checks.True("nothing on stderr", len(res.Stderr) == 0, string(res.Stderr))
}

// site writes a site directory holding files, by path, and a RECORD for
// each distribution in records, listing its paths.
func site(t *testing.T, files map[string]string, records map[string][]string) string {
	t.Helper()
	dir := t.TempDir()
	write := func(path, text string) {
		full := filepath.Join(dir, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for path, text := range files {
		write(path, text)
	}
	for dist, paths := range records {
		var rows strings.Builder
		for _, p := range paths {
			rows.WriteString(p + ",sha256=x,1\n")
		}
		write(dist+".dist-info/RECORD", rows.String())
	}
	return dir
}

// python runs imports.py with the host's python3 on args, and returns its
// exit code and stdout.
func python(t *testing.T, args ...string) (code int, stdout string) {
	t.Helper()
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Fatalf("the unit tests run imports.py with the host's python3, which mise.toml pins: %v", err)
	}
	cmd := exec.CommandContext(t.Context(), py, append([]string{"-I", "-B", "-c", script}, args...)...) //nolint:gosec // G204: the package's own script, on the test's fixtures
	var out, errs strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &errs
	if err = cmd.Run(); err != nil {
		code = -1
		if exit, ok := err.(*exec.ExitError); ok { //nolint:errorlint // Run returns an *exec.ExitError itself, never wrapped
			code = exit.ExitCode()
		}
	}
	if errs.Len() > 0 {
		t.Errorf("stderr: %s", errs.String())
	}
	return code, out.String()
}

// fixture is a site with two distributions: good installs a package, a
// module and an extension module, beside a script, a .pth file, bytecode
// and its own metadata, none of which is a module; bad installs a module
// that fails to import.
func fixture(t *testing.T) string {
	t.Helper()
	return site(t, map[string]string{
		"goodpkg/__init__.py": "",
		"goodpkg/sub.py":      "",
		"goodmod.py":          "VALUE = 1\n",
		"brokenmod.py":        "import no_such_module_anywhere\n",
	}, map[string][]string{
		"good_dist-1.0": {
			"goodpkg/__init__.py", "goodpkg/sub.py", "goodmod.py", "goodext.abi3.so",
			"__pycache__/goodmod.cpython-315.pyc", "../../bin/good-tool", "good.pth", "good_dist-1.0.dist-info/METADATA",
		},
		"bad_dist-2.0": {"brokenmod.py", "bad_dist-2.0.dist-info/RECORD"},
	})
}

// TestListsModules checks the modules imports.py finds, and the
// distribution each is from.
func TestListsModules(t *testing.T) {
	t.Parallel()
	code, out := python(t, "--list", fixture(t))
	if want := "brokenmod bad_dist\ngoodext good_dist\ngoodmod good_dist\ngoodpkg good_dist\n"; code != 0 || out != want {
		t.Errorf("--list = %d, %q; want 0, %q", code, out, want)
	}
}

// TestNamesFailures checks a module that does not import fails the run,
// named with its distribution and the error, while the rest import.
func TestNamesFailures(t *testing.T) {
	t.Parallel()
	dir := site(t, map[string]string{"goodmod.py": "", "brokenmod.py": "import no_such_module_anywhere\n"},
		map[string][]string{"good_dist-1.0": {"goodmod.py"}, "bad_dist-2.0": {"brokenmod.py"}})
	code, out := python(t, dir)
	want := "brokenmod (bad_dist): ModuleNotFoundError: No module named 'no_such_module_anywhere'\n1 of 2 modules failed to import\n"
	if code != 1 || out != want {
		t.Errorf("imports.py = %d, %q; want 1, %q", code, out, want)
	}
	code, out = python(t, site(t, map[string]string{"goodmod.py": ""}, map[string][]string{"good_dist-1.0": {"goodmod.py"}}))
	if code != 0 || !imported.MatchString(out) {
		t.Errorf("imports.py on a site that imports = %d, %q; want 0 and the count", code, out)
	}
}
