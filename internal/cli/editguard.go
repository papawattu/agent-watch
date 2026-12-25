package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"
)

// editGuardCmd is the PreToolUse hook of a read-only agent that may edit its own notes (D212). It
// reads the tool call from stdin and fails unless it edits exactly the file named; the hook's
// command turns any failure into exit code 2, which blocks the call and shows the agent why.
func editGuardCmd(d Deps) *cobra.Command {
	return &cobra.Command{
		Use:   "edit-guard <file>",
		Short: "Refuse an edit of any file but this one (called by a read-only agent's hook)",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			var in struct {
				Cwd   string `json:"cwd"`
				Input struct {
					File string `json:"file_path"`
				} `json:"tool_input"`
			}
			if d.Stdin == nil {
				return errors.New("edit-guard: no tool call on stdin")
			}
			if err := json.NewDecoder(io.LimitReader(d.Stdin, 1<<26)).Decode(&in); err != nil {
				return fmt.Errorf("edit-guard: reading the tool call: %w", err)
			}
			notes, file := filepath.Clean(args[0]), in.Input.File
			if file == "" || !filepath.IsAbs(notes) {
				return fmt.Errorf("you are read-only: the only file you may edit is your notes, %s", notes)
			}
			if !filepath.IsAbs(file) {
				file = filepath.Join(in.Cwd, file)
			}
			if filepath.Clean(file) != notes {
				return fmt.Errorf("you are read-only: you may edit your notes (%s), not %s. Ask the agent whose file it is", notes, file)
			}
			// A link in its place would lead somewhere else.
			if fi, err := os.Lstat(notes); err == nil && !fi.Mode().IsRegular() {
				return fmt.Errorf("%s isn't a regular file", notes)
			} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			return nil
		},
	}
}
