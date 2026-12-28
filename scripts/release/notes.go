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

// The subjects aw merge and git revert write (and git's own Reapply, from 2.43).
var (
	mergeRE   = regexp.MustCompile(`^Merge (T-\d+): (.*)$`)
	revertRE  = regexp.MustCompile(`^Revert "Merge (T-\d+): (.*)"$`)
	reapplyRE = regexp.MustCompile(`^(?:Reapply |Reapply "Merge |Revert "Revert "Merge )(T-\d+): (.*?)"*$`)
	branchRE  = regexp.MustCompile(` \((?:revert )?[^\s()]+\)$`) // the branch, or what was reverted
)

// gather sorts commits, oldest first. It counts merges and reverts per task: a task merged twice
// and reverted once still ships, and one merged before these commits and reverted in them is out.
func gather(commits []commit) notes {
	var n notes
	count := map[string]int{}
	titles := map[string]string{}
	var order []string
	add := func(m []string, by int) {
		id := m[1]
		if _, seen := count[id]; !seen {
			order = append(order, id)
		}
		count[id] += by
		titles[id] = branchRE.ReplaceAllString(m[2], "")
	}
	for _, c := range commits {
		if m := reapplyRE.FindStringSubmatch(c.subject); m != nil {
			add(m, 1)
		} else if m := revertRE.FindStringSubmatch(c.subject); m != nil {
			add(m, -1)
		} else if !c.onMain {
			continue
		} else if m := mergeRE.FindStringSubmatch(c.subject); m != nil {
			add(m, 1)
		} else {
			n.direct = append(n.direct, c)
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
