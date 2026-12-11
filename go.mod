// SPDX-License-Identifier: GPL-3.0-only
// SPDX-FileCopyrightText: 2026 Aryan Ameri <github@aryan.ameri.coffee>

module github.com/divbast/calibre-oci-image

go 1.27.4

require (
	// divbast-pins reads python/sources.toml, which people edit, and must
	// refuse a key it does not know; the standard library has no TOML
	// reader. It is the reader divbast/ci's apt lock uses, at the same
	// version, and only that tool imports it, never the image's command.
	github.com/BurntSushi/toml v1.6.0
	github.com/divbast/ci v0.0.0-00010101000000-000000000000
)

// The harness and the contract suite, from the checkout of divbast/ci that
// just setup makes at the commit the workflows pin
replace github.com/divbast/ci => ./.ci
