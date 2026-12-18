// SPDX-License-Identifier: GPL-3.0-only
// SPDX-FileCopyrightText: 2026 Aryan Ameri <github@aryan.ameri.coffee>

package pins

import "testing"

// TestCaps guards the filtering rules: lower bounds are dropped, a marker
// the image does not meet or an extra nobody asks for gives no cap, and
// equal clauses are merged once. -check cannot catch a change to them,
// as it compares the tool with itself.
func TestCaps(t *testing.T) {
	t.Parallel()
	askers := []Asker{
		{Name: "comicapi", Version: "3.2.0", Requires: []string{"pycountry (>=20.7.3,<23.0.0)", "pillow>=9", "tomli<3 ; python_version < '3.9'"}},
		{Name: "other", Version: "1.0", Requires: []string{"pycountry<23.0", "extra-only<2 ; extra == 'x'"}},
	}
	caps, err := Caps(askers, DistEnvs("3.15.3"))
	if err != nil {
		t.Fatal(err)
	}
	if got := caps["pycountry"].Spec; got != "<23.0.0" {
		t.Errorf("pycountry's cap is %q, want <23.0.0, once", got)
	}
	if len(caps) != 1 {
		t.Errorf("caps are %v: a lower bound, a marker the image does not meet and an extra are no caps", caps)
	}
}
