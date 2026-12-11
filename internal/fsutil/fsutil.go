// Package fsutil provides shared filesystem, video-extension, JSON, and
// undo-manifest helpers for movie and TV library organization.
package fsutil

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/dowhaus/sets"
)

// VideoExt is the set of supported video file extensions (lowercase, with leading dot).
var VideoExt = sets.Of(
	".avi", ".mkv", ".mp4", ".m4v", ".mpg",
	".mpeg", ".wmv", ".mov", ".divx", ".ogm",
)

// IsVideo reports whether name has a supported video extension.
func IsVideo(name string) bool {
	return VideoExt.Contains(strings.ToLower(filepath.Ext(name)))
}

// SkipDir reports whether a directory name should be skipped during library scans.
func SkipDir(name string) bool {
	return strings.HasPrefix(name, ".") || strings.HasPrefix(name, "@") ||
		strings.HasPrefix(name, "#") || name == "lost+found"
}

// Exists reports whether path exists on disk (without following symlinks).
func Exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// SaveJSON atomically writes v as indented JSON to path.
func SaveJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// LoadJSON reads and decodes JSON from path into v.
func LoadJSON(path string, v any) error {
	b, err := os.ReadFile(path) //nolint:gosec // user-supplied plan or config file path
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

// Printf writes formatted output to w, logging any write error at debug level.
func Printf(w io.Writer, format string, args ...any) {
	if _, err := fmt.Fprintf(w, format, args...); err != nil {
		slog.Debug("write output failed", "err", err)
	}
}

// Println writes a line to w, logging any write error at debug level.
func Println(w io.Writer, args ...any) {
	if _, err := fmt.Fprintln(w, args...); err != nil {
		slog.Debug("write output failed", "err", err)
	}
}

// Print writes args to w, logging any write error at debug level.
func Print(w io.Writer, args ...any) {
	if _, err := fmt.Fprint(w, args...); err != nil {
		slog.Debug("write output failed", "err", err)
	}
}

// CloseQuietly closes c and logs any error at debug level.
func CloseQuietly(c io.Closer, target string) {
	if err := c.Close(); err != nil {
		slog.Debug("close failed", "target", target, "err", err)
	}
}

func isJunkFile(name string) bool {
	switch strings.ToLower(name) {
	case ".ds_store", "thumbs.db", "desktop.ini", ".localized":
		return true
	}
	return strings.HasPrefix(name, "._")
}

func removeIfEmpty(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if e.IsDir() || !isJunkFile(e.Name()) {
			return false
		}
	}
	for _, e := range entries {
		if err := os.Remove(filepath.Join(dir, e.Name())); err != nil {
			slog.Debug("failed to remove junk file", "file", e.Name(), "err", err)
			return false
		}
	}
	return os.Remove(dir) == nil
}

// RemoveEmptyUp removes dir and its parents while they contain only OS junk
// files (.DS_Store, Thumbs.db, desktop.ini, ._*), never touching root itself.
func RemoveEmptyUp(dir, root string) {
	for dir != root && strings.HasPrefix(dir, root+string(filepath.Separator)) {
		if !removeIfEmpty(dir) {
			return
		}
		dir = filepath.Dir(dir)
	}
}

// ManifestLine is a single recorded file move in a JSONL undo manifest.
type ManifestLine struct {
	Root string `json:"root"`
	Src  string `json:"src"`
	Dst  string `json:"dst"`
	Time string `json:"t"`
}

// WriteManifestEntry appends a move record to mf.
func WriteManifestEntry(mf io.Writer, root, src, dst string) error {
	b, err := json.Marshal(ManifestLine{
		Root: root,
		Src:  src,
		Dst:  dst,
		Time: time.Now().Format(time.RFC3339),
	})
	if err != nil {
		return err
	}
	_, err = mf.Write(append(b, '\n'))
	return err
}

// UndoOption configures Undo behavior.
type UndoOption func(*undoConfig)

type undoConfig struct {
	update bool
	out    io.Writer
}

// WithUndoUpdate enables actual filesystem restores.
// When false (default), Undo runs in dry-run mode.
func WithUndoUpdate(update bool) UndoOption {
	return func(c *undoConfig) {
		c.update = update
	}
}

// WithUndoOut overrides the output writer used by Undo.
func WithUndoOut(out io.Writer) UndoOption {
	return func(c *undoConfig) {
		if out != nil {
			c.out = out
		}
	}
}

// UndoResult summarizes an Undo run.
type UndoResult struct {
	Restored int
	Skipped  int
}

// Undo reverses moves recorded in manifest (when WithUndoUpdate(true)) or
// previews the restore in dry-run mode (default).
func Undo(manifest string, opts ...UndoOption) (UndoResult, error) {
	if strings.TrimSpace(manifest) == "" {
		return UndoResult{}, errors.New("plexify: manifest path is required")
	}
	cfg := undoConfig{out: os.Stdout}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	f, err := os.Open(manifest) //nolint:gosec // user-supplied manifest file path
	if err != nil {
		return UndoResult{}, err
	}
	defer CloseQuietly(f, manifest)

	var lines []ManifestLine
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		var l ManifestLine
		if err := json.Unmarshal(sc.Bytes(), &l); err != nil {
			return UndoResult{}, fmt.Errorf("bad manifest line: %w", err)
		}
		lines = append(lines, l)
	}
	if err := sc.Err(); err != nil {
		return UndoResult{}, err
	}

	var res UndoResult
	for _, l := range slices.Backward(lines) {
		switch {
		case !Exists(l.Dst):
			res.Skipped++
			continue
		case Exists(l.Src):
			Printf(cfg.out, "SKIP  %s: original path is occupied\n", l.Src)
			res.Skipped++
			continue
		}
		if !cfg.update {
			slog.Info("would restore file", "src", l.Dst, "dst", l.Src)
			Printf(cfg.out, "%s\n   -> %s\n", l.Dst, l.Src)
			res.Restored++
			continue
		}
		slog.Info("restoring file", "src", l.Dst, "dst", l.Src)
		if err := os.MkdirAll(filepath.Dir(l.Src), 0o750); err != nil {
			return res, err
		}
		if err := os.Rename(l.Dst, l.Src); err != nil {
			Printf(cfg.out, "FAIL  %s: %v\n", l.Dst, err)
			res.Skipped++
			continue
		}
		RemoveEmptyUp(filepath.Dir(l.Dst), l.Root)
		res.Restored++
	}
	verb := "would restore"
	if cfg.update {
		verb = "restored"
	}
	Printf(cfg.out, "%s %d, skipped %d\n", verb, res.Restored, res.Skipped)
	return res, nil
}
