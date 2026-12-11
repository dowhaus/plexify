package plextv_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dowhaus/plexify/internal/fsutil"
	"github.com/dowhaus/plexify/internal/names"
	"github.com/dowhaus/plexify/internal/plextv"
	"github.com/dowhaus/plexify/internal/tmdb"
	"github.com/dowhaus/sets"
)

type fakeTV struct {
	shows   map[string][]tmdb.ShowCand
	byID    map[int]tmdb.ShowCand
	seasons map[int]map[int][]tmdb.Episode
}

func (f fakeTV) SearchShow(_ context.Context, name string, year int) ([]tmdb.ShowCand, error) {
	var out []tmdb.ShowCand
	for _, s := range f.shows[names.Norm(name)] {
		if year == 0 || s.Year == year {
			out = append(out, s)
		}
	}
	return out, nil
}

func (f fakeTV) ShowByID(_ context.Context, id int) (tmdb.ShowCand, error) {
	s, ok := f.byID[id]
	if !ok {
		return tmdb.ShowCand{}, tmdb.ErrNotFound
	}
	return s, nil
}

func (f fakeTV) Seasons(_ context.Context, id int) (map[int][]tmdb.Episode, error) {
	return f.seasons[id], nil
}

func newFakeTV() fakeTV {
	rock := tmdb.ShowCand{ID: 4608, Name: "30 Rock", Year: 2006, Popularity: 80}
	officeUS := tmdb.ShowCand{ID: 2316, Name: "The Office", Year: 2005, Popularity: 90}
	officeUK := tmdb.ShowCand{ID: 2996, Name: "The Office", Year: 2001, Popularity: 40}
	return fakeTV{
		shows: map[string][]tmdb.ShowCand{
			names.Norm("30 Rock"):    {rock},
			names.Norm("The Office"): {officeUS, officeUK},
		},
		byID: map[int]tmdb.ShowCand{4608: rock, 2316: officeUS, 2996: officeUK},
		seasons: map[int]map[int][]tmdb.Episode{
			4608: {
				3: {
					{Season: 3, Number: 14, Name: "The Funcooker"},
					{Season: 3, Number: 15, Name: "The Bubble"},
				},
			},
			2316: {
				1: {{Season: 1, Number: 1, Name: "Pilot"}},
				2: {{Season: 2, Number: 1, Name: "The Dundies"}},
			},
			2996: {
				1: {{Season: 1, Number: 1, Name: "Downsize"}},
			},
		},
	}
}

func writeFile(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestScanMatchReviewApplyUndo(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "loose.avi", "ignored")
	writeFile(t, root, "Current/30 Rock/Season 3/14 - The Funcooker.avi", "ep14")
	writeFile(t, root, "Current/30 Rock/Season 3/14 - The Funcooker.srt", "subs14")
	writeFile(t, root, "Current/30 Rock/Season 3/.DS_Store", "junk")
	writeFile(t, root, "The Office/Season 2/01 - The Dundies.mkv", "dundies")
	writeFile(t, root, "The Office/Season 1/01 - Wrong Title.mkv", "mismatch")

	shows, loose, err := plextv.Scan(root, sets.New[string]())
	if err != nil {
		t.Fatal(err)
	}
	if loose != 1 || len(shows) != 2 {
		t.Fatalf("Scan: shows=%d loose=%d", len(shows), loose)
	}

	r, err := plextv.NewResolver(newFakeTV(), plextv.WithIDs(true))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, sh := range shows {
		if err := r.MatchShow(ctx, sh); err != nil {
			t.Fatal(err)
		}
	}
	p := &plextv.Plan{Root: root, WithIDs: true, Shows: shows}
	plextv.MarkDuplicates(p)

	var out bytes.Buffer
	sum, err := plextv.ShowPlan(p, true, "", &out)
	if err != nil || sum.Shows != 2 || sum.Auto != 1 {
		t.Fatalf("ShowPlan: sum=%+v err=%v", sum, err)
	}
	out.Reset()
	if _, err := plextv.ShowPlan(p, false, "review", &out); err != nil || !strings.Contains(out.String(), "The Office") {
		t.Fatalf("ShowPlan filtered: out=%q err=%v", out.String(), err)
	}

	// Review picks suggested US Office (candidate 1) and approves mismatched episode via "1".
	planPath := filepath.Join(t.TempDir(), "tv-plan.json")
	res, err := plextv.Review(ctx, p, planPath, r, plextv.WithReviewIO(strings.NewReader("\n1\n"), &out))
	if err != nil || res.ShowsReviewed != 1 || res.EpisodesReviewed != 1 {
		t.Fatalf("Review: res=%+v err=%v", res, err)
	}
	out.Reset()
	if _, err := plextv.ShowPlan(p, false, "approved", &out); err != nil || !strings.Contains(out.String(), "Wrong Title") {
		t.Fatalf("ShowPlan approved: out=%q err=%v", out.String(), err)
	}

	// Dry-run Apply changes nothing.
	out.Reset()
	dryRes, err := plextv.Apply(p, plextv.WithApplyIO(nil, &out))
	if err != nil || dryRes.Done != 3 {
		t.Fatalf("dry Apply: res=%+v err=%v", dryRes, err)
	}
	if !fsutil.Exists(filepath.Join(root, "Current/30 Rock/Season 3/14 - The Funcooker.avi")) {
		t.Fatal("dry-run moved source file")
	}

	// Real Apply with WithUpdate(true).
	manifest := filepath.Join(t.TempDir(), "m.jsonl")
	appRes, err := plextv.Apply(p, plextv.WithUpdate(true), plextv.WithYes(true), plextv.WithManifest(manifest), plextv.WithApplyIO(nil, &out))
	if err != nil || appRes.Done != 3 {
		t.Fatalf("update Apply: res=%+v err=%v", appRes, err)
	}
	want := filepath.Join(root, "Current/30 Rock (2006) {tmdb-4608}/Season 03/30 Rock (2006) - s03e14 - The Funcooker.avi")
	if !fsutil.Exists(want) {
		t.Fatalf("missing moved episode at %s", want)
	}
	if fsutil.Exists(filepath.Join(root, "Current/30 Rock/Season 3")) {
		t.Error("expected old Season 3 dir with only .DS_Store to be removed")
	}

	// Undo restores files.
	uRes, err := fsutil.Undo(manifest, fsutil.WithUndoUpdate(true), fsutil.WithUndoOut(&out))
	if err != nil || uRes.Restored != 4 {
		t.Fatalf("Undo: res=%+v err=%v", uRes, err)
	}
}

func TestMergePlanAndResolvePending(t *testing.T) {
	rock := tmdb.ShowCand{ID: 4608, Name: "30 Rock", Year: 2006}
	prev := &plextv.Plan{
		Root: "/media/TV",
		Shows: []*plextv.Show{
			{
				Dir: "30 Rock", Status: "approved", Chosen: &rock,
				Items: []*plextv.Item{{ID: 1, Src: "30 Rock/Season 3/14.avi", Status: "skip"}},
			},
		},
	}
	curr := &plextv.Plan{
		Root: "/media/TV",
		Shows: []*plextv.Show{
			{
				Dir: "30 Rock",
				Items: []*plextv.Item{
					{ID: 1, Src: "30 Rock/Season 3/14.avi", Status: "pending"},
					{ID: 2, Src: "30 Rock/Season 3/15 - The Bubble.avi", Status: "pending", HasSeason: true, GuessSeason: 3, GuessEp: 15, GuessTitle: "The Bubble"},
				},
			},
		},
	}
	if err := plextv.MergePlan(prev, curr); err != nil {
		t.Fatal(err)
	}
	r, err := plextv.NewResolver(newFakeTV())
	if err != nil {
		t.Fatal(err)
	}
	if err := r.ResolvePending(context.Background(), curr.Shows[0]); err != nil {
		t.Fatal(err)
	}
	if curr.Shows[0].Items[0].Status != "skip" {
		t.Errorf("expected ep14 to remain skip, got %s", curr.Shows[0].Items[0].Status)
	}
	if curr.Shows[0].Items[1].Status != "auto" {
		t.Errorf("expected ep15 to resolve to auto, got %s (%s)", curr.Shows[0].Items[1].Status, curr.Shows[0].Items[1].Note)
	}
	if err := plextv.MergePlan(&plextv.Plan{Root: "/other"}, curr); err == nil {
		t.Error("expected error when roots differ")
	}
}
