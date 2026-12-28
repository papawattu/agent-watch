package main

import (
	"regexp"
	"strings"
)

// commit is one commit since the last release. onMain is false for those a merge brought in.
type commit struct {
	sha, subject string
	onMain       bool
}

type task struct{ id, title string }

// notes is what a release has: tasks merged, tasks of earlier releases taken out, and what went
// onto main without a task.
type notes struct {
	tasks, reverted []task
	direct          []commit
}

// The subjects aw merge writes, for a merge and for one put back after a revert, and what git puts
// around a subject: Revert "…", and from 2.43 on Reapply "…" for a revert of a revert.
var (
	mergeRE   = regexp.MustCompile(`^Merge (T-\d+): (.*)$`)
	reapplyRE = regexp.MustCompile(`^Reapply (T-\d+): (.*)$`)
	aroundRE  = regexp.MustCompile(`^(Revert|Reapply) "(.*)"$`)
	branchRE  = regexp.MustCompile(` \((?:revert )?[^\s()]+\)$`) // the branch, or what was reverted
)

// shipped reads a subject about a task: by is 1 when the commit puts it in, -1 when it takes it out.
// Each Revert around the subject turns that round; Reapply is two of them. bare is a merge with
// nothing around it.
func shipped(subject string) (t task, by int, bare bool) {
	by, bare = 1, true
	for m := aroundRE.FindStringSubmatch(subject); m != nil; m = aroundRE.FindStringSubmatch(subject) {
		if m[1] == "Revert" {
			by = -by
		}
		subject, bare = m[2], false
	}
	m := mergeRE.FindStringSubmatch(subject)
	if m == nil {
		m, bare = reapplyRE.FindStringSubmatch(subject), false
	}
	if m == nil {
		return task{}, 0, false
	}
	return task{m[1], branchRE.ReplaceAllString(m[2], "")}, by, bare
}

// gather sorts commits, oldest first. It counts merges and reverts per task: a task merged twice
// and reverted once still ships, and one merged before these commits and reverted in them is out.
func gather(commits []commit) notes {
	var n notes
	count := map[string]int{}
	titles := map[string]string{}
	var order []string
	for _, c := range commits {
		t, by, bare := shipped(c.subject)
		switch {
		case by == 0 && c.onMain:
			n.direct = append(n.direct, c)
		case by == 0, bare && !c.onMain: // a branch's own commits, and a merge into it
		default:
			if _, seen := count[t.id]; !seen {
				order = append(order, t.id)
			}
			count[t.id] += by
			titles[t.id] = t.title
		}
	}
	for _, id := range order {
		switch t := (task{id, titles[id]}); {
		case count[id] > 0:
			n.tasks = append(n.tasks, t)
		case count[id] < 0:
			n.reverted = append(n.reverted, t)
		}
	}
	return n
}

// markdown is the release's text: the human's own words first.
func (n notes) markdown(own string) string {
	var parts []string
	if own = strings.TrimSpace(own); own != "" {
		parts = append(parts, own)
	}
	section := func(title string, lines []string) {
		if len(lines) > 0 {
			parts = append(parts, "## "+title+"\n\n"+strings.Join(lines, "\n"))
		}
	}
	list := func(ts []task) (lines []string) {
		for _, t := range ts {
			lines = append(lines, "- "+t.id+": "+plain(t.title))
		}
		return lines
	}
	section("Tasks", list(n.tasks))
	section("Taken out again", list(n.reverted))
	var direct []string
	for _, c := range n.direct {
		direct = append(direct, "- "+plain(c.subject)+" ("+c.sha[:min(7, len(c.sha))]+")")
	}
	section("Other commits", direct)
	return strings.Join(parts, "\n\n") + "\n"
}

const zeroWidthSpace = "\xe2\x80\x8b"

// plain keeps GitHub from reading a title as more than text: <loop> would vanish as a tag, and
// @name would notify whoever has that name. What is in backquotes is text already.
func plain(s string) string {
	parts := strings.Split(s, "`")
	for i := range parts {
		if i%2 == 0 || i == len(parts)-1 {
			parts[i] = strings.NewReplacer("<", "&lt;", "@", "@"+zeroWidthSpace).Replace(parts[i])
		}
	}
	return strings.Join(parts, "`")
}
