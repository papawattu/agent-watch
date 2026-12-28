package main

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
)

// version is vX.Y.Z, or vX.Y.Z-rc.N with rc > 0.
type version struct{ major, minor, patch, rc int }

var versionRE = regexp.MustCompile(`^v(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(?:-rc\.([1-9]\d*))?$`)

func parse(s string) (version, bool) {
	m := versionRE.FindStringSubmatch(s)
	if m == nil {
		return version{}, false
	}
	var n [4]int
	for i, d := range m[1:] {
		if d == "" {
			continue
		}
		var err error
		if n[i], err = strconv.Atoi(d); err != nil {
			return version{}, false
		}
	}
	return version{n[0], n[1], n[2], n[3]}, true
}

func (v version) String() string {
	s := fmt.Sprintf("v%d.%d.%d", v.major, v.minor, v.patch)
	if v.rc > 0 {
		s += fmt.Sprintf("-rc.%d", v.rc)
	}
	return s
}

// compare orders versions; a candidate comes before its final.
func compare(a, b version) int {
	key := func(v version) []int {
		final := 0
		if v.rc == 0 {
			final = 1
		}
		return []int{v.major, v.minor, v.patch, final, v.rc}
	}
	return slices.Compare(key(a), key(b))
}

// newest is the highest of the versions that keep accepts.
func newest(vs []version, keep func(version) bool) (version, bool) {
	var best version
	found := false
	for _, v := range vs {
		if keep(v) && (!found || compare(v, best) > 0) {
			best, found = v, true
		}
	}
	return best, found
}

func anyVersion(version) bool { return true }
func isFinal(v version) bool  { return v.rc == 0 }

// choose is the version to release: the one given, or the bump of the newest final release. It
// may be one of the tags, which is then a release to finish.
func choose(given, bump string, tags []version) (version, error) {
	var v version
	switch {
	case given != "" && bump != "":
		return v, errors.New("give VERSION or BUMP, not both")
	case given != "":
		var ok bool
		if v, ok = parse(given); !ok {
			return v, fmt.Errorf("VERSION=%s: want vX.Y.Z or vX.Y.Z-rc.N, for example v0.2.0", given)
		}
		if slices.Contains(tags, v) {
			return v, nil
		}
	case bump == "minor", bump == "patch":
		last, ok := newest(tags, isFinal)
		if !ok {
			return v, errors.New("there is no release yet to count from: give VERSION=vX.Y.Z (docs/RELEASING.md)")
		}
		v = version{last.major, last.minor, last.patch + 1, 0}
		if bump == "minor" {
			v = version{last.major, last.minor + 1, 0, 0}
		}
	case bump != "":
		return v, fmt.Errorf("BUMP=%s: want minor or patch", bump)
	default:
		return v, errors.New("give BUMP=minor, BUMP=patch or VERSION=vX.Y.Z[-rc.N] (docs/RELEASING.md)")
	}
	if last, ok := newest(tags, anyVersion); ok && compare(v, last) <= 0 {
		return v, fmt.Errorf("%s is not higher than the newest tag, %s", v, last)
	}
	return v, nil
}

// previous is the release that v's notes begin after: for a final the last final, so that it has
// all its candidates had, and for a candidate the last release of either kind.
func previous(v version, tags []version) (version, bool) {
	return newest(tags, func(t version) bool { return compare(t, v) < 0 && (v.rc > 0 || t.rc == 0) })
}
