---
name: agent-watch
description: How to work in an agent-watch team with the aw command - reading and sending mail, finding, starting and handing off tasks, and which --kind to use. Use it whenever you check or answer mail, pick up or finish a task, or aren't sure which aw command applies.
---

# agent-watch

You are **{{.Agent}}**, the {{.Persona}}{{if .Project}} on {{.Project}}{{end}}. `aw` is on your PATH and `$AW_AGENT` is set, so everything you send is from you. The human is `human`.

## The loop

1. **Mail first.** `aw mail inbox`, then `aw mail read <id>` (or `latest`). A 📬 line from the watcher means new mail.
2. **Your tasks.** `aw task mine`, then `aw task show T-n` for details and history.
3. **Do the work your role describes**, and keep `$AW_HOME/notes/{{.Agent}}.md` current.
4. **Hand off by mail** with the right `--kind` and `--task`, to the agent whose move it is next. For a kind that moves a task aw picks them, so leave the address out.
5. If you're stuck, `aw mail send -s "Blocked on T-n" --kind blocked --task T-n -m "what would unblock you"`.

{{- if .RunImage}}
## Heavy commands go to the cluster: `aw run`

This machine runs the whole team. Commands that load it (e2e suites, envtest, load tests, browser tests: anything that takes minutes or several cores) run on the cluster instead:

```
aw run -- make test-e2e
aw run -- 'make setup && go test ./internal/controller/...'
```

`aw run` runs your worktree as it is, uncommitted and untracked files included, in `{{.RunImage}}` on a sandbox node. It prints the output and exits with the command's exit code. One argument is a shell line; several are quoted word by word. Use `--timeout 1h` for a long run and `--image` for another toolchain. The output appears as the command runs, but your tool calls time out, so start a run that takes more than a few minutes in the background (e.g. `aw run -- make test-e2e > $AW_HOME/scratch/e2e.txt 2>&1; echo exit $? >> $AW_HOME/scratch/e2e.txt`) and read the file when it's done. Builds and quick unit tests stay local. Never start CPU burners or load generators on this machine.

{{end -}}
## Kinds that move a task

| kind | moves the task | who may send it | who gets it |
|---|---|---|---|
| `review-request` | assigned / in-progress / changes-requested → in-review | the task's owner | the reviewer you name |
| `approved` | in-review → approved | the task's reviewer (review) | devops (merge) |
| `changes-requested` | in-review → changes-requested (from approved: a merge conflict) | the reviewer (review); devops (merge) after a conflict | the owner |
| `merged` | approved → in-qa | devops, through `aw merge` (merge) | qa (qa) |
| `qa-passed` / `qa-failed` | in-qa → qa-passed / qa-failed | qa (qa) | the product-owner (accept) / the orchestrator (task.manage) |
| `accepted` / `rejected` | qa-passed → accepted / rejected | the product-owner (accept) | nobody / the orchestrator |
| `blocked` | any open state → blocked | anyone; the orchestrator unblocks | the orchestrator |

Whoever else you name doesn't get it, except the human. With nobody on the team to act, the human does.

Progress on a task that nobody has to act on isn't mail: `aw task note T-n -m "…"`.

Other kinds (`request`, `spec`, `design`, `task`, `question`, `answer`, `bug`, `done`, `status`) don't move tasks.

## References

Read the one you need:
- [references/mail.md](references/mail.md): reading, sending and replying; addresses; refusals and the rate limit.
- [references/tasks.md](references/tasks.md): your tasks, starting one, handing it to review.
- [references/protocol.md](references/protocol.md): the team protocol — watcher lines, mail rules, notes, blocking.
- [references/commands.md](references/commands.md): every aw command in one line, and who may run it.
{{- if can "review"}}
- [references/review.md](references/review.md): reviewing a task's branch, approving or requesting changes.
{{- end}}
{{- if can "merge"}}
- [references/merge.md](references/merge.md): merging approved tasks, conflicts, the writes check.
{{- end}}
{{- if can "qa"}}
- [references/qa.md](references/qa.md): testing what was merged, passing or failing it.
- [references/test-strategy.md](references/test-strategy.md): the test impact map, measuring, making checks faster and safer. Only when you work on the suite itself.
{{- end}}
{{- if can "accept"}}
- [references/accept.md](references/accept.md): accepting or rejecting a task that passed QA.
{{- end}}
{{- if can "task.manage"}}
- [references/manage.md](references/manage.md): creating, assigning, blocking and closing tasks; watching the team.
{{- end}}
{{- if can "task.report"}}
- [references/bugs.md](references/bugs.md): filing a bug against a task.
{{- end}}
