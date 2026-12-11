package plextv

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/dowhaus/plexify/internal/names"
	"github.com/dowhaus/plexify/internal/tmdb"
)

// ReviewOption configures interactive TV plan review.
type ReviewOption func(*reviewConfig)

type reviewConfig struct {
	all bool
	in  io.Reader
	out io.Writer
}

// WithReviewAll includes confident "auto" shows in the review pass.
func WithReviewAll(all bool) ReviewOption {
	return func(c *reviewConfig) {
		c.all = all
	}
}

// WithReviewIO overrides the input and output streams used during review.
func WithReviewIO(in io.Reader, out io.Writer) ReviewOption {
	return func(c *reviewConfig) {
		if in != nil {
			c.in = in
		}
		if out != nil {
			c.out = out
		}
	}
}

// ReviewResult summarizes an interactive TV Review session.
type ReviewResult struct {
	ShowsReviewed    int
	EpisodesReviewed int
	Quit             bool
}

type readLineResult struct {
	line string
	err  error
}

func askLine(ctx context.Context, r *bufio.Reader, out io.Writer, prompt string) (string, bool) {
	if ctx.Err() != nil {
		return "", false
	}
	_, _ = fmt.Fprint(out, prompt)
	ch := make(chan readLineResult, 1)
	go func() {
		line, err := r.ReadString('\n')
		ch <- readLineResult{line: line, err: err}
	}()
	select {
	case <-ctx.Done():
		_, _ = fmt.Fprintln(out)
		return "", false
	case res := <-ch:
		if res.err != nil && res.line == "" {
			return "", false
		}
		return strings.TrimSpace(res.line), true
	}
}

func countsSummary(items []*Item) string {
	c := map[string]int{}
	for _, it := range items {
		c[it.Status]++
	}
	ok := c["auto"] + c["approved"] + c["done"]
	return fmt.Sprintf("%d ok, %d to review, %d unmatched", ok, c["review"], c["unmatched"])
}

// Review walks through uncertain shows and episodes in p, saving progress to planPath
// after every answer so the session can be quit and resumed.
func Review(ctx context.Context, p *Plan, planPath string, r *Resolver, opts ...ReviewOption) (ReviewResult, error) {
	if p == nil {
		return ReviewResult{}, errors.New("plextv: plan is nil")
	}
	if r == nil {
		return ReviewResult{}, errors.New("plextv: resolver is required")
	}
	cfg := reviewConfig{in: os.Stdin, out: os.Stdout}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	reader := bufio.NewReader(cfg.in)
	var res ReviewResult

	var shows []*Show
	for _, sh := range p.Shows {
		switch sh.Status {
		case "auto":
			if cfg.all {
				shows = append(shows, sh)
			}
		case "approved", "skip":
		default:
			shows = append(shows, sh)
		}
	}
	if len(shows) > 0 {
		_, _ = fmt.Fprintf(cfg.out, "%d shows to look at. Progress is saved after every answer, so you can quit and resume.\n", len(shows))
	}
	for n, sh := range shows {
		quit, err := reviewShow(ctx, sh, n+1, len(shows), r, reader, cfg.out)
		if err != nil {
			return res, err
		}
		MarkDuplicates(p)
		if err := SavePlan(p, planPath); err != nil {
			return res, err
		}
		if quit {
			res.Quit = true
			_, _ = fmt.Fprintln(cfg.out, "saved, quitting")
			return res, nil
		}
		res.ShowsReviewed++
	}

	type pair struct {
		sh *Show
		it *Item
	}
	var todo []pair
	for _, sh := range p.Shows {
		if sh.Status != "auto" && sh.Status != "approved" {
			continue
		}
		for _, it := range sh.Items {
			if it.Status == "review" || it.Status == "unmatched" {
				todo = append(todo, pair{sh, it})
			}
		}
	}
	if len(todo) == 0 {
		_, _ = fmt.Fprintln(cfg.out, "\nnothing left to review")
		return res, nil
	}
	_, _ = fmt.Fprintf(cfg.out, "\n%d episodes to look at.\n", len(todo))
	for n, t := range todo {
		quit, err := reviewItem(ctx, t.sh, t.it, n+1, len(todo), r, reader, cfg.out)
		if err != nil {
			return res, err
		}
		if other := collides(p, t.it); other != nil && t.it.Status == "approved" {
			_, _ = fmt.Fprintf(cfg.out, "  warning: %s is already going to the same place; apply will skip one of them.\n  Review %s again (or skip it) before applying.\n", other.Src, t.it.Src)
		}
		if err := SavePlan(p, planPath); err != nil {
			return res, err
		}
		if quit {
			res.Quit = true
			_, _ = fmt.Fprintln(cfg.out, "saved, quitting")
			return res, nil
		}
		res.EpisodesReviewed++
	}
	_, _ = fmt.Fprintln(cfg.out, "\nreview finished")
	return res, nil
}

func candLine(i int, c tmdb.ShowCand, suggested bool) string {
	s := fmt.Sprintf("  %d) %s (%d)  tmdb-%d", i, c.Name, c.Year, c.ID)
	if c.Fit != "" {
		s += "  [" + c.Fit + "]"
	}
	if suggested {
		s += "   <- suggested"
	}
	return s
}

func reviewShow(ctx context.Context, sh *Show, n, total int, r *Resolver, reader *bufio.Reader, out io.Writer) (bool, error) {
	for {
		_, _ = fmt.Fprintf(out, "\n[%d/%d] show folder: %s  (%d files)\n", n, total, sh.rel(), len(sh.Items))
		_, _ = fmt.Fprintf(out, "  guessed: %q", sh.GuessName)
		if sh.GuessYear > 0 {
			_, _ = fmt.Fprintf(out, " (%d)", sh.GuessYear)
		}
		_, _ = fmt.Fprintln(out)
		if len(sh.Items) > 0 {
			_, _ = fmt.Fprintf(out, "  e.g. %s\n", sh.Items[0].Src)
		}
		if sh.Note != "" {
			_, _ = fmt.Fprintf(out, "  note: %s\n", sh.Note)
		}
		if sh.Status == "auto" && sh.Chosen != nil {
			_, _ = fmt.Fprintf(out, "  proposed: %s (%d) tmdb-%d, %s\n", sh.Chosen.Name, sh.Chosen.Year, sh.Chosen.ID, countsSummary(sh.Items))
		}
		for i, c := range sh.Candidates {
			_, _ = fmt.Fprintln(out, candLine(i+1, c, sh.Suggested == i+1 && sh.Status != "auto"))
		}
		if len(sh.Candidates) == 0 {
			_, _ = fmt.Fprintln(out, "  (no candidates)")
		}

		prompt := "  number=pick  s=skip show  n=new search  i=tmdb id  q=quit"
		switch {
		case sh.Status == "auto":
			prompt = "  Enter=keep proposed" + prompt[1:]
		case sh.Suggested > 0:
			prompt = "  Enter=take suggested" + prompt[1:]
		}
		ans, ok := askLine(ctx, reader, out, prompt+"\n> ")
		if !ok {
			return true, nil
		}
		pick := func(c tmdb.ShowCand) bool {
			if err := r.chooseShow(ctx, sh, c, "approved"); err != nil {
				_, _ = fmt.Fprintln(out, "  couldn't load that show's episodes:", err)
				return false
			}
			_, _ = fmt.Fprintf(out, "  -> %s (%d): %s\n", c.Name, c.Year, countsSummary(sh.Items))
			return true
		}
		switch ans {
		case "q":
			return true, nil
		case "s":
			sh.Status = "skip"
			return false, nil
		case "":
			if sh.Status == "auto" {
				return false, nil
			}
			if sh.Suggested > 0 {
				if pick(sh.Candidates[sh.Suggested-1]) {
					return false, nil
				}
				continue
			}
			_, _ = fmt.Fprintln(out, "  nothing to accept; pick a number, search, or skip")
		case "n":
			q, ok := askLine(ctx, reader, out, "  search for (e.g. Battlestar Galactica 2003): ")
			if !ok {
				return true, nil
			}
			if q == "" {
				continue
			}
			name, year, _ := names.ParseShowFolder(q)
			if name == "" {
				name = q
			}
			res, err := r.tv.SearchShow(ctx, name, year)
			if err != nil {
				_, _ = fmt.Fprintln(out, "  search failed:", err)
				continue
			}
			if len(res) > 8 {
				res = res[:8]
			}
			sh.Candidates, sh.Suggested = res, 0
			if sh.Status == "auto" {
				sh.Status = "review"
			}
		case "i":
			v, ok := askLine(ctx, reader, out, "  tmdb tv id: ")
			if !ok {
				return true, nil
			}
			id, convErr := strconv.Atoi(v)
			if convErr != nil {
				continue
			}
			c, err := r.tv.ShowByID(ctx, id)
			if err != nil {
				_, _ = fmt.Fprintln(out, "  lookup failed:", err)
				continue
			}
			if pick(c) {
				return false, nil
			}
		default:
			i, convErr := strconv.Atoi(ans)
			if convErr != nil || i < 1 || i > len(sh.Candidates) {
				_, _ = fmt.Fprintln(out, "  not a valid choice")
				continue
			}
			if pick(sh.Candidates[i-1]) {
				return false, nil
			}
		}
	}
}

func reviewItem(ctx context.Context, sh *Show, it *Item, n, total int, r *Resolver, reader *bufio.Reader, out io.Writer) (bool, error) {
	seasons, err := r.tv.Seasons(ctx, sh.Chosen.ID)
	if err != nil {
		return false, err
	}
	for {
		_, _ = fmt.Fprintf(out, "\n[%d/%d] %s\n", n, total, it.Src)
		says := "(no episode number found)"
		if it.GuessEp > 0 {
			says = fmt.Sprintf("episode %d", it.GuessEp)
			if it.HasSeason {
				says = fmt.Sprintf("S%02dE%02d", it.GuessSeason, it.GuessEp)
			}
		}
		if it.GuessTitle != "" {
			says += fmt.Sprintf(" %q", it.GuessTitle)
		}
		_, _ = fmt.Fprintf(out, "  show: %s (%d)   file says: %s\n", sh.Chosen.Name, sh.Chosen.Year, says)
		if it.Note != "" {
			_, _ = fmt.Fprintf(out, "  note: %s\n", it.Note)
		}
		for i, a := range it.Alts {
			mark := ""
			if it.Suggested == i+1 {
				mark = "   <- suggested"
			}
			_, _ = fmt.Fprintf(out, "  %d) s%02de%02d  %q%s\n", i+1, a.Season, a.Ep, a.Name, mark)
		}

		prompt := "  number=pick  e=enter season/episode  s=skip  q=quit"
		if it.Suggested > 0 {
			prompt = "  Enter=take suggested" + prompt[1:]
		}
		ans, ok := askLine(ctx, reader, out, prompt+"\n> ")
		if !ok {
			return true, nil
		}
		take := func(season, ep int) bool {
			e := findEp(seasons, season, ep)
			if e == nil {
				_, _ = fmt.Fprintf(out, "  TMDB has no S%02dE%02d for this show\n", season, ep)
				return false
			}
			r.setItem(sh, it, season, ep, 0, e.Name, "approved")
			return true
		}
		switch ans {
		case "q":
			return true, nil
		case "s":
			it.Status = "skip"
			return false, nil
		case "e":
			v, ok := askLine(ctx, reader, out, "  season and episode (3x16, or just 16 for the same season): ")
			if !ok {
				return true, nil
			}
			s, e, ok := names.ParseSE(v, it.GuessSeason, it.HasSeason)
			if !ok {
				_, _ = fmt.Fprintln(out, "  couldn't read that")
				continue
			}
			if take(s, e) {
				return false, nil
			}
		case "":
			if it.Suggested > 0 {
				a := it.Alts[it.Suggested-1]
				if take(a.Season, a.Ep) {
					return false, nil
				}
				continue
			}
			_, _ = fmt.Fprintln(out, "  nothing to accept; pick a number, enter an episode, or skip")
		default:
			i, convErr := strconv.Atoi(ans)
			if convErr != nil || i < 1 || i > len(it.Alts) {
				_, _ = fmt.Fprintln(out, "  not a valid choice")
				continue
			}
			if take(it.Alts[i-1].Season, it.Alts[i-1].Ep) {
				return false, nil
			}
		}
	}
}
