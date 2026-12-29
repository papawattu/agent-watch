package version

import (
	"os"
	"runtime/debug"
	"testing"

	"agent-watch/internal/testenv"
)

func TestMain(m *testing.M) { os.Exit(testenv.RunIsolated(m)) }

const rev = "0123456789abcdef0123456789abcdef01234567"

func build(module string, kv ...string) *debug.BuildInfo {
	bi := &debug.BuildInfo{Main: debug.Module{Version: module}}
	for i := 0; i < len(kv); i += 2 {
		bi.Settings = append(bi.Settings, debug.BuildSetting{Key: kv[i], Value: kv[i+1]})
	}
	return bi
}

// D230: the stamp, else what Go knows of the commit, else dev. Never a release number of its own.
func TestOf(t *testing.T) {
	clean := build("v0.0.0-20261228201518-0123456789ab", "vcs.revision", rev, "vcs.modified", "false")
	for name, c := range map[string]struct {
		v, commit string
		bi        *debug.BuildInfo
		want      Info
		line      string
	}{
		"stamped":           {"v0.2.0", rev, clean, Info{"v0.2.0", rev}, "aw v0.2.0 (commit " + rev + ")"},
		"later build":       {"v0.2.0-3-gabc1234-dirty", rev, nil, Info{"v0.2.0-3-gabc1234-dirty", rev}, "aw v0.2.0-3-gabc1234-dirty (commit " + rev + ")"},
		"stamp, no commit":  {"v0.2.0", "", clean, Info{"v0.2.0", rev}, "aw v0.2.0 (commit " + rev + ")"},
		"build info":        {"", "", clean, Info{"0123456", rev}, "aw 0123456 (commit " + rev + ")"},
		"build info, dirty": {"", "", build("(devel)", "vcs.revision", rev, "vcs.modified", "true"), Info{"0123456-dirty", rev}, "aw 0123456-dirty (commit " + rev + ")"},
		"no vcs":            {"", "", build("v9.9.9"), Info{"dev", ""}, "aw dev"},
		"no build info":     {"", "", nil, Info{"dev", ""}, "aw dev"},
	} {
		got := of(c.v, c.commit, c.bi)
		if got != c.want || got.String() != c.line {
			t.Errorf("%s: %+v %q, want %+v %q", name, got, got.String(), c.want, c.line)
		}
	}
}

// D258: a release, or dev. Never a commit hash.
func TestShort(t *testing.T) {
	for v, want := range map[string]string{
		"v0.2.0":                   "v0.2.0",
		"v0.2.0-dirty":             "v0.2.0*",
		"v0.2.0-3-gabc1234":        "v0.2.0+3",
		"v0.2.0-3-gabc1234-dirty":  "v0.2.0+3*",
		"v1.0.0-rc.1-12-g0123456a": "v1.0.0-rc.1+12",
		"v0.2.0-rc.1":              "v0.2.0-rc.1",
		"v0.2.0-rc.1-dirty":        "v0.2.0-rc.1*",
		"abc1234":                  "dev",
		"abc1234-dirty":            "dev*",
		"1234567":                  "dev",
		rev:                        "dev",
		"dev":                      "dev",
		"":                         "dev",
	} {
		if got := Short(v); got != want {
			t.Errorf("Short(%q) = %q, want %q", v, got, want)
		}
	}
}
