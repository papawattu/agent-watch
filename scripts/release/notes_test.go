package main

import (
	"strings"
	"testing"
)

func TestNotes(t *testing.T) {
	const m1, m2 = "Merge T-1: One (aw/b/T-1)", "Merge T-2: Two (v2) (aw/b/T-2)"
	for name, c := range map[string]struct {
		subjects string // oldest first; ^ marks one that a merge brought in
		want     string
	}{
		"tasks and direct": {"^T-1: work|" + m1 + "|fix a typo|" + m2 + "|Merge pull request #3 from a/b",
			"## Tasks\n\n- T-1: One\n- T-2: Two (v2)\n\n## Other commits\n\n- fix a typo (c2)\n- Merge pull request #3 from a/b (c4)\n"},
		"reverted":             {m1 + "|" + m2 + "|Revert \"" + m1 + "\"", "## Tasks\n\n- T-2: Two (v2)\n"},
		"re-applied by aw":     {m1 + "|Revert \"" + m1 + "\"|Reapply T-1: One (revert abc1234)", "## Tasks\n\n- T-1: One\n"},
		"revert of the revert": {m1 + "|Revert \"" + m1 + "\"|Revert \"Revert \"" + m1 + "\"\"", "## Tasks\n\n- T-1: One\n"},
		"re-applied by git":    {m1 + "|Revert \"" + m1 + "\"|Reapply \"" + m1 + "\"", "## Tasks\n\n- T-1: One\n"},
		"re-apply reverted": {m1 + "|Revert \"" + m1 + "\"|Reapply T-1: One (revert abc1234)|Revert \"Reapply T-1: One (revert abc1234)\"|" + m2,
			"## Tasks\n\n- T-2: Two (v2)\n"},
		"that revert reverted": {m1 + "|Revert \"" + m1 + "\"|Reapply T-1: One (revert abc1234)|Revert \"Reapply T-1: One (revert abc1234)\"|Reapply \"Reapply T-1: One (revert abc1234)\"",
			"## Tasks\n\n- T-1: One\n"},
		"three nested reverts": {m1 + "|Revert \"" + m1 + "\"|Revert \"Revert \"" + m1 + "\"\"|Revert \"Revert \"Revert \"" + m1 + "\"\"\"|" + m2,
			"## Tasks\n\n- T-2: Two (v2)\n"},
		"git's re-apply reverted": {m1 + "|Revert \"" + m1 + "\"|Reapply \"" + m1 + "\"|Revert \"Reapply \"" + m1 + "\"\"|" + m2,
			"## Tasks\n\n- T-2: Two (v2)\n"},
		"a title in quotes":       {"Merge T-5: say \"no\" (aw/b/T-5)|Merge T-6: say \"yes\" (aw/b/T-6)|Revert \"Merge T-6: say \"yes\" (aw/b/T-6)\"", "## Tasks\n\n- T-5: say \"no\"\n"},
		"fixed after a revert":    {m1 + "|Revert \"" + m1 + "\"|^T-1: fix|" + m1, "## Tasks\n\n- T-1: One\n"},
		"fixed after two":         {m1 + "|Revert \"" + m1 + "\"|" + m1 + "|Revert \"" + m1 + "\"|^T-1: fix|" + m1, "## Tasks\n\n- T-1: One\n"},
		"that one reverted":       {m1 + "|Revert \"" + m1 + "\"|" + m1 + "|Revert \"" + m1 + "\"|" + m2, "## Tasks\n\n- T-2: Two (v2)\n"},
		"merged twice":            {m1 + "|" + m1, "## Tasks\n\n- T-1: One\n"},
		"second one reverted":     {m1 + "|" + m1 + "|Revert \"" + m1 + "\"", "## Tasks\n\n- T-1: One\n"},
		"released, then reverted": {"Revert \"" + m1 + "\"", "## Taken out again\n\n- T-1: One\n"},
		"and put back":            {"Revert \"" + m1 + "\"|Reapply T-1: One (revert abc1234)", "\n"},
		"reverted on a branch":    {m1 + "|^Revert \"" + m1 + "\"|" + m2, "## Tasks\n\n- T-2: Two (v2)\n"},
		"merged into a branch":    {"^" + m1 + "|" + m2, "## Tasks\n\n- T-2: Two (v2)\n"},
		"another revert":          {"Revert \"fix a typo\"", "## Other commits\n\n- Revert \"fix a typo\" (c0)\n"},
		"not markup": {"Merge T-4: show <loop> of @someone, `a <b> @c` (aw/b/T-4)",
			"## Tasks\n\n- T-4: show &lt;loop> of @" + zeroWidthSpace + "someone, `a <b> @c`\n"},
	} {
		var cs []commit
		for i, s := range strings.Split(c.subjects, "|") {
			s, side := strings.CutPrefix(s, "^")
			cs = append(cs, commit{"c" + string(rune('0'+i)), s, !side})
		}
		if got := gather(cs).markdown(""); got != c.want {
			t.Errorf("%s:\n%q\nwant\n%q", name, got, c.want)
		}
	}
	if got := gather([]commit{{"c0", m1, true}}).markdown("\nUpgrade: run <x>.\n\n"); got != "Upgrade: run <x>.\n\n## Tasks\n\n- T-1: One\n" {
		t.Errorf("with the human's text: %q", got)
	}
}
