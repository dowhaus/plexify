package plexify

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strconv"
	"strings"

	"github.com/dowhaus/plexify/internal/names"
	"github.com/dowhaus/plexify/internal/tmdb"
)

// ReviewOption configures interactive plan review.
type ReviewOption func(*reviewConfig)

type reviewConfig struct {
	all bool
	in  io.Reader
	out io.Writer
}

// WithReviewAll includes confident "auto" matches in the interactive review pass.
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

// ReviewResult summarizes an interactive Review session.
type ReviewResult struct {
	Total    int
	Reviewed int
	Quit     bool
}

// Review walks through uncertain or unmatched items in p, saving progress to planPath
// after each decision so the session can be quit and resumed.
func Review(ctx context.Context, p *Plan, planPath string, s tmdb.Searcher, opts ...ReviewOption) (ReviewResult, error) {
	if p == nil {
		return ReviewResult{}, errors.New("plexify: plan is nil")
	}
	if s == nil {
		return ReviewResult{}, errors.New("plexify: tmdb searcher is required")
	}
	cfg := reviewConfig{in: os.Stdin, out: os.Stdout}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	var todo []*Item
	for _, it := range p.Items {
		switch it.Status {
		case "review", "unmatched":
			todo = append(todo, it)
		case "auto":
			if cfg.all {
				todo = append(todo, it)
			}
		}
	}
	if len(todo) == 0 {
		_, _ = fmt.Fprintln(cfg.out, "nothing to review")
		return ReviewResult{}, nil
	}

	_, _ = fmt.Fprintf(cfg.out, "%d items to look at. Progress is saved after every answer, so you can quit and resume.\n", len(todo))
	reader := bufio.NewReader(cfg.in)
	res := ReviewResult{Total: len(todo)}

	for n, it := range todo {
		quit, err := reviewOne(ctx, p, it, n+1, len(todo), s, reader, cfg.out)
		if err != nil {
			return res, err
		}
		if err := SavePlan(p, planPath); err != nil {
			return res, err
		}
		if quit {
			res.Quit = true
			_, _ = fmt.Fprintln(cfg.out, "saved, quitting")
			return res, nil
		}
		res.Reviewed++
		slog.Debug("saved review decision", "src", it.Src, "status", it.Status, "dest", it.Dest)
	}
	_, _ = fmt.Fprintln(cfg.out, "\nreview finished")
	return res, nil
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

func candLine(i int, c tmdb.Candidate) string {
	s := fmt.Sprintf("  %d) %s (%d)  tmdb-%d", i, c.Title, c.Year, c.ID)
	if c.Runtime > 0 {
		s += fmt.Sprintf("  %d min", c.Runtime)
	}
	return s
}

func showItem(out io.Writer, n, total int, it *Item) {
	_, _ = fmt.Fprintf(out, "\n[%d/%d] %s\n", n, total, it.Src)
	_, _ = fmt.Fprintf(out, "  guessed: %q", it.GuessTitle)
	if it.GuessYear > 0 {
		_, _ = fmt.Fprintf(out, " (%d)", it.GuessYear)
	}
	if it.RuntimeMin > 0 {
		_, _ = fmt.Fprintf(out, "  file runtime ~%d min", it.RuntimeMin)
	}
	_, _ = fmt.Fprintln(out)
	if it.Status == "auto" && it.Chosen != nil {
		_, _ = fmt.Fprintf(out, "  proposed: %s\n", it.Dest)
	}
	for i, c := range it.Candidates {
		mark := ""
		if it.Suggested == i+1 {
			mark = "   <- suggested"
		}
		_, _ = fmt.Fprintln(out, candLine(i+1, c)+mark)
	}
	if len(it.Candidates) == 0 {
		_, _ = fmt.Fprintln(out, "  (no candidates)")
	}
}

func reviewOne(ctx context.Context, p *Plan, it *Item, n, total int, s tmdb.Searcher, r *bufio.Reader, out io.Writer) (bool, error) {
	for {
		showItem(out, n, total, it)
		prompt := "  number=pick  s=skip  n=new search  i=tmdb id  q=quit"
		switch {
		case it.Status == "auto":
			prompt = "  Enter=keep proposed" + prompt[1:]
		case it.Suggested > 0:
			prompt = "  Enter=take suggested" + prompt[1:]
		}
		ans, ok := askLine(ctx, r, out, prompt+"\n> ")
		if !ok {
			return true, nil
		}
		switch ans {
		case "q":
			return true, nil
		case "s":
			it.Status = "skip"
			return false, nil
		case "":
			if it.Status == "auto" {
				return false, nil
			}
			if it.Suggested > 0 {
				Choose(p, it, it.Candidates[it.Suggested-1], "approved")
				return false, nil
			}
			_, _ = fmt.Fprintln(out, "  nothing to accept; pick a number, search, or skip")
		case "n":
			q, ok := askLine(ctx, r, out, "  search for (e.g. Crash 1996): ")
			if !ok {
				return true, nil
			}
			if q == "" {
				continue
			}
			g := names.GuessFrom(q, "", false)
			if g.Title == "" {
				g.Title = q
			}
			res, err := s.Search(ctx, g.Title, g.Year)
			if err != nil {
				_, _ = fmt.Fprintln(out, "  search failed:", err)
				continue
			}
			if len(res) > 8 {
				res = res[:8]
			}
			it.Candidates, it.Suggested = res, 0
			if it.Status == "auto" {
				it.Status = "review"
			}
		case "i":
			v, ok := askLine(ctx, r, out, "  tmdb movie id: ")
			if !ok {
				return true, nil
			}
			id, convErr := strconv.Atoi(v)
			if convErr != nil {
				continue
			}
			c, err := s.Movie(ctx, id)
			if err != nil {
				_, _ = fmt.Fprintln(out, "  lookup failed:", err)
				continue
			}
			Choose(p, it, c, "approved")
			return false, nil
		default:
			i, convErr := strconv.Atoi(ans)
			if convErr != nil || i < 1 || i > len(it.Candidates) {
				_, _ = fmt.Fprintln(out, "  not a valid choice")
				continue
			}
			Choose(p, it, it.Candidates[i-1], "approved")
			return false, nil
		}
	}
}
