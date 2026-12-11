package names

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/dowhaus/sets"
)

var (
	reTMDBTag     = regexp.MustCompile(`(?i)\{tmdb-(\d+)\}`)
	reParenYear   = regexp.MustCompile(`\(((?:19\d\d|20[0-2]\d))\)`)
	reTrailYear   = regexp.MustCompile(`\s((?:19\d\d|20[0-2]\d))$`)
	reGenericEp   = regexp.MustCompile(`(?i)^episode\s*\d+$`)
	reTVJunk      = regexp.MustCompile(`(?i)\b(dvdrip|dvdscr|brrip|bdrip|bluray|blu-ray|webrip|web-dl|hdtv|pdtv|dsr|xvid|divx|x264|x265|h264|h265|hevc|ac3|dts|aac|720p|1080p|480p|2160p|widescreen|fullscreen|proper|repack)\b`)
	reSxE         = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])s(\d{1,2})[ ._-]?e(\d{1,3})(?:-?e(\d{1,3})|-(\d{1,3}))?(?:[^0-9]|$)`)
	reNxM         = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(\d{1,2})x(\d{1,3})(?:-(\d{1,3}))?(?:[^0-9]|$)`)
	reEpWord      = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(?:episode|ep|e)[ ._-]*(\d{1,3})(?:[^0-9]|$)`)
	reLead3       = regexp.MustCompile(`^(\d)(\d\d)(?:\s*[-.)]\s*|\s+|$)`)
	reLead        = regexp.MustCompile(`^(\d{1,3})(?:\s*[-.)]\s*|\s+|$)`)
	reSeasonDir   = regexp.MustCompile(`(?i)(?:^|[\s._\-\[(])(?:season|series|saison|staffel|temporada|s)[\s._-]*0*(\d{1,2})(?:$|[\s._\-)\]])`)
	reSpecialsDir = regexp.MustCompile(`(?i)^(?:specials?|season[\s._-]*0+)$`)
	reSEInput     = regexp.MustCompile(`(?i)^\s*(?:s?(\d{1,2})\s*[xe]\s*)?(\d{1,3})\s*$`)
)

var stopWords = sets.Of("the", "a", "an", "and", "of", "to", "in")

// EpGuess holds the season, episode range, and title parsed from a TV filename.
type EpGuess struct {
	Season    int
	HasSeason bool
	Ep        int
	EpEnd     int
	Title     string
}

func atoi(s string) int {
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0
	}
	return n
}

func looseTitle(s string) string {
	s = strings.ReplaceAll(s, "_", " ")
	if !strings.Contains(s, " ") {
		s = strings.ReplaceAll(s, ".", " ")
	}
	return strings.Trim(strings.Join(strings.Fields(s), " "), " -.")
}

func fixArticle(s string) string {
	if m := reArticle.FindStringSubmatch(s); m != nil {
		return m[2] + " " + m[1]
	}
	return s
}

// ParseShowFolder extracts a show title, release year, and {tmdb-ID} tag from a folder name.
func ParseShowFolder(name string) (title string, year, tmdbID int) {
	if m := reTMDBTag.FindStringSubmatch(name); m != nil {
		tmdbID = atoi(m[1])
	}
	if m := reParenYear.FindStringSubmatch(name); m != nil {
		year = atoi(m[1])
	}
	s := reBracket.ReplaceAllString(name, " ")
	s = reParen.ReplaceAllString(s, " ")
	s = looseTitle(s)
	if year == 0 {
		if m := reTrailYear.FindStringSubmatchIndex(s); m != nil {
			year = atoi(s[m[2]:m[3]])
			s = strings.TrimSpace(s[:m[0]])
		}
	}
	return fixArticle(s), year, tmdbID
}

// SeasonOfDir parses "Season 3", "S03", or "Specials" folder names.
func SeasonOfDir(name string) (int, bool) {
	if reSpecialsDir.MatchString(name) {
		return 0, true
	}
	if m := reSeasonDir.FindStringSubmatch(name); m != nil {
		return atoi(m[1]), true
	}
	return 0, false
}

func cleanEpTitle(s string) string {
	s = strings.ReplaceAll(s, "_", " ")
	s = strings.TrimLeft(s, " ._-")
	if !strings.Contains(s, " ") {
		s = strings.ReplaceAll(s, ".", " ")
	}
	if loc := reTVJunk.FindStringIndex(s); loc != nil {
		s = s[:loc[0]]
	}
	s = reBracket.ReplaceAllString(s, " ")
	s = strings.Join(strings.Fields(s), " ")
	return strings.Trim(s, " -._")
}

// ParseEpisode extracts season, episode number(s), and episode title from a filename stem.
func ParseEpisode(stem string, folderSeason int, hasFolder bool) EpGuess {
	s := strings.ReplaceAll(stem, "_", " ")

	if m := reSxE.FindStringSubmatchIndex(s); m != nil {
		g := EpGuess{HasSeason: true, Season: atoi(s[m[2]:m[3]]), Ep: atoi(s[m[4]:m[5]])}
		end := m[5]
		for _, gi := range []int{3, 4} {
			if m[2*gi] >= 0 {
				if e := atoi(s[m[2*gi]:m[2*gi+1]]); e > g.Ep {
					g.EpEnd = e
				}
				end = max(end, m[2*gi+1])
			}
		}
		g.Title = cleanEpTitle(s[end:])
		return g
	}
	if m := reNxM.FindStringSubmatchIndex(s); m != nil {
		g := EpGuess{HasSeason: true, Season: atoi(s[m[2]:m[3]]), Ep: atoi(s[m[4]:m[5]])}
		end := m[5]
		if m[6] >= 0 {
			if e := atoi(s[m[6]:m[7]]); e > g.Ep {
				g.EpEnd = e
			}
			end = m[7]
		}
		g.Title = cleanEpTitle(s[end:])
		return g
	}
	if m := reEpWord.FindStringSubmatchIndex(s); m != nil {
		return EpGuess{Ep: atoi(s[m[2]:m[3]]), Title: cleanEpTitle(s[m[3]:])}
	}
	if m := reLead3.FindStringSubmatchIndex(s); m != nil && hasFolder && atoi(s[m[2]:m[3]]) == folderSeason {
		return EpGuess{HasSeason: true, Season: folderSeason, Ep: atoi(s[m[4]:m[5]]), Title: cleanEpTitle(s[m[1]:])}
	}
	if m := reLead.FindStringSubmatchIndex(s); m != nil {
		return EpGuess{Ep: atoi(s[m[2]:m[3]]), Title: cleanEpTitle(s[m[1]:])}
	}
	return EpGuess{Title: cleanEpTitle(s)}
}

func wordSet(s string) sets.Set[string] {
	out := sets.New[string]()
	for _, w := range strings.FieldsFunc(strings.ToLower(strings.ReplaceAll(s, "&", " and ")), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		if !stopWords.Contains(w) {
			out.Add(w)
		}
	}
	return out
}

// Similar reports whether two episode titles likely refer to the same episode.
func Similar(a, b string) bool {
	na, nb := Norm(a), Norm(b)
	if na == "" || nb == "" {
		return false
	}
	if na == nb {
		return true
	}
	short, long := na, nb
	if len(short) > len(long) {
		short, long = long, short
	}
	if len(short) >= 4 && strings.Contains(long, short) {
		return true
	}
	wa, wb := wordSet(a), wordSet(b)
	inter := wa.Intersection(wb).Len()
	union := wa.Union(wb).Len()
	return union > 0 && float64(inter)/float64(union) >= 0.6
}

// GenericEpisodeName reports whether s is empty or a placeholder like "Episode 3".
func GenericEpisodeName(s string) bool {
	return s == "" || reGenericEp.MatchString(strings.TrimSpace(s))
}

// Truncate trims s to at most maxBytes on a valid UTF-8 rune boundary.
func Truncate(s string, maxBytes int) string {
	for len(s) > maxBytes {
		_, size := utf8.DecodeLastRuneInString(s)
		s = s[:len(s)-size]
	}
	return strings.TrimRight(s, ". ")
}

// TVDestPath returns the relative Plex TV destination path:
// <parent>/<Show (Year) {tmdb-ID}>/Season NN/<Show (Year)> - sNNeMM - <Title>.ext.
func TVDestPath(parent, showName string, year, tmdbID, season, ep, epEnd int, epTitle, ext string, withID bool) string {
	base := Sanitize(showName)
	if year > 0 {
		base += fmt.Sprintf(" (%d)", year)
	}
	dir := base
	if withID && tmdbID > 0 {
		dir += fmt.Sprintf(" {tmdb-%d}", tmdbID)
	}
	file := fmt.Sprintf("%s - s%02de%02d", base, season, ep)
	if epEnd > ep {
		file += fmt.Sprintf("-e%02d", epEnd)
	} else if t := Truncate(Sanitize(epTitle), 120); t != "" {
		file += " - " + t
	}
	return filepath.Join(parent, dir, fmt.Sprintf("Season %02d", season), file+ext)
}

// ParseSE parses "3x16", "s3e16", or a bare episode number using defSeason.
func ParseSE(in string, defSeason int, hasDef bool) (season, ep int, ok bool) {
	m := reSEInput.FindStringSubmatch(in)
	if m == nil {
		return 0, 0, false
	}
	ep = atoi(m[2])
	switch {
	case m[1] != "":
		return atoi(m[1]), ep, true
	case hasDef:
		return defSeason, ep, true
	default:
		return 0, 0, false
	}
}
