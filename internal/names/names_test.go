package names_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/dowhaus/plexify/internal/names"
)

func TestGuessFrom(t *testing.T) {
	cases := []struct {
		stem, folder string
		boxed        bool
		want         names.Guess
	}{
		{"crash", "Crash", false, names.Guess{Title: "Crash"}},
		{"crash_1996", "Crash - 1996", false, names.Guess{Title: "Crash", Year: 1996}},
		{"1 - Raiders of the Lost Ark", "", true, names.Guess{Title: "Raiders of the Lost Ark"}},
		{"2 - Temple of Doom", "", true, names.Guess{Title: "Temple of Doom"}},
		{"1 - Unboxed", "", false, names.Guess{Title: "Unboxed"}},
		{"12 Angry Men", "12 Angry Men", false, names.Guess{Title: "12 Angry Men"}},
		{"2001 A Space Odyssey", "", false, names.Guess{Title: "2001 A Space Odyssey"}},
		{"Blade Runner 2049", "", false, names.Guess{Title: "Blade Runner 2049"}},
		{"The.Matrix.1999.DVDRip.XviD", "", false, names.Guess{Title: "The Matrix", Year: 1999}},
		{"Matrix, The (1999)", "", false, names.Guess{Title: "The Matrix", Year: 1999}},
		{"Raiders_of_the_Lost_Ark_cd1", "", false, names.Guess{Title: "Raiders of the Lost Ark", Part: 1}},
		{"Heat - part2", "", false, names.Guess{Title: "Heat", Part: 2}},
		{"Kill Bill Part 2", "", false, names.Guess{Title: "Kill Bill Part 2"}},
		{"TheShawshankRedemption", "", false, names.Guess{Title: "The Shawshank Redemption"}},
		{"movie", "Casablanca (1942)", false, names.Guess{Title: "Casablanca", Year: 1942}},
		{"1984", "", false, names.Guess{Title: "1984"}},
		{"film", "Some Film", false, names.Guess{Title: "Some Film"}},
	}
	for _, c := range cases {
		got := names.GuessFrom(c.stem, c.folder, c.boxed)
		if !strings.EqualFold(got.Title, c.want.Title) || got.Year != c.want.Year || got.Part != c.want.Part {
			t.Errorf("GuessFrom(%q,%q,%v) = %+v, want %+v", c.stem, c.folder, c.boxed, got, c.want)
		}
	}
}

func TestNormAndSanitize(t *testing.T) {
	if got := names.Norm("The Matrix & Reloaded!"); got != "matrixandreloaded" {
		t.Errorf("Norm = %q", got)
	}
	if got := names.Sanitize(`Mission: Impossible? <1> | "2" \ / * . `); got != "Mission - Impossible 1 - '2' - -" {
		t.Errorf("Sanitize = %q", got)
	}
}

func TestDestPathAndCompliance(t *testing.T) {
	got := names.DestPath("Indiana Jones and the Temple of Doom", 1984, 87, 0, ".avi", true)
	want := filepath.Join("Indiana Jones and the Temple of Doom (1984) {tmdb-87}", "Indiana Jones and the Temple of Doom (1984) {tmdb-87}.avi")
	if got != want {
		t.Errorf("got %q want %q", got, want)
	}

	got = names.DestPath("Mission: Impossible?", 1996, 5, 2, ".mkv", false)
	want = filepath.Join("Mission - Impossible (1996)", "Mission - Impossible (1996) - part2.mkv")
	if got != want {
		t.Errorf("got %q want %q", got, want)
	}

	if !names.IsCompliantDir("Crash (1996) {tmdb-1}") {
		t.Errorf("expected compliant dir")
	}
	if names.IsCompliantDir("Crash") {
		t.Errorf("expected non-compliant dir")
	}
}
