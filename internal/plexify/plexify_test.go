package plexify_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dowhaus/plexify/internal/names"
	"github.com/dowhaus/plexify/internal/plexify"
	"github.com/dowhaus/plexify/internal/tmdb"
)

type fakeTMDB struct {
	results map[string][]tmdb.Candidate
	movies  map[int]tmdb.Candidate
	err     error
}

func (f fakeTMDB) Search(_ context.Context, title string, year int) ([]tmdb.Candidate, error) {
	if f.err != nil {
		return nil, f.err
	}
	var out []tmdb.Candidate
	for _, c := range f.results[names.Norm(title)] {
		if year == 0 || c.Year == year {
			out = append(out, c)
		}
	}
	return out, nil
}

func (f fakeTMDB) Movie(_ context.Context, id int) (tmdb.Candidate, error) {
	if f.err != nil {
		return tmdb.Candidate{}, f.err
	}
	c, ok := f.movies[id]
	if !ok {
		return tmdb.Candidate{}, errors.New("not found")
	}
	return c, nil
}

func newFake() fakeTMDB {
	crash96 := tmdb.Candidate{ID: 1, Title: "Crash", Year: 1996, Popularity: 10, Runtime: 100}
	crash04 := tmdb.Candidate{ID: 2, Title: "Crash", Year: 2004, Popularity: 50, Runtime: 112}
	temple := tmdb.Candidate{ID: 87, Title: "Indiana Jones and the Temple of Doom", Year: 1984, Popularity: 40}
	return fakeTMDB{
		results: map[string][]tmdb.Candidate{
			names.Norm("Crash"): {crash04, crash96},
			names.Norm("Indiana Jones and the Temple of Doom"): {temple},
			names.Norm("Temple of Doom"):                       {temple},
		},
		movies: map[int]tmdb.Candidate{1: crash96, 2: crash04, 87: temple},
	}
}

func writeFile(t *testing.T, root, rel, content string) {
	t.Helper()
	path := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func tree(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(root, path)
			out = append(out, rel)
		}
		return nil
	})
	return out
}

func fileExists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func TestMatchDecisions(t *testing.T) {
	if _, err := plexify.NewMatcher(nil); err == nil {
		t.Fatal("expected error when searcher is nil")
	}

	ctx := context.Background()
	p := &plexify.Plan{WithIDs: true}
	f := newFake()
	m, err := plexify.NewMatcher(f, plexify.WithRoot("/x"), plexify.WithIDs(true))
	if err != nil {
		t.Fatal(err)
	}

	// Ambiguous: two films called Crash, no year -> review, most popular suggested.
	it := &plexify.Item{Src: "Crash/crash.avi", GuessTitle: "Crash"}
	if err := m.Match(ctx, p, it); err != nil {
		t.Fatal(err)
	}
	if it.Status != "review" || it.Suggested != 1 || it.Candidates[0].Year != 2004 {
		t.Errorf("ambiguous crash: %+v", it)
	}

	// Runtime tiebreak: 99-minute file suggests the 1996 film (100 min).
	mProbe, err := plexify.NewMatcher(f, plexify.WithRoot("/x"), plexify.WithProber(func(context.Context, string) int { return 99 }))
	if err != nil {
		t.Fatal(err)
	}
	it = &plexify.Item{Src: "Crash/crash.avi", GuessTitle: "Crash"}
	if err := mProbe.Match(ctx, p, it); err != nil {
		t.Fatal(err)
	}
	if it.Status != "review" || it.Candidates[it.Suggested-1].Year != 1996 {
		t.Errorf("runtime tiebreak: %+v", it)
	}

	// Year disambiguates -> auto.
	it = &plexify.Item{Src: "Crash/crash_1996.avi", GuessTitle: "Crash", GuessYear: 1996}
	if err := m.Match(ctx, p, it); err != nil {
		t.Fatal(err)
	}
	if it.Status != "auto" || it.Chosen.ID != 1 || !strings.Contains(it.Dest, "Crash (1996) {tmdb-1}") {
		t.Errorf("year crash: %+v", it)
	}

	// Single exact title -> auto.
	it = &plexify.Item{Src: "x.avi", GuessTitle: "Indiana Jones and the Temple of Doom"}
	if err := m.Match(ctx, p, it); err != nil {
		t.Fatal(err)
	}
	if it.Status != "auto" {
		t.Errorf("exact single: %+v", it)
	}

	// Fuzzy-only hit -> review with no suggestion.
	it = &plexify.Item{Src: "x.avi", GuessTitle: "Temple of Doom"}
	if err := m.Match(ctx, p, it); err != nil {
		t.Fatal(err)
	}
	if it.Status != "review" || it.Suggested != 0 || len(it.Candidates) != 1 {
		t.Errorf("fuzzy: %+v", it)
	}

	// Empty title guess -> unmatched.
	it = &plexify.Item{Src: "x.avi", GuessTitle: ""}
	if err := m.Match(ctx, p, it); err != nil {
		t.Fatal(err)
	}
	if it.Status != "unmatched" {
		t.Errorf("empty guess: %+v", it)
	}

	// Nothing found -> unmatched.
	it = &plexify.Item{Src: "x.avi", GuessTitle: "Zzzzz Nonexistent"}
	if err := m.Match(ctx, p, it); err != nil {
		t.Fatal(err)
	}
	if it.Status != "unmatched" {
		t.Errorf("unmatched: %+v", it)
	}

	// Near-year fallback when strict year has no match.
	it = &plexify.Item{Src: "x.avi", GuessTitle: "Crash", GuessYear: 1997}
	if err := m.Match(ctx, p, it); err != nil {
		t.Fatal(err)
	}
	if it.Status != "auto" || it.Chosen.ID != 1 {
		t.Errorf("near year: %+v", it)
	}

	// Search error propagation.
	mErr, _ := plexify.NewMatcher(fakeTMDB{err: errors.New("api down")})
	if err := mErr.Match(ctx, p, &plexify.Item{Src: "x.avi", GuessTitle: "Crash"}); err == nil {
		t.Error("expected search error")
	}

	// Runtime tiebreak fetches missing runtime via Movie() and falls back to 1 if no match within 5 min.
	fNoRT := fakeTMDB{
		results: map[string][]tmdb.Candidate{
			names.Norm("Crash"): {
				{ID: 2, Title: "Crash", Year: 2004, Popularity: 50},
				{ID: 1, Title: "Crash", Year: 1996, Popularity: 10},
			},
		},
		movies: map[int]tmdb.Candidate{
			1: {ID: 1, Title: "Crash", Year: 1996, Runtime: 100},
			2: {ID: 2, Title: "Crash", Year: 2004, Runtime: 112},
		},
	}
	mFetchRT, _ := plexify.NewMatcher(fNoRT, plexify.WithProber(func(context.Context, string) int { return 60 }))
	it = &plexify.Item{Src: "Crash/crash.avi", GuessTitle: "Crash"}
	if err := mFetchRT.Match(ctx, p, it); err != nil {
		t.Fatal(err)
	}
	if it.Suggested != 1 {
		t.Errorf("expected fallback suggestion 1, got %d", it.Suggested)
	}

	// ProbeRuntime on nonexistent file returns 0.
	if got := plexify.ProbeRuntime(ctx, filepath.Join(t.TempDir(), "missing.avi")); got != 0 {
		t.Errorf("ProbeRuntime = %d, want 0", got)
	}
}

func TestScanPlanShowApplyUndo(t *testing.T) {
	if _, _, err := plexify.Scan("", "", 0); err == nil {
		t.Fatal("expected error for empty root")
	}

	root := t.TempDir()
	writeFile(t, root, ".hidden/skip.avi", "skip")
	writeFile(t, root, "Crash/crash_1996.avi", "crash")
	writeFile(t, root, "Crash/crash_1996.srt", "subs")
	writeFile(t, root, "Crash/folder.jpg", "art")
	writeFile(t, root, "Boxed Sets/Indiana Jones/2 - Temple of Doom.avi", "temple")
	writeFile(t, root, "Already Fine (2001)/Already Fine (2001).mkv", "ok")
	writeFile(t, root, "Loose.avi", "loose")
	writeFile(t, root, "Unknowable/unknowable.avi", "?")

	items, already, err := plexify.Scan(root, "Boxed Sets", 0)
	if err != nil {
		t.Fatal(err)
	}
	if already != 1 || len(items) != 4 {
		t.Fatalf("scan: already=%d items=%d", already, len(items))
	}

	// Limit parameter caps returned items.
	limited, _, err := plexify.Scan(root, "Boxed Sets", 2)
	if err != nil || len(limited) != 2 {
		t.Fatalf("limited scan: len=%d err=%v", len(limited), err)
	}

	f := newFake()
	f.results[names.Norm("Loose")] = []tmdb.Candidate{{ID: 9, Title: "Loose", Year: 2010}}
	p := &plexify.Plan{Root: root, Boxed: "Boxed Sets", WithIDs: true, Items: items}
	m, _ := plexify.NewMatcher(f, plexify.WithRoot(root), plexify.WithIDs(true))
	for _, it := range items {
		if err := m.Match(context.Background(), p, it); err != nil {
			t.Fatal(err)
		}
	}

	byGuess := map[string]*plexify.Item{}
	for _, it := range items {
		byGuess[strings.ToLower(it.GuessTitle)] = it
	}
	crash, temple, unk := byGuess["crash"], byGuess["temple of doom"], byGuess["unknowable"]
	if crash == nil || temple == nil || unk == nil {
		t.Fatalf("missing items: %v", byGuess)
	}
	if crash.Status != "auto" || temple.Status != "review" || unk.Status != "unmatched" {
		t.Fatalf("unexpected statuses: crash=%s temple=%s unk=%s", crash.Status, temple.Status, unk.Status)
	}
	plexify.Choose(p, temple, temple.Candidates[0], "approved")

	planPath := filepath.Join(t.TempDir(), "plan.json")
	if err := plexify.SavePlan(p, planPath); err != nil {
		t.Fatal(err)
	}
	p2, err := plexify.LoadPlan(planPath)
	if err != nil {
		t.Fatal(err)
	}

	var showBuf bytes.Buffer
	counts, err := plexify.Show(p2, "", &showBuf)
	if err != nil || counts["auto"] != 2 || counts["approved"] != 1 || counts["unmatched"] != 1 {
		t.Fatalf("show: counts=%v err=%v", counts, err)
	}

	before := tree(t, root)
	var out bytes.Buffer
	manifest := filepath.Join(t.TempDir(), "m.jsonl")

	// Default Apply (WithUpdate(false)) is dry-run and changes nothing.
	dryRes, err := plexify.Apply(p2, plexify.WithApplyIO(nil, &out))
	if err != nil {
		t.Fatal(err)
	}
	if dryRes.Done != 3 {
		t.Errorf("dry-run done=%d, want 3", dryRes.Done)
	}
	if got := tree(t, root); strings.Join(got, "|") != strings.Join(before, "|") {
		t.Fatalf("dry run changed the tree: %v", got)
	}

	// Update Apply moves files and writes manifest.
	out.Reset()
	res, err := plexify.Apply(p2, plexify.WithUpdate(true), plexify.WithYes(true), plexify.WithManifest(manifest), plexify.WithApplyIO(nil, &out))
	if err != nil {
		t.Fatal(err)
	}
	if res.Done != 3 {
		t.Errorf("apply done=%d, want 3", res.Done)
	}
	for _, want := range []string{
		"Crash (1996) {tmdb-1}/Crash (1996) {tmdb-1}.avi",
		"Crash (1996) {tmdb-1}/Crash (1996) {tmdb-1}.srt",
		"Crash (1996) {tmdb-1}/folder.jpg",
		"Indiana Jones and the Temple of Doom (1984) {tmdb-87}/Indiana Jones and the Temple of Doom (1984) {tmdb-87}.avi",
		"Loose (2010) {tmdb-9}/Loose (2010) {tmdb-9}.avi",
		"Already Fine (2001)/Already Fine (2001).mkv",
		"Unknowable/unknowable.avi",
	} {
		if !fileExists(filepath.Join(root, want)) {
			t.Errorf("missing after apply: %s\n%s", want, out.String())
		}
	}
	for _, gone := range []string{"Crash", "Boxed Sets", "Loose.avi"} {
		if fileExists(filepath.Join(root, gone)) {
			t.Errorf("should be gone after apply: %s", gone)
		}
	}

	// Re-running is idempotent.
	out.Reset()
	res2, err := plexify.Apply(p2, plexify.WithUpdate(true), plexify.WithYes(true), plexify.WithManifest(manifest), plexify.WithApplyIO(nil, &out))
	if err != nil || res2.Already != 3 {
		t.Errorf("second run: res=%+v err=%v", res2, err)
	}

	// Default Undo (dry-run) changes nothing.
	out.Reset()
	undoDry, err := plexify.Undo(manifest, plexify.WithUndoOut(&out))
	if err != nil || undoDry.Restored != 5 {
		t.Errorf("undo dry-run: res=%+v err=%v", undoDry, err)
	}

	// Update Undo restores original layout.
	if _, err := plexify.Undo(manifest, plexify.WithUndoUpdate(true), plexify.WithUndoOut(&out)); err != nil {
		t.Fatal(err)
	}
	after := tree(t, root)
	if strings.Join(after, "|") != strings.Join(before, "|") {
		t.Errorf("undo mismatch\nbefore: %v\nafter:  %v", before, after)
	}
}

func TestApplySafetyGuards(t *testing.T) {
	// Refuses to overwrite existing destination.
	root := t.TempDir()
	writeFile(t, root, "a/a.avi", "new")
	writeFile(t, root, "Dup (2000)/Dup (2000).avi", "old")
	it := &plexify.Item{ID: 1, Src: "a/a.avi", Status: "approved"}
	p := &plexify.Plan{Root: root, WithIDs: false, Items: []*plexify.Item{it}}
	plexify.Choose(p, it, tmdb.Candidate{ID: 1, Title: "Dup", Year: 2000}, "approved")

	var out bytes.Buffer
	res, err := plexify.Apply(p, plexify.WithUpdate(true), plexify.WithYes(true), plexify.WithManifest(filepath.Join(t.TempDir(), "m")), plexify.WithApplyIO(nil, &out))
	if err != nil || res.Failed != 1 {
		t.Fatalf("expected 1 failed, got res=%+v err=%v", res, err)
	}
	b, _ := os.ReadFile(filepath.Join(root, "Dup (2000)", "Dup (2000).avi"))
	if string(b) != "old" || !fileExists(filepath.Join(root, "a/a.avi")) {
		t.Errorf("overwrote or moved despite conflict:\n%s", out.String())
	}

	// Rejects escaping paths.
	root2 := t.TempDir()
	writeFile(t, root2, "a.avi", "x")
	it2 := &plexify.Item{ID: 1, Src: "a.avi", Status: "approved", Chosen: &tmdb.Candidate{ID: 1}, Dest: "../escaped/a.avi"}
	p2 := &plexify.Plan{Root: root2, Items: []*plexify.Item{it2}}
	_, _ = plexify.Apply(p2, plexify.WithUpdate(true), plexify.WithYes(true), plexify.WithManifest(filepath.Join(t.TempDir(), "m")), plexify.WithApplyIO(nil, &out))
	if !fileExists(filepath.Join(root2, "a.avi")) {
		t.Errorf("moved a file to a path outside the root")
	}

	// Confirmation prompt abort.
	aborted, err := plexify.Apply(p, plexify.WithUpdate(true), plexify.WithManifest(filepath.Join(t.TempDir(), "m")), plexify.WithApplyIO(strings.NewReader("n\n"), &out))
	if err != nil || !aborted.Aborted {
		t.Errorf("expected aborted run, got %+v err=%v", aborted, err)
	}

	// Missing manifest when update=true.
	if _, err := plexify.Apply(p, plexify.WithUpdate(true), plexify.WithYes(true), plexify.WithApplyIO(nil, &out)); err == nil {
		t.Error("expected error when manifest is empty with update=true")
	}

	// Duplicate destination conflict between two items.
	root3 := t.TempDir()
	writeFile(t, root3, "1.avi", "1")
	writeFile(t, root3, "2.avi", "2")
	itA := &plexify.Item{ID: 1, Src: "1.avi", Status: "approved", Chosen: &tmdb.Candidate{ID: 1}, Dest: "Same (2000)/Same (2000).avi"}
	itB := &plexify.Item{ID: 2, Src: "2.avi", Status: "approved", Chosen: &tmdb.Candidate{ID: 1}, Dest: "same (2000)/same (2000).avi"}
	p3 := &plexify.Plan{Root: root3, Items: []*plexify.Item{itA, itB}}
	res3, err := plexify.Apply(p3, plexify.WithUpdate(true), plexify.WithYes(true), plexify.WithManifest(filepath.Join(t.TempDir(), "m")), plexify.WithApplyIO(nil, &out))
	if err != nil || res3.Failed != 1 {
		t.Errorf("expected 1 conflict failure, got %+v err=%v", res3, err)
	}
}

func TestReviewFlow(t *testing.T) {
	ctx := context.Background()
	f := newFake()
	crash := tmdb.Candidate{ID: 2, Title: "Crash", Year: 2004}
	crash96 := tmdb.Candidate{ID: 1, Title: "Crash", Year: 1996}

	p := &plexify.Plan{
		Root:    "/x",
		WithIDs: true,
		Items: []*plexify.Item{
			{ID: 1, Src: "a/crash.avi", GuessTitle: "Crash", Status: "review", Candidates: []tmdb.Candidate{crash, crash96}, Suggested: 1},
			{ID: 2, Src: "b/crash2.avi", GuessTitle: "Crash", Status: "review", Candidates: []tmdb.Candidate{crash, crash96}},
			{ID: 3, Src: "c/odd.avi", GuessTitle: "Odd", Status: "unmatched"},
			{ID: 4, Src: "d/never.avi", GuessTitle: "Never", Status: "review", Candidates: []tmdb.Candidate{crash}},
		},
	}
	planPath := filepath.Join(t.TempDir(), "plan.json")
	var out bytes.Buffer

	// item1: Enter accepts suggestion (2004); item2: picks 2 (1996); item3: skip; item4: quit.
	res, err := plexify.Review(ctx, p, planPath, f, plexify.WithReviewIO(strings.NewReader("\n2\ns\nq\n"), &out))
	if err != nil || !res.Quit || res.Reviewed != 3 {
		t.Fatalf("review1: res=%+v err=%v", res, err)
	}
	if p.Items[0].Status != "approved" || p.Items[0].Chosen.ID != 2 {
		t.Errorf("item1: %+v", p.Items[0])
	}
	if p.Items[1].Status != "approved" || p.Items[1].Chosen.ID != 1 {
		t.Errorf("item2: %+v", p.Items[1])
	}
	if p.Items[2].Status != "skip" || p.Items[3].Status != "review" {
		t.Errorf("items 3/4: %s %s", p.Items[2].Status, p.Items[3].Status)
	}

	saved, err := plexify.LoadPlan(planPath)
	if err != nil {
		t.Fatal(err)
	}

	// Resume: search by text ("n"), then pick by TMDB ID ("i").
	res2, err := plexify.Review(ctx, saved, planPath, f, plexify.WithReviewIO(strings.NewReader("n\nCrash 1996\ni\n1\n"), &out))
	if err != nil || res2.Quit || res2.Reviewed != 1 {
		t.Fatalf("review2: res=%+v err=%v", res2, err)
	}
	if saved.Items[3].Status != "approved" || saved.Items[3].Chosen.ID != 1 {
		t.Errorf("resumed item: %+v", saved.Items[3])
	}

	// WithReviewAll walks auto items too; Enter keeps proposed.
	saved.Items[0].Status = "auto"
	res3, err := plexify.Review(ctx, saved, planPath, f, plexify.WithReviewAll(true), plexify.WithReviewIO(strings.NewReader("\n"), &out))
	if err != nil || res3.Total != 1 {
		t.Fatalf("review3: res=%+v err=%v", res3, err)
	}

	// Nothing to review.
	res4, err := plexify.Review(ctx, saved, planPath, f, plexify.WithReviewIO(strings.NewReader(""), &out))
	if err != nil || res4.Total != 0 {
		t.Fatalf("review4: res=%+v err=%v", res4, err)
	}

	// Validation & edge cases: nil plan, nil searcher, invalid inputs, EOF.
	if _, err := plexify.Review(ctx, nil, planPath, f); err == nil {
		t.Error("expected error for nil plan")
	}
	if _, err := plexify.Review(ctx, saved, planPath, nil); err == nil {
		t.Error("expected error for nil searcher")
	}
	edgePlan := &plexify.Plan{
		Root: "/x",
		Items: []*plexify.Item{
			{ID: 1, Src: "a.avi", GuessTitle: "A", GuessYear: 2000, RuntimeMin: 95, Status: "review", Candidates: []tmdb.Candidate{{ID: 1, Title: "A", Year: 2000, Runtime: 95}}},
		},
	}
	// Empty Enter (no suggestion), invalid choice "99", "n" empty, "i" non-numeric, "i" not-found, then EOF.
	_, err = plexify.Review(ctx, edgePlan, planPath, f, plexify.WithReviewIO(strings.NewReader("\n99\nn\n\ni\nabc\ni\n999\n"), &out))
	if err != nil {
		t.Fatalf("edge review: %v", err)
	}

	// Context cancellation (Ctrl-C) while blocked on stdin quits and saves.
	pr, pw := io.Pipe()
	defer func() { _ = pw.Close(); _ = pr.Close() }()
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	cRes, err := plexify.Review(cancelCtx, edgePlan, planPath, f, plexify.WithReviewIO(pr, &out))
	if err != nil || !cRes.Quit {
		t.Fatalf("canceled review: res=%+v err=%v", cRes, err)
	}
}

func TestEdgeCasesShowApplyUndoPlanIO(t *testing.T) {
	var out bytes.Buffer
	if _, err := plexify.Show(nil, "", &out); err == nil {
		t.Error("expected error for nil plan in Show")
	}
	pShow := &plexify.Plan{Items: []*plexify.Item{{Src: "a.avi", Status: "unmatched", GuessTitle: "A"}}}
	if _, err := plexify.Show(pShow, "auto", &out); err != nil {
		t.Fatalf("Show filtered: %v", err)
	}

	if _, err := plexify.LoadPlan(filepath.Join(t.TempDir(), "missing.json")); err == nil {
		t.Error("expected error for missing plan")
	}
	badJSON := filepath.Join(t.TempDir(), "bad.json")
	_ = os.WriteFile(badJSON, []byte("{"), 0o644)
	if _, err := plexify.LoadPlan(badJSON); err == nil {
		t.Error("expected error for bad plan JSON")
	}
	if err := plexify.SavePlan(pShow, filepath.Join(t.TempDir(), "no-such-dir", "plan.json")); err == nil {
		t.Error("expected error saving to missing directory")
	}

	if _, err := plexify.Apply(nil); err == nil {
		t.Error("expected error for nil plan in Apply")
	}

	// WithOnlyApproved skips auto items; missing source fails; leftover file leaves dir.
	root := t.TempDir()
	writeFile(t, root, "dir/keep.txt", "extra")
	writeFile(t, root, "dir/movie.avi", "vid")
	pApp := &plexify.Plan{
		Root: root,
		Items: []*plexify.Item{
			{ID: 1, Src: "auto.avi", Status: "auto", Chosen: &tmdb.Candidate{ID: 1}, Dest: "A (2000)/A (2000).avi"},
			{ID: 2, Src: "missing.avi", Status: "approved", Chosen: &tmdb.Candidate{ID: 2}, Dest: "M (2000)/M (2000).avi"},
			{ID: 3, Src: "dir/movie.avi", Status: "approved", Chosen: &tmdb.Candidate{ID: 3}, Dest: "D (2000)/D (2000).avi"},
		},
	}
	res, err := plexify.Apply(pApp, plexify.WithUpdate(true), plexify.WithYes(true), plexify.WithOnlyApproved(true), plexify.WithManifest(filepath.Join(t.TempDir(), "m.jsonl")), plexify.WithApplyIO(nil, &out))
	if err != nil {
		t.Fatal(err)
	}
	if res.Skipped != 1 || res.Failed != 1 || res.Done != 1 || res.Leftover != 1 {
		t.Errorf("unexpected Apply result: %+v", res)
	}

	// Undo error cases.
	if _, err := plexify.Undo(""); err == nil {
		t.Error("expected error for empty manifest")
	}
	if _, err := plexify.Undo(filepath.Join(t.TempDir(), "missing.jsonl")); err == nil {
		t.Error("expected error for missing manifest")
	}
	badManifest := filepath.Join(t.TempDir(), "bad.jsonl")
	_ = os.WriteFile(badManifest, []byte("not-json\n"), 0o644)
	if _, err := plexify.Undo(badManifest); err == nil {
		t.Error("expected error for bad manifest line")
	}

	// Undo skips missing dst and occupied src.
	writeFile(t, root, "occupied.avi", "orig")
	writeFile(t, root, "moved.avi", "moved")
	mPath := filepath.Join(t.TempDir(), "u.jsonl")
	_ = os.WriteFile(mPath, []byte(`{"root":"`+root+`","src":"`+filepath.Join(root, "gone.avi")+`","dst":"`+filepath.Join(root, "nope.avi")+`"}`+"\n"+
		`{"root":"`+root+`","src":"`+filepath.Join(root, "occupied.avi")+`","dst":"`+filepath.Join(root, "moved.avi")+`"}`+"\n"), 0o644)
	uRes, err := plexify.Undo(mPath, plexify.WithUndoUpdate(true), plexify.WithUndoOut(&out))
	if err != nil || uRes.Skipped != 2 {
		t.Errorf("expected 2 skipped in Undo, got %+v err=%v", uRes, err)
	}
}

func TestMergePlan(t *testing.T) {
	prev := &plexify.Plan{
		Root: "/media/Movies",
		Items: []*plexify.Item{
			{ID: 1, Src: "a.avi", Status: "approved", Dest: "A (2000)/A (2000).avi"},
			{ID: 2, Src: "b.avi", Status: ""},
		},
	}
	curr := &plexify.Plan{
		Root: "/media/Movies",
		Items: []*plexify.Item{
			{ID: 1, Src: "a.avi", Companions: []plexify.Companion{{Src: "a.srt", Suffix: ".srt"}}},
			{ID: 2, Src: "b.avi"},
		},
	}
	if err := plexify.MergePlan(prev, curr); err != nil {
		t.Fatal(err)
	}
	if curr.Items[0].Status != "approved" || len(curr.Items[0].Companions) != 1 {
		t.Errorf("expected a.avi preserved with updated companions: %+v", curr.Items[0])
	}
	if curr.Items[1].Status != "" {
		t.Errorf("expected b.avi to remain unmatched/empty status: %+v", curr.Items[1])
	}

	if err := plexify.MergePlan(&plexify.Plan{Root: "/other"}, curr); err == nil {
		t.Error("expected error when roots differ")
	}
}
