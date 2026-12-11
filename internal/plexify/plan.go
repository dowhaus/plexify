// Package plexify scans movie libraries, matches files against TMDB,
// manages interactive review, and applies or undoes Plex-compliant renames.
package plexify

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/dowhaus/plexify/internal/fsutil"
	"github.com/dowhaus/plexify/internal/names"
	"github.com/dowhaus/plexify/internal/tmdb"
)

// Companion is a non-video file that travels with a movie (subtitles, nfo, poster).
// Suffix files are renamed to <new stem><suffix>; Keep files keep their own name.
type Companion struct {
	Src    string `json:"src"`
	Suffix string `json:"suffix,omitempty"`
	Keep   bool   `json:"keep,omitempty"`
}

// Item represents a single discovered movie file and its match/review state.
// Status values: auto (confident match), review (needs human choice),
// unmatched, approved (human picked), skip.
type Item struct {
	ID         int              `json:"id"`
	Src        string           `json:"src"`
	Companions []Companion      `json:"companions,omitempty"`
	GuessTitle string           `json:"guess_title"`
	GuessYear  int              `json:"guess_year,omitempty"`
	Part       int              `json:"part,omitempty"`
	RuntimeMin int              `json:"runtime_min,omitempty"`
	Status     string           `json:"status"`
	Candidates []tmdb.Candidate `json:"candidates,omitempty"`
	Suggested  int              `json:"suggested,omitempty"`
	Chosen     *tmdb.Candidate  `json:"chosen,omitempty"`
	Dest       string           `json:"dest,omitempty"`
}

// Plan holds the library scan and TMDB matching results to be reviewed and applied.
type Plan struct {
	Root    string    `json:"root"`
	Boxed   string    `json:"boxed"`
	WithIDs bool      `json:"with_ids"`
	Created time.Time `json:"created"`
	Items   []*Item   `json:"items"`
}

// Choose records the selected TMDB candidate, status, and destination path on it.
func Choose(p *Plan, it *Item, c tmdb.Candidate, status string) {
	it.Chosen = &c
	it.Status = status
	it.Dest = names.DestPath(c.Title, c.Year, c.ID, it.Part, filepath.Ext(it.Src), p.WithIDs)
}

// SavePlan atomically writes p as indented JSON to path.
func SavePlan(p *Plan, path string) error {
	return fsutil.SaveJSON(path, p)
}

// LoadPlan reads and decodes a Plan from path.
func LoadPlan(path string) (*Plan, error) {
	var p Plan
	if err := fsutil.LoadJSON(path, &p); err != nil {
		return nil, err
	}
	return &p, nil
}

// MergePlan preserves already-matched or reviewed items from prev when updating p.
// Items in p whose Src matches an item in prev with a non-empty Status keep their
// prior Status, Candidates, Suggested, Chosen, Dest, and RuntimeMin.
func MergePlan(prev, p *Plan) error {
	if prev == nil || p == nil {
		return nil
	}
	if prev.Root != "" && p.Root != "" && prev.Root != p.Root {
		return fmt.Errorf("existing plan root %q does not match %q (use --overwrite to replace)", prev.Root, p.Root)
	}
	bySrc := make(map[string]*Item, len(prev.Items))
	for _, it := range prev.Items {
		if it.Status != "" {
			bySrc[it.Src] = it
		}
	}
	for i, it := range p.Items {
		old, ok := bySrc[it.Src]
		if !ok {
			continue
		}
		old.ID = it.ID
		old.Companions = it.Companions
		p.Items[i] = old
	}
	return nil
}

// Scan finds video files under root. Files already in a "Title (Year)" folder
// with a matching filename are counted in already and left untouched.
func Scan(root, boxed string, limit int) (items []*Item, already int, err error) {
	if strings.TrimSpace(root) == "" {
		return nil, 0, errors.New("plexify: root directory is required")
	}
	root, err = filepath.Abs(root)
	if err != nil {
		return nil, 0, err
	}
	slog.Debug("scanning library", "root", root, "boxed", boxed, "limit", limit)

	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, werr error) error {
		if werr != nil {
			return werr
		}
		if d.IsDir() {
			if path != root && fsutil.SkipDir(d.Name()) {
				slog.Debug("skipping directory", "dir", d.Name())
				return filepath.SkipDir
			}
			return nil
		}
		if !fsutil.IsVideo(d.Name()) {
			return nil
		}
		if limit > 0 && len(items) >= limit {
			return filepath.SkipAll
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return relErr
		}
		dir := filepath.Dir(rel)
		stem := strings.TrimSuffix(d.Name(), filepath.Ext(d.Name()))

		if dir != "." && !strings.Contains(dir, string(filepath.Separator)) &&
			names.IsCompliantDir(dir) && strings.HasPrefix(stem, dir) {
			already++
			slog.Debug("already compliant", "src", rel)
			return nil
		}

		inBoxed := boxed != "" && strings.EqualFold(strings.Split(rel, string(filepath.Separator))[0], boxed) && dir != "."
		folder := ""
		if dir != "." && !inBoxed {
			folder = filepath.Base(dir)
		}
		g := names.GuessFrom(stem, folder, inBoxed)

		it := &Item{
			ID:         len(items) + 1,
			Src:        rel,
			GuessTitle: g.Title,
			GuessYear:  g.Year,
			Part:       g.Part,
			Companions: findCompanions(root, rel, stem),
		}
		slog.Debug("discovered video", "id", it.ID, "src", it.Src, "guess_title", it.GuessTitle, "guess_year", it.GuessYear, "companions", len(it.Companions))
		items = append(items, it)
		return nil
	})
	return items, already, err
}

func findCompanions(root, rel, stem string) []Companion {
	dirAbs := filepath.Join(root, filepath.Dir(rel))
	entries, err := os.ReadDir(dirAbs)
	if err != nil {
		return nil
	}
	videos := 0
	for _, e := range entries {
		if !e.IsDir() && fsutil.IsVideo(e.Name()) {
			videos++
		}
	}
	alone := videos == 1 && filepath.Dir(rel) != "."
	var out []Companion
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || name == filepath.Base(rel) || fsutil.IsVideo(name) {
			continue
		}
		cRel := filepath.Join(filepath.Dir(rel), name)
		switch {
		case strings.HasPrefix(name, stem+"."):
			out = append(out, Companion{Src: cRel, Suffix: name[len(stem):]})
		case alone && !strings.HasPrefix(name, "."):
			out = append(out, Companion{Src: cRel, Keep: true})
		}
	}
	return out
}

// Show prints plan items (optionally filtered by status) and returns status counts.
func Show(p *Plan, status string, out io.Writer) (map[string]int, error) {
	if p == nil {
		return nil, errors.New("plexify: plan is nil")
	}
	if out == nil {
		out = os.Stdout
	}
	counts := map[string]int{}
	for _, it := range p.Items {
		counts[it.Status]++
		if status != "" && it.Status != status {
			continue
		}
		_, _ = fmt.Fprintf(out, "[%s] %s\n", it.Status, it.Src)
		if it.Dest != "" {
			_, _ = fmt.Fprintf(out, "      -> %s\n", it.Dest)
		} else {
			_, _ = fmt.Fprintf(out, "      guessed %q (%d), %d candidates\n", it.GuessTitle, it.GuessYear, len(it.Candidates))
		}
	}
	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	_, _ = fmt.Fprint(out, "\ntotals:")
	for _, k := range keys {
		_, _ = fmt.Fprintf(out, "  %s=%d", k, counts[k])
	}
	_, _ = fmt.Fprintln(out)
	return counts, nil
}

// RuntimeProber returns a video file's duration in minutes, or 0 if unknown.
type RuntimeProber func(ctx context.Context, path string) int

// Matcher resolves a discovered Item against TMDB.
type Matcher interface {
	Match(ctx context.Context, p *Plan, it *Item) error
}

// MatchOption configures a Matcher created by NewMatcher.
type MatchOption func(*matcher)

// WithRoot sets the library root directory used when probing runtimes.
func WithRoot(root string) MatchOption {
	return func(m *matcher) {
		m.root = root
	}
}

// WithIDs controls whether {tmdb-ID} tags are included in destination paths.
func WithIDs(withIDs bool) MatchOption {
	return func(m *matcher) {
		m.withIDs = withIDs
	}
}

// WithProber sets the runtime prober used to break ties between candidates.
func WithProber(fn RuntimeProber) MatchOption {
	return func(m *matcher) {
		m.probe = fn
	}
}

type matcher struct {
	s       tmdb.Searcher
	root    string
	probe   RuntimeProber
	withIDs bool
}

// NewMatcher constructs a Matcher backed by s.
func NewMatcher(s tmdb.Searcher, opts ...MatchOption) (Matcher, error) {
	if s == nil {
		return nil, errors.New("plexify: tmdb searcher is required")
	}
	m := &matcher{s: s}
	for _, opt := range opts {
		if opt != nil {
			opt(m)
		}
	}
	return m, nil
}

func (m *matcher) Match(ctx context.Context, p *Plan, it *Item) error {
	if it.GuessTitle == "" {
		it.Status = "unmatched"
		slog.Debug("empty title guess, marking unmatched", "src", it.Src)
		return nil
	}
	all, err := m.s.Search(ctx, it.GuessTitle, it.GuessYear)
	if err != nil {
		return err
	}
	if len(all) == 0 && it.GuessYear > 0 {
		if all, err = m.s.Search(ctx, it.GuessTitle, 0); err != nil {
			return err
		}
	}
	if len(all) == 0 {
		it.Status = "unmatched"
		slog.Debug("no TMDB results", "src", it.Src, "title", it.GuessTitle)
		return nil
	}

	var exact []tmdb.Candidate
	for _, c := range all {
		if names.Norm(c.Title) == names.Norm(it.GuessTitle) ||
			(c.OrigTitle != "" && names.Norm(c.OrigTitle) == names.Norm(it.GuessTitle)) {
			exact = append(exact, c)
		}
	}
	sort.SliceStable(exact, func(i, j int) bool { return exact[i].Popularity > exact[j].Popularity })

	pool := exact
	if it.GuessYear > 0 {
		var strict, near []tmdb.Candidate
		for _, c := range exact {
			switch c.Year - it.GuessYear {
			case 0:
				strict = append(strict, c)
			case 1, -1:
				near = append(near, c)
			}
		}
		if len(strict) > 0 {
			pool = strict
		} else {
			pool = near
		}
	}

	display := append([]tmdb.Candidate{}, pool...)
	for _, c := range all {
		if len(display) >= 6 {
			break
		}
		dup := false
		for _, d := range display {
			if d.ID == c.ID {
				dup = true
				break
			}
		}
		if !dup {
			display = append(display, c)
		}
	}
	it.Candidates = display

	if len(pool) == 1 {
		Choose(p, it, pool[0], "auto")
		slog.Debug("matched automatically", "src", it.Src, "dest", it.Dest)
		return nil
	}

	it.Status = "review"
	if len(pool) > 1 {
		it.Suggested = 1
		if m.probe != nil {
			if rt := m.probe(ctx, filepath.Join(m.root, it.Src)); rt > 0 {
				it.RuntimeMin = rt
				it.Suggested = m.pickByRuntime(ctx, it, rt, len(pool))
			}
		}
	}
	slog.Debug("marked for review", "src", it.Src, "candidates", len(it.Candidates), "suggested", it.Suggested)
	return nil
}

func (m *matcher) pickByRuntime(ctx context.Context, it *Item, fileMin, poolLen int) int {
	best, bestIdx, hits := 0, 1, 0
	for i := 0; i < poolLen && i < 4; i++ {
		c := it.Candidates[i]
		if c.Runtime == 0 {
			if full, err := m.s.Movie(ctx, c.ID); err == nil {
				it.Candidates[i].Runtime = full.Runtime
				c = it.Candidates[i]
			}
		}
		d := c.Runtime - fileMin
		if d < 0 {
			d = -d
		}
		if c.Runtime > 0 && d <= 5 {
			hits++
			if hits == 1 || d < best {
				best, bestIdx = d, i+1
			}
		}
	}
	if hits == 0 {
		return 1
	}
	return bestIdx
}

// ProbeRuntime runs ffprobe to determine a video file's runtime in minutes.
func ProbeRuntime(ctx context.Context, path string) int {
	//nolint:gosec // path is a local media file discovered under the library root
	out, err := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-show_entries", "format=duration",
		"-of", "default=nw=1:nk=1", path).Output()
	if err != nil {
		return 0
	}
	secs, err := strconv.ParseFloat(strings.TrimSpace(string(out)), 64)
	if err != nil {
		return 0
	}
	return int(secs/60 + 0.5)
}
