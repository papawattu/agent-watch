package config

import (
	"strings"
	"testing"
)

// D215: [review] sections picks the digest's process sections: all by default, [] for none.
func TestReviewConfig(t *testing.T) {
	for doc, want := range map[string]string{
		"": "mail,wakes,orchestration,reviews",
		"[review]\nsections = [\"wakes\", \"mail\"]\n": "wakes,mail",
		"[review]\nsections = []\n":                    "",
	} {
		if got := strings.Join(*parse(t, doc).Review.Sections, ","); got != want {
			t.Errorf("%q: %q, want %q", doc, got, want)
		}
	}
	for doc, want := range map[string]string{
		"[review]\nsections = [\"tokens\"]\n": "review: sections: \"tokens\" is not one of mail, wakes, orchestration, reviews",
		"[review]\nwindow = \"7d\"\n":         "unknown keys: review.window",
	} {
		if _, err := Parse([]byte(doc), personas(t)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: want %q, got %v", doc, want, err)
		}
	}
}
