package fsutil

import (
	"errors"
	"io/fs"
	"os"
	"syscall"
	"time"
)

// settle is how old a change must be before the time it left on the file can tell it from the next
// one: file times move in steps of a few milliseconds, and in whole seconds on some filesystems.
const settle = 2 * time.Second

// Stamp is a file or a directory as it was at one moment, to know later whether what was read from it
// then is still good. A directory's changes when an entry is added, removed or renamed in it.
type Stamp struct {
	mod, size int64
	ino       uint64
	settled   bool
}

// StampOf is path's stamp now. Take it before reading, so a change during the read counts as one.
func StampOf(path string) Stamp {
	fi, err := os.Stat(path)
	if err != nil {
		return Stamp{settled: errors.Is(err, fs.ErrNotExist)} // it will get a stamp when it appears
	}
	s := Stamp{mod: fi.ModTime().UnixNano(), size: fi.Size(), settled: time.Since(fi.ModTime()) > settle}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		s.ino = st.Ino
	}
	return s
}

// Same says whether the file is surely unchanged since the stamp then. A file that had only just
// changed then isn't: a second change could have left the same time.
func (s Stamp) Same(then Stamp) bool {
	return then.settled && s.mod == then.mod && s.size == then.size && s.ino == then.ino
}
