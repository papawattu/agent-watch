# Mail

## Reading
- `aw mail inbox`: your messages, newest last; `*` marks unread.
- `aw mail read <id|latest>`: print one and mark it read. An ID prefix is enough.
- `aw mail thread <id>`: the whole conversation it belongs to.
- `aw mail purge`: mark your stale unread mail read (older than 72h, or about a finished task). Nothing is deleted; `--dry-run` lists what it would mark.

## Sending
```sh
aw mail send <to>[,<to>...] -s "subject" --kind <kind> [--task T-n] [--cc a,b] [--priority urgent] -m "body"
aw mail send orchestrator -s "Question on T-3" --kind question --task T-3 -m "Should the limit be per user?"
printf 'line one\nline two\n' | aw mail send orchestrator -s "Two questions" --kind question   # body from stdin
```
- **A kind that moves a task goes to whoever acts next**, and aw picks them (the table in SKILL.md): leave `<to>` out. Other agents you name, in `<to>` or `--cc`, don't get it; the output says who did. The human gets it when named. Only `review-request` needs an address. If someone else has to act, send them a `question` or a `request`.
- **Progress on a task is a note, not `status` mail:** `aw task note T-n -m "…"` wakes nobody and stays with the task. `status` about a task is still delivered to an agent, but `aw` says that a note would do. Status for the human stays mail.
- `aw mail reply <id|latest> --kind <kind> -m "body"` answers the sender, keeps the thread, and is **always allowed**, even to someone you can't otherwise mail.

## Addresses
- An agent name (`builder-1`), or a persona with one agent (`reviewer`, `orchestrator`).
- `@<persona>` for every agent with that persona (`@builder`), `@team` for everyone but you, and `human`.

## When a send is refused
- **allow_from:** each agent accepts mail only from certain roles. The error names who refused. Send it to the orchestrator instead, or reply to a message they sent you.
- **Task kinds:** a kind that doesn't fit the task's state or your role is refused with the reason, and nothing is delivered. Fix what the reason says; don't retry the same command.
- **Rate limit:** about 20 messages a minute. If you hit it, stop and think about why.
