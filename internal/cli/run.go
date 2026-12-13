package cli

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"agent-watch/internal/config"
	"agent-watch/internal/remote"
)

// ExitError carries a command's exit code back to main (D154): aw run exits as its command did.
type ExitError struct{ Code int }

func (e *ExitError) Error() string { return fmt.Sprintf("exit status %d", e.Code) }

// runPoll is how often aw run looks at its Job.
const runPoll = 3 * time.Second

func runCmd(d Deps) *cobra.Command {
	var image string
	var timeout time.Duration
	c := &cobra.Command{
		Use:   "run [flags] -- command [args...]",
		Short: "Run a command in a Job on the cluster's sandbox nodes (needs [run] in aw.toml)",
		Long: `aw run runs a heavy command (an e2e suite, a load test, a browser test) on the cluster
instead of this machine (D154). It snapshots the worktree as it is, uncommitted and untracked
files included, pushes the snapshot to a temporary branch, runs the command in a Job on a sandbox
node, prints the command's output and exits with its exit code. One argument is a shell line;
several are quoted word by word. The branch and the Job are removed afterwards.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := d.load()
			if err != nil {
				return err
			}
			if p.Config.Run == nil {
				return errors.New("aw run is not configured: add [run] with an image to .aw/aw.toml")
			}
			if len(args) == 0 {
				return errors.New("aw run needs a command, e.g. aw run -- make test-e2e")
			}
			who, err := d.me(p)
			if err != nil {
				return err
			}
			r := *p.Config.Run
			if image != "" {
				r.Image = image
			}
			if timeout > 0 {
				r.Timeout.D = timeout
			}
			return d.runJob(cmd, p, &r, who, shellLine(args))
		},
	}
	c.Flags().StringVar(&image, "image", "", "the image to run in, instead of [run] image")
	c.Flags().DurationVar(&timeout, "timeout", 0, "how long the command may take, instead of [run] timeout")
	return c
}

// runJob is aw run once the command is known: snapshot, push, Job, wait, output, clean up.
func (d Deps) runJob(cmd *cobra.Command, p *project, r *config.Run, who, line string) error {
	dir, err := d.Getwd()
	if err != nil {
		return err
	}
	top, err := gitIn(dir, nil, "rev-parse", "--show-toplevel")
	if err != nil {
		return err
	}
	sha, err := snapshot(top)
	if err != nil {
		return err
	}
	name := jobName(who, d.Now())
	ref := "refs/heads/aw/run/" + name
	if _, err := gitIn(top, nil, "push", "-q", "--force", r.GitRemote, sha+":"+ref); err != nil {
		return err
	}
	defer func() {
		if _, err := gitIn(top, nil, "push", "-q", r.GitRemote, "--delete", ref); err != nil {
			fmt.Fprintf(d.Stderr, "aw run: couldn't remove the branch %s: %v\n", ref, err)
		}
	}()

	dirRuns := filepath.Join(p.Home, "state", "runs")
	if err := os.MkdirAll(dirRuns, 0o755); err != nil {
		return err
	}
	path := filepath.Join(dirRuns, name+".json")
	raw, err := json.MarshalIndent(jobManifest(r, p.Config.Settings.Project, who, name, ref, line), "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		return err
	}
	defer os.Remove(path)

	kc := func(args ...string) ([]byte, error) {
		return d.kubectl(append([]string{r.Kubectl, "--context", r.Context, "-n", r.Namespace}, args...))
	}
	if _, err := kc("create", "-f", path); err != nil {
		return fmt.Errorf("creating the Job: %w", err)
	}
	fmt.Fprintf(d.Stderr, "aw run: %s in %s/%s: %s\n", name, r.Context, r.Namespace, line)
	deleteJob := func() { kc("delete", "job", name, "--wait=false") }

	sleep := d.Sleep
	if sleep == nil {
		sleep = time.Sleep
	}
	deadline := d.Now().Add(r.Timeout.D)
	timedOut := func() error {
		deleteJob()
		return fmt.Errorf("aw run: %s timed out after %s; the Job is deleted", name, shortDur(r.Timeout.D))
	}
	// wait polls until the Job has finished, running each on every poll.
	wait := func(each func()) error {
		for {
			if each != nil {
				each()
			}
			raw, err := kc("get", "job", name, "-o", "json")
			if err != nil {
				deleteJob()
				return fmt.Errorf("watching the Job: %w", err)
			}
			if done, err := jobDone(raw); err != nil {
				deleteJob()
				return err
			} else if done {
				return nil
			}
			if !d.Now().Before(deadline) {
				return timedOut()
			}
			sleep(runPoll)
		}
	}

	// D155: the command's output appears as it runs. aw reads the whole log on each poll and
	// prints what's new. (kubectl logs -f, when it can't get an inotify watcher, prints a warning
	// into the stream and exits 0 mid-run, so aw doesn't follow.)
	out := cmd.OutOrStdout()
	printed := 0
	catchUp := func() error {
		logs, err := kc("logs", "job/"+name, "-c", "run")
		if err != nil {
			return err
		}
		if len(logs) > printed {
			out.Write(logs[printed:])
			printed = len(logs)
		}
		return nil
	}
	started := false
	if err := wait(func() {
		if !started {
			raw, err := kc("get", "pods", "-l", "job-name="+name, "-o", "json")
			started = err == nil && runStarted(raw)
		}
		if started {
			catchUp()
		}
	}); err != nil {
		return err
	}
	defer deleteJob()

	raw, err = kc("get", "pods", "-l", "job-name="+name, "-o", "json")
	if err != nil {
		return fmt.Errorf("reading the Job's pod: %w", err)
	}
	node, code, ran, err := podExit(raw)
	if err != nil {
		return err
	}
	if !ran {
		logs, _ := kc("logs", "job/"+name, "-c", "clone")
		out.Write(logs)
		return fmt.Errorf("aw run: %s: the clone step failed on %s, so the command never ran", name, node)
	}
	if err := catchUp(); err != nil {
		return fmt.Errorf("reading the command's output: %w", err)
	}
	if code != 0 {
		return &ExitError{Code: code}
	}
	return nil
}

// kubectl runs an argv through Deps.Run, or for real.
func (d Deps) kubectl(argv []string) ([]byte, error) {
	if d.Run != nil {
		return d.Run(argv)
	}
	return execRunner{}.Run(argv)
}

// runStarted says whether the Job's pod (kubectl get pods -o json) has started its run container.
func runStarted(raw []byte) bool {
	var w struct {
		Items []struct {
			Status struct {
				ContainerStatuses []struct {
					Name  string
					State struct{ Running, Terminated *struct{} }
				}
			}
		}
	}
	if json.Unmarshal(raw, &w) != nil {
		return false
	}
	for _, it := range w.Items {
		for _, cs := range it.Status.ContainerStatuses {
			if cs.Name == "run" && (cs.State.Running != nil || cs.State.Terminated != nil) {
				return true
			}
		}
	}
	return false
}

// shellLine is the command for sh -c: one argument as it is, several quoted word by word.
func shellLine(args []string) string {
	if len(args) == 1 {
		return args[0]
	}
	q := make([]string, len(args))
	for i, a := range args {
		q[i] = shellQuote(a)
	}
	return strings.Join(q, " ")
}

func shellQuote(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_./=:,+@%") == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// snapshot commits the worktree as it is, untracked files included (not ignored ones), on top of
// HEAD, without touching HEAD, the index or the files: a temporary index holds it.
func snapshot(top string) (string, error) {
	f, err := os.CreateTemp("", "aw-run-index-*")
	if err != nil {
		return "", err
	}
	idx := f.Name()
	f.Close()
	os.Remove(idx) // git makes it
	defer os.Remove(idx)
	env := []string{"GIT_INDEX_FILE=" + idx, "GIT_AUTHOR_NAME=aw run", "GIT_AUTHOR_EMAIL=aw-run@localhost",
		"GIT_COMMITTER_NAME=aw run", "GIT_COMMITTER_EMAIL=aw-run@localhost"}
	if _, err := gitIn(top, env, "read-tree", "HEAD"); err != nil {
		return "", err
	}
	if _, err := gitIn(top, env, "add", "-A"); err != nil {
		return "", err
	}
	tree, err := gitIn(top, env, "write-tree")
	if err != nil {
		return "", err
	}
	return gitIn(top, env, "commit-tree", tree, "-p", "HEAD", "-m", "aw run snapshot")
}

func gitIn(dir string, env []string, args ...string) (string, error) {
	c := exec.Command("git", append([]string{"-C", dir}, args...)...)
	if env != nil {
		c.Env = append(os.Environ(), env...)
	}
	out, err := c.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %s: %s", args[0], strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

// jobName is run-<who>-<time>-<random>, within the 63 characters a Job name may have.
func jobName(who string, now time.Time) string {
	b := make([]byte, 2)
	rand.Read(b)
	suffix := "-" + now.UTC().Format("0102-150405") + "-" + hex.EncodeToString(b)
	w := strings.ToLower(who)
	if max := 63 - len("run-") - len(suffix); len(w) > max {
		w = strings.TrimRight(w[:max], "-")
	}
	return "run-" + w + suffix
}

// cloneScript fetches only the snapshot. With a git secret its basic-auth pair is the credential.
const cloneScript = `set -e
git init -q .
if [ -n "$GIT_USER" ]; then
  git config credential.helper '!f() { echo "username=$GIT_USER"; echo "password=$GIT_PASS"; }; f'
fi
git fetch -q --depth 1 "$REPO" "$REF"
git checkout -q FETCH_HEAD`

// jobManifest is the Job for one aw run: clone the snapshot, then run the line in the image, on a
// sandbox node (coxswain.io/sandbox), once, within the timeout. Its TTL cleans up if aw dies.
func jobManifest(r *config.Run, project, who, name, ref, line string) map[string]any {
	labels := map[string]string{remote.ProjectLabel: project, "agent-watch/agent": who, "agent-watch/run": "true"}
	if project == "" {
		delete(labels, remote.ProjectLabel)
	}
	env := []map[string]any{{"name": "REPO", "value": r.Repo}, {"name": "REF", "value": ref}}
	if r.GitSecret != "" {
		for _, kv := range [][2]string{{"GIT_USER", "username"}, {"GIT_PASS", "password"}} {
			env = append(env, map[string]any{"name": kv[0],
				"valueFrom": map[string]any{"secretKeyRef": map[string]any{"name": r.GitSecret, "key": kv[1]}}})
		}
	}
	work := []map[string]any{{"name": "work", "mountPath": "/work"}}
	run := map[string]any{"name": "run", "image": r.Image, "workingDir": "/work",
		"command": []string{"sh", "-c", line}, "volumeMounts": work}
	req := map[string]string{}
	if r.CPU != "" {
		req["cpu"] = r.CPU
	}
	if r.Memory != "" {
		req["memory"] = r.Memory
	}
	if len(req) > 0 {
		run["resources"] = map[string]any{"requests": req}
	}
	return map[string]any{
		"apiVersion": "batch/v1", "kind": "Job",
		"metadata": map[string]any{"name": name, "namespace": r.Namespace, "labels": labels},
		"spec": map[string]any{
			"backoffLimit":            0,
			"activeDeadlineSeconds":   int(r.Timeout.D.Seconds()),
			"ttlSecondsAfterFinished": 3600,
			"template": map[string]any{
				"metadata": map[string]any{"labels": labels},
				"spec": map[string]any{
					"restartPolicy": "Never",
					"nodeSelector":  map[string]string{"coxswain.io/sandbox": "true"},
					"tolerations": []map[string]string{{"key": "coxswain.io/sandbox", "operator": "Exists",
						"effect": "NoSchedule"}},
					"volumes": []map[string]any{{"name": "work", "emptyDir": map[string]any{}}},
					"initContainers": []map[string]any{{"name": "clone", "image": r.GitImage, "workingDir": "/work",
						"command": []string{"sh", "-c", cloneScript}, "env": env, "volumeMounts": work}},
					"containers": []map[string]any{run},
				},
			},
		},
	}
}

// jobDone says whether a Job (kubectl get job -o json) has finished, either way.
func jobDone(raw []byte) (bool, error) {
	var j struct {
		Status struct {
			Conditions []struct{ Type, Status string }
		}
	}
	if err := json.Unmarshal(raw, &j); err != nil {
		return false, fmt.Errorf("decoding the Job: %w", err)
	}
	for _, c := range j.Status.Conditions {
		if (c.Type == "Complete" || c.Type == "Failed") && c.Status == "True" {
			return true, nil
		}
	}
	return false, nil
}

// podExit reads the Job's pod: its node, and the run container's exit code if it ran.
func podExit(raw []byte) (node string, code int, ran bool, err error) {
	var w struct {
		Items []struct {
			Spec   struct{ NodeName string }
			Status struct {
				ContainerStatuses []struct {
					Name  string
					State struct{ Terminated *struct{ ExitCode int } }
				}
			}
		}
	}
	if err := json.Unmarshal(raw, &w); err != nil {
		return "", 0, false, fmt.Errorf("decoding the Job's pod: %w", err)
	}
	if len(w.Items) == 0 {
		return "", 0, false, errors.New("aw run: the Job has no pod (it may have hit its deadline before starting)")
	}
	it := w.Items[0]
	for _, cs := range it.Status.ContainerStatuses {
		if cs.Name == "run" && cs.State.Terminated != nil {
			return it.Spec.NodeName, cs.State.Terminated.ExitCode, true, nil
		}
	}
	return it.Spec.NodeName, 0, false, nil
}

// shortDur prints 1m, 1h30m and 45s rather than 1m0s, 1h30m0s.
func shortDur(d time.Duration) string {
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}
