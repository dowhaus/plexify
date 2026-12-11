// Package names parses movie titles, years, and multi-disc parts from
// legacy filenames and formats Plex-compliant folder and file names.
package names

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/dowhaus/sets"
)

var (
	reBracket = regexp.MustCompile(`\[[^\]]*\]|\{[^}]*\}`)
	reParen   = regexp.MustCompile(`\([^)]*\)`)
	// Match 1900-2029 so futuristic titles like "Blade Runner 2049" are not treated as years.
	reYear      = regexp.MustCompile(`(?:^|[\s._\-(\[])((?:19\d\d|20[0-2]\d))(?:$|[\s._\-)\]])`)
	reDiscPart  = regexp.MustCompile(`(?i)[\s._-]*\b(?:cd|disc|disk)[\s._-]?(\d)$`)
	reDashPart  = regexp.MustCompile(`(?i)\s+-\s*(?:part|pt)[\s._]?(\d)$`)
	reNumPrefix = regexp.MustCompile(`^\d{1,2}\s*-\s+`)
	reNumLoose  = regexp.MustCompile(`^\d{1,2}\s*[-._)]\s*`)
	reJunk      = regexp.MustCompile(`(?i)\b(dvdrip|dvdscr|brrip|bdrip|bluray|blu-ray|webrip|hdtv|xvid|divx|x264|h264|hevc|ac3|dts|720p|1080p|480p|2160p|widescreen|fullscreen)\b`)
	reCamel     = regexp.MustCompile(`([a-z])([A-Z])`)
	reArticle   = regexp.MustCompile(`^(.+),\s*(The|A|An)$`)
	reCompliant = regexp.MustCompile(`^.+ \(\d{4}\)( \{(?:tmdb|imdb)-[^}]+\})?$`)
)

var genericStems = sets.Of(
	"", "movie", "film", "video", "video ts",
	"vts", "main", "dvd", "disc", "cd1", "cd2",
)

var fsReplacer = strings.NewReplacer(
	":", " -", "/", "-", "\\", "-", "*", "", "?", "", "\"", "'",
	"<", "", ">", "", "|", "-",
)

// Guess holds the title, release year, and multi-part index parsed from a filename.
type Guess struct {
	Title string
	Year  int
	Part  int
}

// GuessFrom extracts a title, year, and part number from stem (filename without
// extension) and its parent folder name. When boxed is true, loose numeric
// prefixes like "1 - " or "01." are stripped.
func GuessFrom(stem, folder string, boxed bool) Guess {
	var g Guess
	// Underscores are word characters in regexes and would otherwise hide "_cd1".
	s := strings.ReplaceAll(stem, "_", " ")

	if m := reDashPart.FindStringSubmatchIndex(s); m != nil {
		if n, err := strconv.Atoi(s[m[2]:m[3]]); err == nil {
			g.Part = n
		}
		s = s[:m[0]]
	} else if m := reDiscPart.FindStringSubmatchIndex(s); m != nil {
		if n, err := strconv.Atoi(s[m[2]:m[3]]); err == nil {
			g.Part = n
		}
		s = s[:m[0]]
	}

	if boxed {
		s = reNumLoose.ReplaceAllString(s, "")
	} else {
		s = reNumPrefix.ReplaceAllString(s, "")
	}

	g.Year, s = cutYear(s)
	g.Title = cleanTitle(s)

	if genericStems.Contains(strings.ToLower(g.Title)) && folder != "" {
		fy, ft := cutYear(folder)
		g.Title = cleanTitle(ft)
		if g.Year == 0 {
			g.Year = fy
		}
	} else if g.Year == 0 && folder != "" {
		g.Year, _ = cutYear(folder)
	}
	return g
}

func cutYear(s string) (int, string) {
	all := reYear.FindAllStringSubmatchIndex(s, -1)
	for _, idx := range slices.Backward(all) {
		start, end := idx[2], idx[3]
		if start == 0 {
			continue
		}
		y, err := strconv.Atoi(s[start:end])
		if err != nil {
			continue
		}
		return y, strings.TrimRight(s[:start], " ._-([")
	}
	return 0, s
}

func cleanTitle(s string) string {
	s = reBracket.ReplaceAllString(s, " ")
	s = reParen.ReplaceAllString(s, " ")
	s = strings.ReplaceAll(s, "_", " ")
	if !strings.Contains(s, " ") {
		s = strings.ReplaceAll(s, ".", " ")
		s = reCamel.ReplaceAllString(s, "$1 $2")
	}
	s = reJunk.ReplaceAllString(s, " ")
	s = strings.Join(strings.Fields(s), " ")
	s = strings.Trim(s, " -.")
	if m := reArticle.FindStringSubmatch(s); m != nil {
		s = m[2] + " " + m[1]
	}
	return s
}

// Norm normalizes a title for comparison by lowercasing, expanding "&" to "and",
// stripping non-alphanumeric characters, and removing a leading "the".
func Norm(s string) string {
	s = strings.ToLower(strings.ReplaceAll(s, "&", "and"))
	var b strings.Builder
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return strings.TrimPrefix(b.String(), "the")
}

// Sanitize replaces filesystem-unsafe characters and collapses whitespace.
func Sanitize(s string) string {
	s = fsReplacer.Replace(s)
	s = strings.Join(strings.Fields(s), " ")
	return strings.TrimRight(s, ". ")
}

// BaseName formats the Plex-style "Title (Year) {tmdb-ID}" base name.
func BaseName(title string, year, tmdbID int, withID bool) string {
	n := Sanitize(title)
	if year > 0 {
		n += fmt.Sprintf(" (%d)", year)
	}
	if withID && tmdbID > 0 {
		n += fmt.Sprintf(" {tmdb-%d}", tmdbID)
	}
	return n
}

// DestPath returns the relative Plex destination path (folder/file) for a movie.
func DestPath(title string, year, tmdbID, part int, ext string, withID bool) string {
	base := BaseName(title, year, tmdbID, withID)
	file := base
	if part > 0 {
		file += fmt.Sprintf(" - part%d", part)
	}
	return filepath.Join(base, file+ext)
}

// IsCompliantDir reports whether name already matches Plex's "Title (Year)" convention.
func IsCompliantDir(name string) bool {
	return reCompliant.MatchString(name)
}
