package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"sort"
	"time"

	"github.com/spf13/cobra"

	"agent-watch/internal/health"
	"agent-watch/internal/mail"
)

// healthOn reports whether the watcher runs the health job (D201): in auto mode, or with
// [schedule.health]; off = true turns it off either way.
func (p *project) healthOn() bool {
	s := p.Config.Schedule
	return !s.HealthOff && (p.Config.AutoOn() || s.Health)
}

// checker is the project's health checks (D201) with [health]'s thresholds: aw doctor's findings,
// the endpoints its agents use, the cluster and git remote when it has [coxswain], the disk of
// the project and the scratch dir, and the integration branch's unpushed commits.
func (p *project) checker(d Deps) *health.Checker {
	c := &health.Checker{Root: p.Root, Doctor: func() []string { return p.problems(d) },
		Paths: []string{p.Root, scratchDir(d)}, DiskMin: p.Config.Health.DiskMin.N,
		Branch: p.Config.Settings.IntegrationBranch, Unpushed: p.Config.Health.Unpushed}
	// The endpoints the local agents use, by pi's base URL; Claude Code's isn't checked.
	if uses, err := p.Manager.Uses(); err == nil {
		byName := map[string]*health.Endpoint{}
		for agent, u := range uses {
			c.Agents = append(c.Agents, agent)
			if u.URL == "" {
				continue
			}
			ep := byName[u.Endpoint]
			if ep == nil {
				ep = &health.Endpoint{Name: u.Endpoint, URL: u.URL}
				for _, g := range p.Cluster.Groups { // D180: its group's vLLM metrics
					if slices.Contains(g.Endpoints, u.Endpoint) {
						ep.Metrics = g.Metrics
					}
				}
				byName[u.Endpoint] = ep
			}
			ep.Agents = append(ep.Agents, agent)
		}
		sort.Strings(c.Agents)
		for _, ep := range byName {
			sort.Strings(ep.Agents)
			c.Endpoints = append(c.Endpoints, *ep)
		}
		sort.Slice(c.Endpoints, func(i, j int) bool { return c.Endpoints[i].Name < c.Endpoints[j].Name })
	}
	if cx, err := d.cox(p); err == nil { // the same Loop list the watcher polls
		c.Cluster = func() error { _, err := cx.List(); return err }
		c.GitRemote = p.Config.Coxswain.GitRemote
		if ts, err := p.Tasks.List(); err == nil {
			for _, t := range ts {
				if a, ok := p.Config.Agent(t.Owner); ok && a.Remote() && t.Open() {
					c.RemoteOpen++
				}
			}
		}
	}
	return c
}

// healthJob is the built-in job: the checks, kept in health.json, a blocking failure mailed to
// the human once and its recovery once.
func (p *project) healthJob(d Deps, w io.Writer) error {
	rs := p.checker(d).Run()
	fmt.Fprint(w, health.Format(rs))
	_, err := health.Record(filepath.Join(p.Home, "state"), rs, d.Now(), func(subject, body string) error {
		_, err := p.Store.Send(&mail.Message{From: mail.Watcher, To: []string{mail.Human}, Kind: "status", Subject: subject, Body: body})
		return err
	})
	return err
}

func healthCmd(d Deps) *cobra.Command {
	var asJSON bool
	c := &cobra.Command{
		Use:   "health",
		Short: "Check now what the hourly health job checks: aw doctor, endpoints, cluster, disk, unpushed commits",
		Long: `Runs the health job's checks now and prints them, each ok, warn or FAIL with one line (D201):

  doctor     aw doctor's findings: stale binaries, orphaned tmux servers, duplicate watchers
  endpoints  each model endpoint the team's local agents use answers GET <base>/v1/models within
             5s; with [groups] metrics in cluster.toml, its vLLM waiting requests and KV use
  coxswain   with [coxswain]: the cluster answers aw's Loop list, and git ls-remote reaches
             git_remote
  disk       free space on the project's filesystem and the scratch dir: under [health]
             disk_min (5GB) warns, under a fifth of it fails
  unpushed   the integration branch more than [health] unpushed (10) commits ahead of its
             upstream warns

Exits 1 when a check fails. Nothing is changed and nobody is mailed: the job (hourly in auto mode,
or with [schedule.health]) keeps the results in .aw/state/health.json for the summary's Health
line, and mails the human at once only when a failure blocks the team.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := d.load()
			if err != nil {
				return err
			}
			rs := p.checker(d).Run()
			out := cmd.OutOrStdout()
			if asJSON {
				if err := json.NewEncoder(out).Encode(rs); err != nil {
					return err
				}
			} else {
				fmt.Fprint(out, health.Format(rs))
			}
			n := 0
			for _, r := range rs {
				if r.Status == health.Fail {
					n++
				}
			}
			if n > 0 {
				return fmt.Errorf("%d check(s) failing", n)
			}
			return nil
		},
	}
	c.Flags().BoolVar(&asJSON, "json", false, "JSON output")
	return c
}

// healthLine is the summary's Health line from the job's last run.
func (p *project) healthLine(now time.Time) string {
	return health.Line(filepath.Join(p.Home, "state"), now)
}
