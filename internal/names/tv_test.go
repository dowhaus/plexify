package names_test

import (
	"path/filepath"
	"testing"

	"github.com/dowhaus/plexify/internal/names"
)

func TestParseShowFolder(t *testing.T) {
	cases := []struct {
		in     string
		name   string
		year   int
		tmdbID int
	}{
		{"30 Rock", "30 Rock", 0, 0},
		{"30 Rock (2006) {tmdb-4608}", "30 Rock", 2006, 4608},
		{"Battlestar.Galactica.2003", "Battlestar Galactica", 2003, 0},
		{"Wire, The", "The Wire", 0, 0},
	}
	for _, c := range cases {
		n, y, id := names.ParseShowFolder(c.in)
		if n != c.name || y != c.year || id != c.tmdbID {
			t.Errorf("ParseShowFolder(%q) = (%q, %d, %d), want (%q, %d, %d)", c.in, n, y, id, c.name, c.year, c.tmdbID)
		}
	}
}

func TestSeasonOfDirAndParseEpisode(t *testing.T) {
	if s, ok := names.SeasonOfDir("Season 03"); !ok || s != 3 {
		t.Errorf("SeasonOfDir(Season 03) = %d, %v", s, ok)
	}
	if s, ok := names.SeasonOfDir("Specials"); !ok || s != 0 {
		t.Errorf("SeasonOfDir(Specials) = %d, %v", s, ok)
	}
	if _, ok := names.SeasonOfDir("Extras"); ok {
		t.Error("expected false for Extras")
	}

	g := names.ParseEpisode("30.Rock.S03E14.The.Funcooker.720p.HDTV", 0, false)
	if !g.HasSeason || g.Season != 3 || g.Ep != 14 || g.Title != "The Funcooker" {
		t.Errorf("S03E14 parse = %+v", g)
	}
	g = names.ParseEpisode("show.s01e01-e02", 0, false)
	if g.Ep != 1 || g.EpEnd != 2 {
		t.Errorf("multi-ep parse = %+v", g)
	}
	g = names.ParseEpisode("3x14 - The Funcooker", 0, false)
	if !g.HasSeason || g.Season != 3 || g.Ep != 14 {
		t.Errorf("3x14 parse = %+v", g)
	}
	g = names.ParseEpisode("314 - The Funcooker", 3, true)
	if !g.HasSeason || g.Season != 3 || g.Ep != 14 {
		t.Errorf("314 parse = %+v", g)
	}
	g = names.ParseEpisode("14 - The Funcooker", 3, true)
	if g.HasSeason || g.Ep != 14 || g.Title != "The Funcooker" {
		t.Errorf("14 parse = %+v", g)
	}
}

func TestSimilarTVDestAndParseSE(t *testing.T) {
	if !names.Similar("Pilot (1)", "Pilot") {
		t.Error("expected Pilot (1) ~ Pilot")
	}
	if names.Similar("Totally Different", "Another Episode") {
		t.Error("expected false for unrelated titles")
	}
	if !names.GenericEpisodeName("Episode 4") || names.GenericEpisodeName("The Funcooker") {
		t.Error("unexpected GenericEpisodeName result")
	}

	got := names.TVDestPath("Current", "30 Rock", 2006, 4608, 3, 14, 0, "The Funcooker", ".avi", true)
	want := filepath.Join("Current", "30 Rock (2006) {tmdb-4608}", "Season 03", "30 Rock (2006) - s03e14 - The Funcooker.avi")
	if got != want {
		t.Errorf("TVDestPath = %q, want %q", got, want)
	}

	s, e, ok := names.ParseSE("3x16", 1, true)
	if !ok || s != 3 || e != 16 {
		t.Errorf("ParseSE(3x16) = %d,%d,%v", s, e, ok)
	}
	s, e, ok = names.ParseSE("16", 3, true)
	if !ok || s != 3 || e != 16 {
		t.Errorf("ParseSE(16) = %d,%d,%v", s, e, ok)
	}
	if _, _, ok := names.ParseSE("bad", 3, true); ok {
		t.Error("expected false for bad SE input")
	}
}
