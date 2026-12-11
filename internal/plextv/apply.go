package plextv

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/dowhaus/plexify/internal/fsutil"
	"github.com/dowhaus/sets"
)

// ApplyOption configures Apply behavior.
type ApplyOption func(*applyConfig)

type applyConfig struct {
	update   bool
	yes      bool
	only     sets.Set[string]
	manifest string
	in       io.Reader
	out      io.Writer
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

// WithOnly restricts Apply to the named lower-cased show folder names.
func WithOnly(only sets.Set[string]) ApplyOption {
	return func(c *applyConfig) {
		c.only = only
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

// ApplyResult summarizes a TV Apply run.
type ApplyResult struct {
	Todo     int
	Left     int
	Done     int
	Already  int
	Failed   int
	Leftover int
	Aborted  bool
}

type move struct{ src, dst string }

func (p *Plan) eligible(sh *Show, it *Item) bool {
	if sh.Chosen == nil || (sh.Status != "auto" && sh.Status != "approved") {
		return false
	}
	if it.Status != "auto" && it.Status != "approved" {
		return false
	}
	return it.Dest != "" && filepath.IsLocal(it.Dest) && filepath.IsLocal(it.Src)
}

func (p *Plan) movesFor(it *Item) []move {
	dst := filepath.Join(p.Root, it.Dest)
	stem := strings.TrimSuffix(dst, filepath.Ext(dst))
	ms := []move{{filepath.Join(p.Root, it.Src), dst}}
	for _, c := range it.Companions {
		if filepath.IsLocal(c.Src) {
			ms = append(ms, move{filepath.Join(p.Root, c.Src), stem + c.Suffix})
		}
	}
	return ms
}

// Apply executes (when WithUpdate(true)) or previews (default dry-run) planned TV moves.
func Apply(p *Plan, opts ...ApplyOption) (ApplyResult, error) {
	if p == nil {
		return ApplyResult{}, errors.New("plextv: plan is nil")
	}
	cfg := applyConfig{in: os.Stdin, out: os.Stdout}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	type job struct {
		sh *Show
		it *Item
	}
	var todo []job
	var res ApplyResult
	for _, sh := range p.Shows {
		if cfg.only.Len() > 0 && !cfg.only.Contains(strings.ToLower(sh.Dir)) {
			continue
		}
		for _, it := range sh.Items {
			switch {
			case p.eligible(sh, it):
				todo = append(todo, job{sh, it})
			case it.Status != "done":
				res.Left++
			}
		}
	}
	res.Todo = len(todo)

	seen := map[string]int{}
	conflicts := map[int]string{}
	for _, j := range todo {
		for _, m := range p.movesFor(j.it) {
			k := strings.ToLower(m.dst)
			if other, ok := seen[k]; ok && other != j.it.ID {
				conflicts[j.it.ID] = fmt.Sprintf("same destination as item %d", other)
			} else {
				seen[k] = j.it.ID
			}
		}
	}

	_, _ = fmt.Fprintf(cfg.out, "%d episodes to move, %d left alone (unreviewed, skipped, unmatched or already correct)\n", len(todo), res.Left)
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
			return res, errors.New("plextv: manifest path is required when update is enabled")
		}
		var err error
		mf, err = os.OpenFile(cfg.manifest, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return res, err
		}
		defer func() { _ = mf.Close() }()
		_, _ = fmt.Fprintf(cfg.out, "undo manifest: %s\n", cfg.manifest)
	}

	touched := sets.New[string]()
	var cur *Show
	for _, j := range todo {
		if j.sh != cur {
			cur = j.sh
			_, _ = fmt.Fprintf(cfg.out, "\n%s\n", cur.rel())
		}
		it := j.it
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
			slog.Info("would move episode", "src", it.Src, "dst", it.Dest, "companions", len(ms)-1)
			_, _ = fmt.Fprintf(cfg.out, "  %s\n    -> %s\n", filepath.Base(it.Src), it.Dest)
			res.Done++
			continue
		}

		slog.Info("moving episode", "src", it.Src, "dst", it.Dest, "companions", len(ms)-1)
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
			touched.Add(filepath.Dir(m.src))
		}
		if !ok {
			res.Failed++
			continue
		}
		res.Done++
	}

	var leftover []string
	for d := range touched.All() {
		fsutil.RemoveEmptyUp(d, p.Root)
		if fsutil.Exists(d) {
			rel, relErr := filepath.Rel(p.Root, d)
			if relErr != nil {
				rel = d
			}
			leftover = append(leftover, rel)
		}
	}
	sort.Strings(leftover)
	res.Leftover = len(leftover)

	verb := "would move"
	if cfg.update {
		verb = "moved"
	}
	_, _ = fmt.Fprintf(cfg.out, "\n%s %d, already done %d, failed/skipped %d\n", verb, res.Done, res.Already, res.Failed)
	if len(leftover) > 0 {
		_, _ = fmt.Fprintf(cfg.out, "%d old folders still hold other files and were left in place:\n", len(leftover))
		for i, d := range leftover {
			if i == 15 {
				_, _ = fmt.Fprintf(cfg.out, "  ... and %d more\n", len(leftover)-15)
				break
			}
			_, _ = fmt.Fprintf(cfg.out, "  %s\n", d)
		}
	}
	return res, nil
}
