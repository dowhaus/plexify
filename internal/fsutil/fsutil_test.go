package fsutil_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/dowhaus/plexify/internal/fsutil"
)

func TestVideoSkipExistsAndJSON(t *testing.T) {
	if !fsutil.IsVideo("Movie.MKV") || fsutil.IsVideo("subs.srt") {
		t.Error("unexpected IsVideo result")
	}
	if !fsutil.SkipDir(".git") || !fsutil.SkipDir("@eaDir") || !fsutil.SkipDir("lost+found") || fsutil.SkipDir("Movies") {
		t.Error("unexpected SkipDir result")
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "test.json")
	if fsutil.Exists(path) {
		t.Error("expected Exists false")
	}
	want := map[string]string{"k": "v"}
	if err := fsutil.SaveJSON(path, want); err != nil {
		t.Fatal(err)
	}
	if !fsutil.Exists(path) {
		t.Error("expected Exists true")
	}
	var got map[string]string
	if err := fsutil.LoadJSON(path, &got); err != nil || got["k"] != "v" {
		t.Fatalf("LoadJSON: got=%v err=%v", got, err)
	}
}

func TestRemoveEmptyUpWithJunk(t *testing.T) {
	root := t.TempDir()
	nested := filepath.Join(root, "Show", "Season 1")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(nested, ".DS_Store"), []byte("junk"), 0o644)
	_ = os.WriteFile(filepath.Join(nested, "._ep1.avi"), []byte("junk"), 0o644)

	fsutil.RemoveEmptyUp(nested, root)
	if fsutil.Exists(filepath.Join(root, "Show")) {
		t.Error("expected Show and Season 1 containing only junk to be removed")
	}
	if !fsutil.Exists(root) {
		t.Error("root must never be removed")
	}
}

func TestUndoDryRunAndUpdate(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "old", "ep.avi")
	dst := filepath.Join(root, "New", "ep.avi")
	_ = os.MkdirAll(filepath.Dir(dst), 0o755)
	_ = os.WriteFile(dst, []byte("vid"), 0o644)

	mfPath := filepath.Join(t.TempDir(), "manifest.jsonl")
	mf, err := os.Create(mfPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := fsutil.WriteManifestEntry(mf, root, src, dst); err != nil {
		t.Fatal(err)
	}
	_ = mf.Close()

	var out bytes.Buffer
	res, err := fsutil.Undo(mfPath, fsutil.WithUndoOut(&out))
	if err != nil || res.Restored != 1 || !fsutil.Exists(dst) {
		t.Fatalf("dry-run undo: res=%+v err=%v", res, err)
	}

	res, err = fsutil.Undo(mfPath, fsutil.WithUndoUpdate(true), fsutil.WithUndoOut(&out))
	if err != nil || res.Restored != 1 || !fsutil.Exists(src) || fsutil.Exists(dst) {
		t.Fatalf("update undo: res=%+v err=%v", res, err)
	}
}
