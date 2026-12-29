package fsutil

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// T-44: a stamp tells every change of a file or a directory, or says that it can't tell.
func TestStamp(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "f")
	old := time.Now().Add(-time.Hour)
	put := func(s string, at time.Time) {
		t.Helper()
		if err := WriteAtomic(path, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
		os.Chtimes(path, at, at)
		os.Chtimes(dir, at, at)
	}
	missing := StampOf(path)
	if !StampOf(path).Same(missing) {
		t.Error("a file that is still missing changed")
	}
	put("one", old)
	was, wasDir := StampOf(path), StampOf(dir)
	if was.Same(missing) || !StampOf(path).Same(was) || !StampOf(dir).Same(wasDir) {
		t.Error("a new file is the missing one, or an old one changed by itself")
	}
	put("two", old) // the same time and size, but another file
	if StampOf(path).Same(was) {
		t.Error("a replaced file is the same")
	}
	was = StampOf(path)
	os.WriteFile(path, []byte("six"), 0o644) // in place
	if StampOf(path).Same(was) {
		t.Error("a file written in place is the same")
	}
	was = StampOf(path)
	if StampOf(path).Same(was) {
		t.Error("a file that changed this moment can't be told from its next change")
	}
	os.Chtimes(dir, old, old)
	wasDir = StampOf(dir)
	os.Rename(path, path+":2,S")
	if StampOf(dir).Same(wasDir) {
		t.Error("a rename in the directory went unseen")
	}
}
