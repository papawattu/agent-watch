# Releasing aw

A release is a git tag on `main`, and a GitHub release with notes and a binary. Only the human makes one, with
`make release`, which keeps to what is written here. Between releases `make install` stays the way to run
`main`; its version then says it is a later build, such as `v0.2.0-3-gabc1234`
(`v0.2.0+3` in the TUI's header).

## When, and which number

- **When:** after a batch of tasks is merged and checked. Not on a timer.
- **From `main` only,** clean and equal to `origin/main`.
- **The number** is SemVer, `v0.x` for now:
  - **minor** (`BUMP=minor`): anything new, or a change that breaks `aw.toml`, a command or stored state (`.aw/`).
  - **patch** (`BUMP=patch`): fixes only.
  - **v1.0.0** is a decision of its own. No bump leads to it: give `VERSION=v1.0.0`.
- **A breaking change gets an upgrade note:** what breaks and what to do about it. The command can't tell that a
  change breaks something, so this one is up to you. Pass the text with `NOTES=<file>`.
- **A release candidate** is `vX.Y.Z-rc.N`, and a prerelease on GitHub. Its final may be on the same commit.
- **The first release:** give `VERSION`, since there is no tag to count from. `v0.2.0` is a good one: every build
  before it said v0.1.0, whatever it was.

## Making one

```sh
git switch main && git pull && git push     # clean, and equal to origin/main
make release BUMP=minor DRY_RUN=1           # check, and print the version, the notes and the steps
make release BUMP=minor                     # the same, then ask, then do it
```

| Variable | |
|---|---|
| `BUMP=minor`, `BUMP=patch` | the next version after the newest final release |
| `VERSION=vX.Y.Z`, `VERSION=vX.Y.Z-rc.N` | this version; it must be higher than the newest tag |
| `NOTES=<file>` | your own text, put before the notes. Keep the file outside the checkout, which must be clean |
| `DRY_RUN=1` | change nothing |
| `YES=1` | don't ask. Without a terminal it stops unless this is set |

It needs `gh`, signed in. It refuses to run for an agent (`AW_AGENT` is set).

1. It checks the version, the checkout, the tags here against those at origin, and that GitHub has no such release.
2. It prints the version, the notes, and a warning with the tasks that are neither `qa-passed` nor `accepted` on the
   board. The warning doesn't stop it. Then it asks.
3. `make test`.
4. It makes the tag, then the build, which must say it is that version, and pushes the tag.
5. It makes the GitHub release, with the notes and the binary, `aw-<os>-<arch>` for the machine it was built on.

**The notes** have one line for each task merged since the last release (`Merge T-n: title`). A final release goes
back to the last final one, so it has all its candidates had. A task whose merge was reverted since is left out, and
one that an earlier release had is listed as taken out. Every other commit made directly on `main` is listed apart,
so nothing ships unmentioned. The first release lists everything so far.

## When something goes wrong

- **Before the tag is pushed,** nothing was published, and the local tag is deleted again. Fix it and start over.
- **After it,** the command says what is done. Run it again with `VERSION=` that version while `main` is still at that
  commit: it runs the tests again and makes the GitHub release that is missing. If `main` has moved on, the tag
  stays as it is and the next release takes a higher number.
- **It was interrupted,** and the next run says the tag is only here: it was never published, so `git tag -d` it as it says.

## A bad release

**A published tag is never moved or deleted,** nor is its release: someone may have it. The next patch fixes it:
revert or fix on `main`, then `make release BUMP=patch`.

Until then, go back to the previous release's binary, here v0.2.0 on Linux:

```sh
gh release download v0.2.0 --repo papawattu/agent-watch --pattern aw-linux-amd64 --dir /tmp/aw-v0.2.0
install -m 0755 /tmp/aw-v0.2.0/aw-linux-amd64 ~/.local/bin/.aw.new
mv -f ~/.local/bin/.aw.new ~/.local/bin/aw  # a rename, so running agents keep the file they have
aw --version
aw skill install                            # your own aw skill, as it was in that version
```

Then restart the running teams, as after any install. If the bad release had an upgrade note about `aw.toml` or
stored state, undo that change too: the older binary may not read it. With no earlier release to go back to, build
the commit you trust: `git worktree add ../aw-back <commit> && make -C ../aw-back install`.
