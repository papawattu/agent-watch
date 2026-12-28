package main

import (
	"os"
	"slices"
	"strings"
	"testing"

	"agent-watch/internal/testenv"
)

func TestMain(m *testing.M) { os.Exit(testenv.RunIsolated(m)) }

func versions(t *testing.T, names string) []version {
	t.Helper()
	var vs []version
	for _, s := range strings.Fields(names) {
		v, ok := parse(s)
		if !ok || v.String() != s {
			t.Fatalf("parse(%q) = %v, %v", s, v, ok)
		}
		vs = append(vs, v)
	}
	return vs
}

func TestParseAndOrder(t *testing.T) {
	want := versions(t, "v0.1.9 v0.1.10 v0.2.0-rc.1 v0.2.0-rc.2 v0.2.0-rc.10 v0.2.0 v0.2.1-rc.1 v0.10.0 v1.0.0-rc.1 v1.0.0")
	got := slices.Clone(want)
	slices.Reverse(got)
	slices.SortFunc(got, compare)
	if !slices.Equal(got, want) {
		t.Errorf("order: %v, want %v", got, want)
	}
	for _, s := range []string{"", "0.2.0", "v0.2", "v0.2.0.1", "v0.02.0", "v0.2.0-rc", "v0.2.0-rc.0", "v0.2.0-rc1", "v0.2.0-beta.1", "v0.2.0-3-gabc1234", "v0.2.0 ", "v99999999999999999999.0.0"} {
		if v, ok := parse(s); ok {
			t.Errorf("parse(%q) = %v", s, v)
		}
	}
}

func TestChoose(t *testing.T) {
	for _, c := range []struct{ given, bump, tags, want, fails string }{
		{"", "minor", "v0.1.0 v0.2.3", "v0.3.0", ""},
		{"", "patch", "v0.2.3 v0.1.0", "v0.2.4", ""},
		{"", "patch", "v0.9.9 v0.10.0", "v0.10.1", ""},
		{"", "minor", "v0.2.0 v0.3.0-rc.1 v0.3.0-rc.2", "v0.3.0", ""}, // the candidate's final
		{"", "patch", "v0.2.0 v0.3.0-rc.1", "", "v0.2.1 is not higher than the newest tag, v0.3.0-rc.1"},
		{"", "minor", "v0.2.0 v1.0.0-rc.1", "", "not higher"},
		{"", "minor", "", "", "give VERSION"},
		{"", "patch", "v0.2.0-rc.1", "", "give VERSION"},
		{"", "major", "v0.2.0", "", "want minor or patch"},
		{"", "", "v0.2.0", "", "BUMP=minor"},
		{"v0.3.0", "minor", "v0.2.0", "", "not both"},
		{"v0.2.0", "", "", "v0.2.0", ""},
		{"v0.2.0-rc.1", "", "", "v0.2.0-rc.1", ""},
		{"v0.2.0", "", "v0.2.0-rc.2", "v0.2.0", ""},
		{"v1.0.0", "", "v0.2.0", "v1.0.0", ""},
		{"v0.2.0", "", "v0.2.0 v0.3.0", "v0.2.0", ""}, // to finish; run looks at its commit
		{"v0.1.9", "", "v0.2.0", "", "v0.1.9 is not higher than the newest tag, v0.2.0"},
		{"v0.2.0-rc.3", "", "v0.2.0", "", "not higher"},
		{"0.2.0", "", "", "", "want vX.Y.Z"},
	} {
		v, err := choose(c.given, c.bump, versions(t, c.tags))
		switch {
		case c.fails != "":
			if err == nil || !strings.Contains(err.Error(), c.fails) {
				t.Errorf("%+v: %v, %v", c, v, err)
			}
		case err != nil || v.String() != c.want:
			t.Errorf("%+v: %v, %v", c, v, err)
		}
	}
}

func TestPrevious(t *testing.T) {
	const tags = "v0.1.0 v0.2.0-rc.1 v0.2.0 v0.3.0-rc.1 v0.3.0-rc.2"
	for v, want := range map[string]string{
		"v0.3.0": "v0.2.0", "v0.3.0-rc.3": "v0.3.0-rc.2", "v0.3.0-rc.1": "v0.2.0", "v0.2.0": "v0.1.0", "v0.1.0": "",
	} {
		got, ok := previous(versions(t, v)[0], versions(t, tags))
		if ok != (want != "") || ok && got.String() != want {
			t.Errorf("previous(%s) = %v, %v, want %q", v, got, ok, want)
		}
	}
}
