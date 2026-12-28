package coxswain

import (
	"errors"
	"strings"
	"testing"
)

type recorder struct {
	ran []string
	err error
}

func (r *recorder) Run(argv []string) ([]byte, error) {
	r.ran = append(r.ran, strings.Join(argv, " "))
	return []byte(`{"items":[]}`), r.err
}

// D213: the polled reads go through Poll, which has the short limit; kubectl-cox and the writes
// go through Run, since approve and plan may rightly wait on a pod for longer than a poll.
func TestPollRunner(t *testing.T) {
	poll, run := &recorder{}, &recorder{}
	c := &Client{Context: "kc", Namespaces: []string{"a"}, KubectlBin: "kubectl", CoxBin: "kubectl-cox", Run: run, Poll: poll}
	if _, err := c.List(); err != nil {
		t.Fatal(err)
	}
	if _, err := c.AgentRestarts("a"); err != nil {
		t.Fatal(err)
	}
	if len(poll.ran) != 2 || len(run.ran) != 0 {
		t.Fatalf("reads: poll %q, run %q", poll.ran, run.ran)
	}
	c.Cox("a", "plan", "x")
	c.Create("a", "f.yaml")
	c.Delete("a", "x")
	if len(poll.ran) != 2 || len(run.ran) != 3 {
		t.Fatalf("the rest: poll %q, run %q", poll.ran, run.ran)
	}
	poll.err = errors.New("kubectl: no answer in 10s")
	if _, err := c.List(); err == nil || err.Error() != "coxswain (kc): kubectl: no answer in 10s" {
		t.Fatalf("a timed-out list: %v", err)
	}
	c.Poll = nil
	if _, err := c.List(); err != nil || len(run.ran) != 4 {
		t.Fatalf("without Poll, Run does it all: %v %q", err, run.ran)
	}
}
