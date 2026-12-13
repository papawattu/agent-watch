// Command aw is agent-watch: a tmux harness for a team of coding agents that talk by mail.
package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"time"

	"agent-watch/internal/cli"
	"agent-watch/internal/procs"
	"agent-watch/internal/tmux"
)

func main() {
	awBin, err := os.Executable()
	if err != nil {
		awBin = "aw"
	}
	root := cli.NewRoot(cli.Deps{
		Stdout: os.Stdout, Stderr: os.Stderr, Stdin: os.Stdin,
		Getenv: os.Getenv,
		Getwd:  os.Getwd,
		Tmux:   func(socket string) cli.Tmux { return tmux.New(socket) },
		Exec: func(argv []string) error {
			bin, err := exec.LookPath(argv[0])
			if err != nil {
				return err
			}
			return syscall.Exec(bin, argv, os.Environ())
		},
		Now:    time.Now,
		AwBin:  awBin,
		Procs:  procs.List,
		Signal: syscall.Kill,
	})
	if err := root.Execute(); err != nil {
		var x *cli.ExitError
		if errors.As(err, &x) { // aw run: its command's exit code, which has said what failed
			os.Exit(x.Code)
		}
		fmt.Fprintln(os.Stderr, "aw:", err)
		os.Exit(1)
	}
}
