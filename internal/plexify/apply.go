package plexify

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/dowhaus/plexify/internal/fsutil"
)

// ApplyOption configures Apply behavior.
type ApplyOption func(*applyConfig)

type applyConfig struct {
	update       bool
	yes          bool
	onlyApproved bool
	manifest     string
	in           io.Reader
	out          io.Writer
}

// WithUpdate enables actual filesystem moves and manifest writing.
// When false (default), Apply runs in dry-run mode.
func WithUpdate(update bool) ApplyOption {
	return func(c *applyConfig) {
		c.update = update
	}
}

// WithYes skips the interactive confirmation prompt when update is enabled.
func WithYes(yes bool) ApplyOption {
	return func(c *applyConfig) {
		c.yes = yes
	}
}

// WithOnlyApproved restricts Apply to human-approved items, skipping "auto" items.
func WithOnlyApproved(onlyApproved bool) ApplyOption {
	return func(c *applyConfig) {
		c.onlyApproved = onlyApproved
	}
}

// WithManifest sets the JSONL undo manifest path written during an update run.
func WithManifest(path string) ApplyOption {
	return func(c *applyConfig) {
		c.manifest = path
	}
}

// WithApplyIO overrides the input and output streams used by Apply.
func WithApplyIO(in io.Reader, out io.Writer) ApplyOption {
	return func(c *applyConfig) {
		if in != nil {
			c.in = in
		}
		if out != nil {
			c.out = out
		}
	}
}

// ApplyResult summarizes an Apply run.
type ApplyResult struct {
	Todo     int
	Skipped  int
	Done     int
	Already  int
	Failed   int
	Leftover int
	Aborted  bool
}

type move struct{ src, dst string }

func (p *Plan) eligible(it *Item, onlyApproved bool) bool {
	if it.Dest == "" || it.Chosen == nil {
		return false
	}
	if !filepath.IsLocal(it.Dest) || !filepath.IsLocal(it.Src) {
		return false
	}
	return it.Status == "approved" || (it.Status == "auto" && !onlyApproved)
}

func (p *Plan) movesFor(it *Item) []move {
	dst := filepath.Join(p.Root, it.Dest)
	dstDir := filepath.Dir(dst)
	stem := strings.TrimSuffix(dst, filepath.Ext(dst))
	ms := []move{{filepath.Join(p.Root, it.Src), dst}}
	for _, c := range it.Companions {
		if !filepath.IsLocal(c.Src) {
			continue
		}
		src := filepath.Join(p.Root, c.Src)
		if c.Keep {
			ms = append(ms, move{src, filepath.Join(dstDir, filepath.Base(c.Src))})
		} else {
			ms = append(ms, move{src, stem + c.Suffix})
		}
	}
	return ms
}

// Apply executes (when WithUpdate(true)) or previews (default dry-run) the planned moves.
func Apply(p *Plan, opts ...ApplyOption) (ApplyResult, error) {
	if p == nil {
		return ApplyResult{}, errors.New("plexify: plan is nil")
	}
	cfg := applyConfig{in: os.Stdin, out: os.Stdout}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	var todo []*Item
	var res ApplyResult
	for _, it := range p.Items {
		if p.eligible(it, cfg.onlyApproved) {
			todo = append(todo, it)
		} else {
			res.Skipped++
		}
	}
	res.Todo = len(todo)

	seen := map[string]int{}
	conflicts := map[int]string{}
	for _, it := range todo {
		for _, m := range p.movesFor(it) {
			k := strings.ToLower(m.dst)
			if other, ok := seen[k]; ok && other != it.ID {
				conflicts[it.ID] = fmt.Sprintf("same destination as item %d", other)
			} else {
				seen[k] = it.ID
			}
		}
	}

	_, _ = fmt.Fprintf(cfg.out, "%d movies to move, %d left alone (unreviewed, skipped or unmatched)\n", len(todo), res.Skipped)
	if len(todo) == 0 {
		return res, nil
	}

	if cfg.update && !cfg.yes {
		reader := bufio.NewReader(cfg.in)
		ans, ok := askLine(context.Background(), reader, cfg.out, "Proceed? [y/N] ")
		if !ok || !strings.EqualFold(ans, "y") {
			res.Aborted = true
			_, _ = fmt.Fprintln(cfg.out, "aborted, nothing changed")
			return res, nil
		}
	}

	var mf *os.File
	if cfg.update {
		if strings.TrimSpace(cfg.manifest) == "" {
			return res, errors.New("plexify: manifest path is required when update is enabled")
		}
		var err error
		mf, err = os.OpenFile(cfg.manifest, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return res, err
		}
		defer func() { _ = mf.Close() }()
		_, _ = fmt.Fprintf(cfg.out, "undo manifest: %s\n", cfg.manifest)
	}

	for _, it := range todo {
		ms := p.movesFor(it)
		if why, bad := conflicts[it.ID]; bad {
			_, _ = fmt.Fprintf(cfg.out, "SKIP  %s: %s\n", it.Src, why)
			res.Failed++
			continue
		}
		if !fsutil.Exists(ms[0].src) {
			if fsutil.Exists(ms[0].dst) {
				res.Already++
			} else {
				_, _ = fmt.Fprintf(cfg.out, "SKIP  %s: source is missing\n", it.Src)
				res.Failed++
			}
			continue
		}
		blocked := ""
		for _, m := range ms {
			if fsutil.Exists(m.src) && fsutil.Exists(m.dst) {
				blocked = m.dst
				break
			}
		}
		if blocked != "" {
			rel, relErr := filepath.Rel(p.Root, blocked)
			if relErr != nil {
				rel = blocked
			}
			_, _ = fmt.Fprintf(cfg.out, "SKIP  %s: destination already exists (%s)\n", it.Src, rel)
			res.Failed++
			continue
		}
		if !cfg.update {
			slog.Info("would move movie", "src", it.Src, "dst", it.Dest, "companions", len(ms)-1)
			_, _ = fmt.Fprintf(cfg.out, "%s\n   -> %s\n", it.Src, it.Dest)
			res.Done++
			continue
		}

		slog.Info("moving movie", "src", it.Src, "dst", it.Dest, "companions", len(ms)-1)
		if err := os.MkdirAll(filepath.Dir(ms[0].dst), 0o750); err != nil {
			_, _ = fmt.Fprintf(cfg.out, "FAIL  %s: %v\n", it.Src, err)
			res.Failed++
			continue
		}
		ok := true
		for _, m := range ms {
			if !fsutil.Exists(m.src) {
				continue
			}
			if err := os.Rename(m.src, m.dst); err != nil {
				_, _ = fmt.Fprintf(cfg.out, "FAIL  %s: %v\n", it.Src, err)
				ok = false
				break
			}
			if err := fsutil.WriteManifestEntry(mf, p.Root, m.src, m.dst); err != nil {
				return res, err
			}
		}
		if !ok {
			res.Failed++
			continue
		}
		res.Done++
		srcDir := filepath.Dir(ms[0].src)
		fsutil.RemoveEmptyUp(srcDir, p.Root)
		if srcDir != p.Root && fsutil.Exists(srcDir) {
			res.Leftover++
		}
	}

	verb := "would move"
	if cfg.update {
		verb = "moved"
	}
	_, _ = fmt.Fprintf(cfg.out, "\n%s %d, already done %d, failed/skipped %d\n", verb, res.Done, res.Already, res.Failed)
	if res.Leftover > 0 {
		_, _ = fmt.Fprintf(cfg.out, "%d old folders still hold other files and were left in place\n", res.Leftover)
	}
	return res, nil
}

// UndoOption configures Undo behavior.
type UndoOption = fsutil.UndoOption

// UndoResult summarizes an Undo run.
type UndoResult = fsutil.UndoResult

// WithUndoUpdate enables actual filesystem restores.
func WithUndoUpdate(update bool) UndoOption { return fsutil.WithUndoUpdate(update) }

// WithUndoOut overrides the output writer used by Undo.
func WithUndoOut(out io.Writer) UndoOption { return fsutil.WithUndoOut(out) }

// Undo reverses moves recorded in manifest.
func Undo(manifest string, opts ...UndoOption) (UndoResult, error) {
	return fsutil.Undo(manifest, opts...)
}
