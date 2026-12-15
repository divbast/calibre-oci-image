// SPDX-License-Identifier: GPL-3.0-only
// SPDX-FileCopyrightText: 2026 Aryan Ameri <github@aryan.ameri.coffee>

package pins

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// UV runs uv on a project directory.
type UV struct {
	// Path is the uv to run: "uv" finds the one on PATH, mise's.
	Path string
	// Env is added to the environment uv inherits.
	Env []string
}

// Lock runs uv lock in dir, which resolves pyproject.toml into uv.lock,
// keeping every version the uv.lock already there allows. A set uv cannot
// resolve fails with uv's own message.
func (u UV) Lock(ctx context.Context, dir string) error {
	return u.run(ctx, dir, "lock", "--quiet")
}

// Check runs uv lock --check --offline in dir: uv.lock must be what
// pyproject.toml resolves to, read from the recorded lock alone.
func (u UV) Check(ctx context.Context, dir string) error {
	return u.run(ctx, dir, "lock", "--check", "--offline", "--quiet")
}

// Export runs uv export in dir, from its uv.lock alone, with no network,
// and returns the requirements it writes, one name==version a line, with
// the marker uv gives it, and no hashes: what is installed, of the groups
// args name.
func (u UV) Export(ctx context.Context, dir string, args ...string) ([]byte, error) {
	return u.output(ctx, dir, append([]string{
		"export", "--frozen", "--offline", "--quiet", "--no-emit-project", "--no-hashes", "--no-annotate", "--no-header",
		"--format", "requirements.txt",
	}, args...)...)
}

func (u UV) run(ctx context.Context, dir string, args ...string) error {
	_, err := u.output(ctx, dir, args...)
	return err
}

// output runs uv with args in dir, and returns what it writes to stdout.
func (u UV) output(ctx context.Context, dir string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, u.Path, args...) //nolint:gosec // G204: uv, with this package's own arguments
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), u.Env...)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("uv %s: %w\n%s", strings.Join(args, " "), err, strings.TrimSpace(errOut.String()+out.String()))
	}
	return out.Bytes(), nil
}
