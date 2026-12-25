package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/spf13/cobra"

	"agent-watch/internal/fsutil"
	"agent-watch/internal/skill"
)

// skillCmd installs the human's aw skill (D211). Agents don't need it: each gets the agent-watch
// skill when it starts (D59).
func skillCmd(d Deps) *cobra.Command {
	c := &cobra.Command{Use: "skill", Short: "The aw skill for your own Claude sessions"}
	var dir string
	install := &cobra.Command{
		Use:   "install",
		Short: "Install or update the aw skill, so your own Claude sessions know every aw command (human only)",
		Long: "Writes the aw skill to <skills dir>/aw: how to run the team, and every command. The skills dir is\n" +
			"$CLAUDE_CONFIG_DIR/skills, else ~/.claude/skills. Run it again after updating aw; make install does.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if d.Getenv("AW_AGENT") != "" {
				return errors.New("aw skill install is for the human: you already have the agent-watch skill")
			}
			if dir == "" {
				home := d.claudeHome()
				if home == "" {
					return errors.New("no home directory: name the skills directory with --dir")
				}
				dir = filepath.Join(home, "skills")
			}
			fs, err := skill.Operator()
			if err != nil {
				return err
			}
			to := filepath.Join(dir, skill.OperatorName)
			var names []string
			for n := range fs {
				names = append(names, n)
			}
			sort.Strings(names)
			for _, n := range names {
				f := filepath.Join(to, filepath.FromSlash(n))
				if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
					return err
				}
				if err := fsutil.WriteAtomic(f, fs[n], 0o644); err != nil {
					return err
				}
			}
			fmt.Fprintf(cmd.OutOrStdout(), "installed the %s skill in %s\n", skill.OperatorName, to)
			return nil
		},
	}
	install.Flags().StringVar(&dir, "dir", "", "the skills directory (default ~/.claude/skills)")
	c.AddCommand(install)
	return c
}
