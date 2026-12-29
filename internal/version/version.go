// Package version says which build of aw this is. The git tag is the only source of the number:
// make build stamps it in, and nothing in the source names a release (D230).
package version

import (
	"regexp"
	"runtime/debug"
	"strings"
)

// Set by make build, with -ldflags -X: git describe's words and the full commit.
var stamped, stampedCommit string

// Info is a build's version and the full commit it was made from ("" when not known).
type Info struct{ Version, Commit string }

// Get is this binary's version: a tag (v0.2.0), a later build (v0.2.0-3-gabc1234, with -dirty when
// files were changed), the commit when there is no tag or no stamp, or dev when nothing is known.
func Get() Info {
	bi, _ := debug.ReadBuildInfo()
	return of(stamped, stampedCommit, bi)
}

// of doesn't use the build info's module version: Go makes up v0.0.0-<date>-<commit> for it.
func of(v, commit string, bi *debug.BuildInfo) Info {
	var rev string
	modified := false
	if bi != nil {
		for _, s := range bi.Settings {
			switch s.Key {
			case "vcs.revision":
				rev = s.Value
			case "vcs.modified":
				modified = s.Value == "true"
			}
		}
	}
	if commit == "" {
		commit = rev
	}
	if v == "" && rev != "" {
		v = rev[:min(7, len(rev))]
		if modified {
			v += "-dirty"
		}
	}
	if v == "" {
		v = "dev"
	}
	return Info{v, commit}
}

// String is what aw --version prints.
func (i Info) String() string {
	if i.Commit == "" {
		return "aw " + i.Version
	}
	return "aw " + i.Version + " (commit " + i.Commit + ")"
}

var release = regexp.MustCompile(`^v\d`)

var later = regexp.MustCompile(`-(\d+)-g[0-9a-f]+$`)

// Short names the release and never the commit, for the TUI's header (D258): v0.2.0-3-gabc1234-dirty
// is v0.2.0+3*, 3 commits after v0.2.0 and with changed files. A build with no release to name is dev.
func Short(v string) string {
	v, dirty := strings.CutSuffix(v, "-dirty")
	if release.MatchString(v) {
		v = later.ReplaceAllString(v, "+$1")
	} else {
		v = "dev"
	}
	if dirty {
		v += "*"
	}
	return v
}
