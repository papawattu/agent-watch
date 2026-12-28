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
	if r := parse(t, "").Review; r.Enabled != nil { // D219: on in auto mode only
		t.Errorf("enabled by default: %v", *r.Enabled)
	}
	if r := parse(t, "[review]\nenabled = false\n").Review; r.Enabled == nil || *r.Enabled || len(*r.Sections) != 4 {
		t.Errorf("enabled = false: %+v", r)
	}
	for doc, want := range map[string]string{
		"[schedule.review]\nevery = \"1h\"\nrun = \"x\"\n": "review is the built-in weekly self-review",
		"[review]\nsections = [\"tokens\"]\n":              "review: sections: \"tokens\" is not one of mail, wakes, orchestration, reviews",
		"[review]\nwindow = \"7d\"\n":                      "unknown keys: review.window",
	} {
		if _, err := Parse([]byte(doc), personas(t)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: want %q, got %v", doc, want, err)
		}
	}
}
