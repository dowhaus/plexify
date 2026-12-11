// Package plextv scans TV show libraries, matches shows and episodes against TMDB,
// manages interactive review, and applies Plex-compliant TV renames.
package plextv

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/dowhaus/plexify/internal/fsutil"
	"github.com/dowhaus/plexify/internal/names"
	"github.com/dowhaus/plexify/internal/tmdb"
	"github.com/dowhaus/sets"
)

// EpRef references a specific episode on TMDB.
type EpRef struct {
	Season int    `json:"season"`
	Ep     int    `json:"ep"`
	Name   string `json:"name"`
}

func ref(e *tmdb.Episode) EpRef { return EpRef{Season: e.Season, Ep: e.Number, Name: e.Name} }

// Companion is a sidecar file (subtitles, nfo) renamed to <new stem><suffix>.
type Companion struct {
	Src    string `json:"src"`
	Suffix string `json:"suffix"`
}

// Item represents a single episode file under a show folder.
// Status: pending, auto, review, unmatched, approved, skip, done.
type Item struct {
	ID          int         `json:"id"`
	Src         string      `json:"src"`
	Companions  []Companion `json:"companions,omitempty"`
	HasSeason   bool        `json:"has_season"`
	GuessSeason int         `json:"guess_season,omitempty"`
	AltSeason   *int        `json:"alt_season,omitempty"`
	GuessEp     int         `json:"guess_ep,omitempty"`
	GuessEpEnd  int         `json:"guess_ep_end,omitempty"`
	GuessTitle  string      `json:"guess_title,omitempty"`
	Status      string      `json:"status"`
	Note        string      `json:"note,omitempty"`
	Alts        []EpRef     `json:"alts,omitempty"`
	Suggested   int         `json:"suggested,omitempty"`
	Season      int         `json:"season,omitempty"`
	Ep          int         `json:"ep,omitempty"`
	EpEnd       int         `json:"ep_end,omitempty"`
	EpName      string      `json:"ep_name,omitempty"`
	Dest        string      `json:"dest,omitempty"`
}

// Show represents a TV series folder and its discovered episode items.
type Show struct {
	Parent     string          `json:"parent,omitempty"`
	Dir        string          `json:"dir"`
	GuessName  string          `json:"guess_name"`
	GuessYear  int             `json:"guess_year,omitempty"`
	TMDBTag    int             `json:"tmdb_tag,omitempty"`
	Status     string          `json:"status"`
	Note       string          `json:"note,omitempty"`
	Candidates []tmdb.ShowCand `json:"candidates,omitempty"`
	Suggested  int             `json:"suggested,omitempty"`
	Chosen     *tmdb.ShowCand  `json:"chosen,omitempty"`
	Items      []*Item         `json:"items"`
}

func (s *Show) rel() string { return filepath.Join(s.Parent, s.Dir) }

// Plan holds the TV library scan and TMDB matching results.
type Plan struct {
	Root    string    `json:"root"`
	WithIDs bool      `json:"with_ids"`
	Created time.Time `json:"created"`
	Shows   []*Show   `json:"shows"`
}

// SavePlan atomically writes p as indented JSON to path.
func SavePlan(p *Plan, path string) error { return fsutil.SaveJSON(path, p) }

// LoadPlan reads and decodes a TV Plan from path.
func LoadPlan(path string) (*Plan, error) {
	var p Plan
	if err := fsutil.LoadJSON(path, &p); err != nil {
		return nil, err
	}
	return &p, nil
}

// MergePlan preserves already-matched or reviewed shows and episodes from prev when updating p.
// New episodes added to an already-matched show keep their "pending" status so the caller can
// resolve them without losing prior show or episode decisions.
func MergePlan(prev, p *Plan) error {
	if prev == nil || p == nil {
		return nil
	}
	if prev.Root != "" && p.Root != "" && prev.Root != p.Root {
		return fmt.Errorf("existing plan root %q does not match %q (use --overwrite to replace)", prev.Root, p.Root)
	}
	byRel := make(map[string]*Show, len(prev.Shows))
	for _, sh := range prev.Shows {
		if sh.Status != "" {
			byRel[sh.rel()] = sh
		}
	}
	for i, sh := range p.Shows {
		old, ok := byRel[sh.rel()]
		if !ok {
			continue
		}
		oldItems := make(map[string]*Item, len(old.Items))
		for _, it := range old.Items {
			oldItems[it.Src] = it
		}
		merged := make([]*Item, 0, len(sh.Items))
		for _, it := range sh.Items {
			if prevIt, exists := oldItems[it.Src]; exists && prevIt.Status != "" && prevIt.Status != "pending" {
				prevIt.ID = it.ID
				prevIt.Companions = it.Companions
				merged = append(merged, prevIt)
			} else {
				merged = append(merged, it)
			}
		}
		old.Items = merged
		p.Shows[i] = old
	}
	return nil
}

func hasSeasonChild(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if e.IsDir() {
			if _, ok := names.SeasonOfDir(e.Name()); ok {
				return true
			}
		}
	}
	return false
}

func looksLikeCategory(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	sawShow := false
	for _, e := range entries {
		if e.IsDir() {
			if _, ok := names.SeasonOfDir(e.Name()); ok {
				return false
			}
			if !fsutil.SkipDir(e.Name()) && hasSeasonChild(filepath.Join(dir, e.Name())) {
				sawShow = true
			}
		} else if fsutil.IsVideo(e.Name()) {
			return false
		}
	}
	return sawShow
}

// Scan discovers show folders (including under category folders) and their video files.
// only, if non-empty, filters by lower-cased show folder name.
func Scan(root string, only sets.Set[string]) (shows []*Show, loose int, err error) {
	if strings.TrimSpace(root) == "" {
		return nil, 0, errors.New("plextv: root directory is required")
	}
	root, err = filepath.Abs(root)
	if err != nil {
		return nil, 0, err
	}
	slog.Debug("scanning TV library", "root", root)

	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, 0, err
	}
	nextID := 1
	add := func(parent, dir string) error {
		if only.Len() > 0 && !only.Contains(strings.ToLower(dir)) {
			return nil
		}
		sh, err := scanShow(root, parent, dir, &nextID)
		if err != nil {
			return err
		}
		if sh != nil {
			shows = append(shows, sh)
		}
		return nil
	}

	for _, e := range entries {
		name := e.Name()
		if !e.IsDir() {
			if fsutil.IsVideo(name) {
				loose++
			}
			continue
		}
		if fsutil.SkipDir(name) {
			continue
		}
		if looksLikeCategory(filepath.Join(root, name)) {
			kids, err := os.ReadDir(filepath.Join(root, name))
			if err != nil {
				return nil, 0, err
			}
			for _, k := range kids {
				if k.IsDir() && !fsutil.SkipDir(k.Name()) {
					if err := add(name, k.Name()); err != nil {
						return nil, 0, err
					}
				}
			}
			continue
		}
		if err := add("", name); err != nil {
			return nil, 0, err
		}
	}
	return shows, loose, nil
}

func folderSeason(relInShow string) (int, bool) {
	dir := filepath.Dir(relInShow)
	if dir == "." {
		return 0, false
	}
	parts := strings.Split(dir, string(filepath.Separator))
	for _, p := range slices.Backward(parts) {
		if n, ok := names.SeasonOfDir(p); ok {
			return n, true
		}
	}
	return 0, false
}

func scanShow(root, parent, dir string, nextID *int) (*Show, error) {
	showAbs := filepath.Join(root, parent, dir)
	name, year, tag := names.ParseShowFolder(dir)
	sh := &Show{Parent: parent, Dir: dir, GuessName: name, GuessYear: year, TMDBTag: tag}

	err := filepath.WalkDir(showAbs, func(path string, d fs.DirEntry, werr error) error {
		if werr != nil {
			return werr
		}
		if d.IsDir() {
			if path != showAbs && fsutil.SkipDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if !fsutil.IsVideo(d.Name()) {
			return nil
		}
		relRoot, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return relErr
		}
		relShow, relErr := filepath.Rel(showAbs, path)
		if relErr != nil {
			return relErr
		}
		stem := strings.TrimSuffix(d.Name(), filepath.Ext(d.Name()))

		fSeason, hasF := folderSeason(relShow)
		g := names.ParseEpisode(stem, fSeason, hasF)
		it := &Item{
			ID:         *nextID,
			Src:        relRoot,
			Status:     "pending",
			GuessEp:    g.Ep,
			GuessEpEnd: g.EpEnd,
			GuessTitle: g.Title,
		}
		*nextID++
		switch {
		case g.HasSeason:
			it.HasSeason, it.GuessSeason = true, g.Season
			if hasF && fSeason != g.Season {
				a := fSeason
				it.AltSeason = &a
			}
		case hasF:
			it.HasSeason, it.GuessSeason = true, fSeason
		}
		it.Companions = findSidecars(filepath.Dir(path), filepath.Dir(relRoot), stem)
		sh.Items = append(sh.Items, it)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(sh.Items) == 0 {
		return nil, nil
	}
	return sh, nil
}

func findSidecars(dirAbs, dirRel, stem string) []Companion {
	entries, err := os.ReadDir(dirAbs)
	if err != nil {
		return nil
	}
	var out []Companion
	for _, e := range entries {
		n := e.Name()
		if e.IsDir() || fsutil.IsVideo(n) || !strings.HasPrefix(n, stem+".") {
			continue
		}
		out = append(out, Companion{Src: filepath.Join(dirRel, n), Suffix: n[len(stem):]})
	}
	return out
}

// ShowSummary holds aggregate counts from ShowPlan.
type ShowSummary struct {
	Shows     int
	Episodes  int
	Auto      int
	Approved  int
	Done      int
	Review    int
	Unmatched int
	Skipped   int
}

// ShowPlan prints a summary of p (or per-episode details when verbose is true or status is set).
func ShowPlan(p *Plan, verbose bool, status string, out io.Writer) (ShowSummary, error) {
	if p == nil {
		return ShowSummary{}, errors.New("plextv: plan is nil")
	}
	if out == nil {
		out = os.Stdout
	}
	var sum ShowSummary
	sum.Shows = len(p.Shows)
	for _, sh := range p.Shows {
		sum.Episodes += len(sh.Items)
		c := map[string]int{}
		var matching []*Item
		for _, it := range sh.Items {
			c[it.Status]++
			if status == "" || it.Status == status {
				matching = append(matching, it)
			}
		}
		sum.Auto += c["auto"]
		sum.Approved += c["approved"]
		sum.Done += c["done"]
		sum.Review += c["review"]
		sum.Unmatched += c["unmatched"]
		sum.Skipped += c["skip"]

		if status != "" && sh.Status != status && len(matching) == 0 {
			continue
		}

		if sh.Chosen != nil {
			_, _ = fmt.Fprintf(out, "[%-9s] %-35s -> %s (%d) tmdb-%d  [%d ok, %d review, %d unmatched]\n",
				sh.Status, sh.rel(), sh.Chosen.Name, sh.Chosen.Year, sh.Chosen.ID,
				c["auto"]+c["approved"]+c["done"], c["review"], c["unmatched"])
		} else {
			_, _ = fmt.Fprintf(out, "[%-9s] %-35s (guessed %q %d, %d files)\n",
				sh.Status, sh.rel(), sh.GuessName, sh.GuessYear, len(sh.Items))
		}
		if verbose || status != "" {
			for _, it := range matching {
				if it.Dest != "" {
					_, _ = fmt.Fprintf(out, "  [%-9s] %s -> %s\n", it.Status, it.Src, it.Dest)
				} else {
					_, _ = fmt.Fprintf(out, "  [%-9s] %s (%s)\n", it.Status, it.Src, it.Note)
				}
			}
		}
	}
	_, _ = fmt.Fprintf(out, "\nshows=%d episodes=%d auto=%d approved=%d done=%d review=%d unmatched=%d skip=%d\n",
		sum.Shows, sum.Episodes, sum.Auto, sum.Approved, sum.Done, sum.Review, sum.Unmatched, sum.Skipped)
	return sum, nil
}

// ResolverOption configures a Resolver created by NewResolver.
type ResolverOption func(*Resolver)

// WithIDs controls whether {tmdb-ID} tags are included in show folder names.
func WithIDs(withIDs bool) ResolverOption {
	return func(r *Resolver) {
		r.withIDs = withIDs
	}
}

// Resolver matches TV shows and episodes against TMDB.
type Resolver struct {
	tv      tmdb.TVSearcher
	withIDs bool
}

// NewResolver constructs a Resolver backed by tv.
func NewResolver(tv tmdb.TVSearcher, opts ...ResolverOption) (*Resolver, error) {
	if tv == nil {
		return nil, errors.New("plextv: tmdb TV searcher is required")
	}
	r := &Resolver{tv: tv}
	for _, opt := range opts {
		if opt != nil {
			opt(r)
		}
	}
	return r, nil
}

func seasonKeys(m map[int][]tmdb.Episode) []int {
	keys := make([]int, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Ints(keys)
	return keys
}

func findEp(seasons map[int][]tmdb.Episode, season, n int) *tmdb.Episode {
	eps := seasons[season]
	for i := range eps {
		if eps[i].Number == n {
			return &eps[i]
		}
	}
	return nil
}

func bestTitleMatch(seasons map[int][]tmdb.Episode, title string, skip *tmdb.Episode) *tmdb.Episode {
	if title == "" {
		return nil
	}
	var exact, loose []*tmdb.Episode
	for _, s := range seasonKeys(seasons) {
		eps := seasons[s]
		for i := range eps {
			e := &eps[i]
			if skip != nil && e.Season == skip.Season && e.Number == skip.Number {
				continue
			}
			if names.GenericEpisodeName(e.Name) {
				continue
			}
			if names.Norm(e.Name) == names.Norm(title) {
				exact = append(exact, e)
			} else if names.Similar(title, e.Name) {
				loose = append(loose, e)
			}
		}
	}
	if len(exact) > 0 {
		return exact[0]
	}
	if len(loose) == 1 {
		return loose[0]
	}
	return nil
}

func fit(items []*Item, seasons map[int][]tmdb.Episode) (exist, titled, withTitle int) {
	for _, it := range items {
		if !it.HasSeason || it.GuessEp == 0 {
			continue
		}
		if it.GuessTitle != "" {
			withTitle++
		}
		if e := findEp(seasons, it.GuessSeason, it.GuessEp); e != nil {
			exist++
			if it.GuessTitle != "" && names.Similar(it.GuessTitle, e.Name) {
				titled++
			}
		}
	}
	return exist, titled, withTitle
}

func (r *Resolver) setItem(sh *Show, it *Item, season, ep, epEnd int, name, status string) {
	it.Season, it.Ep, it.EpEnd, it.EpName, it.Status = season, ep, epEnd, name, status
	c := *sh.Chosen
	it.Dest = names.TVDestPath(sh.Parent, c.Name, c.Year, c.ID, season, ep, epEnd, name, filepath.Ext(it.Src), r.withIDs)
	if it.Dest == it.Src {
		it.Status = "done"
	}
}

func (r *Resolver) chooseShow(ctx context.Context, sh *Show, c tmdb.ShowCand, status string) error {
	sh.Chosen = &c
	sh.Status = status
	return r.ResolveShow(ctx, sh)
}

// ResolveShow resolves all episode items in sh using sh.Chosen's TMDB season data.
func (r *Resolver) ResolveShow(ctx context.Context, sh *Show) error {
	seasons, err := r.tv.Seasons(ctx, sh.Chosen.ID)
	if err != nil {
		return err
	}
	for _, it := range sh.Items {
		r.resolveItem(sh, it, seasons)
	}
	return nil
}

// ResolvePending resolves only "pending" episode items in an already-matched show.
func (r *Resolver) ResolvePending(ctx context.Context, sh *Show) error {
	if sh.Chosen == nil {
		return nil
	}
	hasPending := false
	for _, it := range sh.Items {
		if it.Status == "" || it.Status == "pending" {
			hasPending = true
			break
		}
	}
	if !hasPending {
		return nil
	}
	seasons, err := r.tv.Seasons(ctx, sh.Chosen.ID)
	if err != nil {
		return err
	}
	for _, it := range sh.Items {
		if it.Status == "" || it.Status == "pending" {
			r.resolveItem(sh, it, seasons)
		}
	}
	return nil
}

func (r *Resolver) resolveItem(sh *Show, it *Item, seasons map[int][]tmdb.Episode) {
	it.Status, it.Note, it.Alts, it.Suggested = "", "", nil, 0
	it.Season, it.Ep, it.EpEnd, it.EpName, it.Dest = 0, 0, 0, "", ""

	if it.GuessEp == 0 {
		it.Status, it.Note = "unmatched", "no episode number found in the filename"
		return
	}
	if !it.HasSeason {
		it.Status, it.Note = "unmatched", "can't tell which season (not in the folder or filename)"
		return
	}
	season := it.GuessSeason
	main := findEp(seasons, season, it.GuessEp)
	if main == nil {
		it.Status = "unmatched"
		it.Note = fmt.Sprintf("TMDB has no S%02dE%02d for this show", season, it.GuessEp)
		if alt := bestTitleMatch(seasons, it.GuessTitle, nil); alt != nil {
			it.Status = "review"
			it.Alts = []EpRef{ref(alt)}
			it.Suggested = 1
			it.Note += fmt.Sprintf("; the title matches S%02dE%02d", alt.Season, alt.Number)
		}
		return
	}
	if it.AltSeason != nil {
		it.Status = "review"
		it.Note = fmt.Sprintf("folder says season %d but the filename says season %d", *it.AltSeason, season)
		it.Alts = []EpRef{ref(main)}
		if alt := findEp(seasons, *it.AltSeason, it.GuessEp); alt != nil {
			it.Alts = append(it.Alts, ref(alt))
		}
		it.Suggested = 1
		return
	}
	if it.GuessEpEnd > it.GuessEp {
		for n := it.GuessEp + 1; n <= it.GuessEpEnd; n++ {
			if findEp(seasons, season, n) == nil {
				it.Status = "unmatched"
				it.Note = fmt.Sprintf("TMDB has no S%02dE%02d", season, n)
				return
			}
		}
		r.setItem(sh, it, season, it.GuessEp, it.GuessEpEnd, "", "auto")
		return
	}
	if it.GuessTitle != "" && !names.GenericEpisodeName(main.Name) && !names.Similar(it.GuessTitle, main.Name) {
		it.Status = "review"
		it.Note = fmt.Sprintf("title %q doesn't match TMDB's %q for that number", it.GuessTitle, main.Name)
		it.Alts = []EpRef{ref(main)}
		it.Suggested = 1
		if alt := bestTitleMatch(seasons, it.GuessTitle, main); alt != nil {
			it.Alts = append(it.Alts, ref(alt))
			if names.Norm(alt.Name) == names.Norm(it.GuessTitle) {
				it.Suggested = 2
			}
		}
		return
	}
	r.setItem(sh, it, season, main.Number, 0, main.Name, "auto")
}

// MarkDuplicates downgrades duplicate destination claims to "review".
func MarkDuplicates(p *Plan) {
	seen := map[string]*Item{}
	for _, sh := range p.Shows {
		if sh.Status != "auto" && sh.Status != "approved" {
			continue
		}
		for _, it := range sh.Items {
			if it.Dest == "" || (it.Status != "auto" && it.Status != "approved") {
				continue
			}
			k := strings.ToLower(it.Dest)
			if first, ok := seen[k]; ok {
				if it.Status == "auto" {
					it.Status = "review"
					it.Note = "same episode as " + first.Src
					it.Alts, it.Suggested = nil, 0
				}
				continue
			}
			seen[k] = it
		}
	}
}

// MatchShow looks up sh on TMDB and resolves its episodes if a single confident match is found.
func (r *Resolver) MatchShow(ctx context.Context, sh *Show) error {
	if sh.TMDBTag > 0 {
		c, err := r.tv.ShowByID(ctx, sh.TMDBTag)
		if err == nil {
			sh.Candidates = []tmdb.ShowCand{c}
			return r.chooseShow(ctx, sh, c, "auto")
		}
		if errors.Is(err, tmdb.ErrAuth) {
			return err
		}
		sh.Note = fmt.Sprintf("{tmdb-%d} in the folder name didn't resolve (%v); searched by name instead", sh.TMDBTag, err)
	}
	if sh.GuessName == "" {
		sh.Status = "unmatched"
		return nil
	}
	all, err := r.tv.SearchShow(ctx, sh.GuessName, sh.GuessYear)
	if err != nil {
		return err
	}
	if len(all) == 0 && sh.GuessYear > 0 {
		if all, err = r.tv.SearchShow(ctx, sh.GuessName, 0); err != nil {
			return err
		}
	}
	if len(all) == 0 {
		sh.Status = "unmatched"
		return nil
	}

	var exact []tmdb.ShowCand
	for _, c := range all {
		if names.Norm(c.Name) == names.Norm(sh.GuessName) ||
			(c.OrigName != "" && names.Norm(c.OrigName) == names.Norm(sh.GuessName)) {
			exact = append(exact, c)
		}
	}
	sort.SliceStable(exact, func(i, j int) bool { return exact[i].Popularity > exact[j].Popularity })
	pool := exact
	if sh.GuessYear > 0 {
		var strict, near []tmdb.ShowCand
		for _, c := range exact {
			switch c.Year - sh.GuessYear {
			case 0:
				strict = append(strict, c)
			case 1, -1:
				near = append(near, c)
			}
		}
		pool = near
		if len(strict) > 0 {
			pool = strict
		}
	}
	if len(pool) == 1 {
		sh.Candidates = []tmdb.ShowCand{pool[0]}
		return r.chooseShow(ctx, sh, pool[0], "auto")
	}

	display := append([]tmdb.ShowCand{}, pool...)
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
	sh.Candidates = display
	sh.Status = "review"
	sh.Suggested = 0

	probe := min(len(pool), 4)
	if probe == 0 {
		probe = min(3, len(display))
	}
	type fitRes struct {
		score, titled, withTitle int
		ok                       bool
	}
	res := make([]fitRes, probe)
	for i := range probe {
		seasons, err := r.tv.Seasons(ctx, display[i].ID)
		if errors.Is(err, tmdb.ErrAuth) {
			return err
		}
		if err != nil {
			continue
		}
		exist, titled, withTitle := fit(sh.Items, seasons)
		display[i].Fit = fmt.Sprintf("%d of %d files exist there, %d with matching titles", exist, len(sh.Items), titled)
		res[i] = fitRes{exist + 2*titled, titled, withTitle, true}
	}
	best, bestScore, second := 0, -1, -1
	for i, f := range res {
		if !f.ok {
			continue
		}
		if f.score > bestScore {
			second, best, bestScore = bestScore, i+1, f.score
		} else if f.score > second {
			second = f.score
		}
	}
	switch {
	case len(pool) > 1:
		sh.Suggested = 1
		if best > 0 && bestScore > second {
			sh.Suggested = best
		}
	case len(pool) == 0 && best > 0:
		if f := res[best-1]; f.titled >= 3 && f.titled*2 >= f.withTitle {
			sh.Suggested = best
		}
	}
	return nil
}

func collides(p *Plan, it *Item) *Item {
	if it.Dest == "" {
		return nil
	}
	k := strings.ToLower(it.Dest)
	for _, sh := range p.Shows {
		if sh.Status != "auto" && sh.Status != "approved" {
			continue
		}
		for _, o := range sh.Items {
			if o != it && (o.Status == "auto" || o.Status == "approved") && strings.ToLower(o.Dest) == k {
				return o
			}
		}
	}
	return nil
}
