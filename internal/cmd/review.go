package cmd

import (
	"errors"
	"os"

	"github.com/dowhaus/apprun"
	"github.com/dowhaus/plexify/internal/plexify"
	"github.com/dowhaus/plexify/internal/tmdb"
)

// ReviewCmd walks through uncertain or unmatched plan items interactively.
func ReviewCmd(c *apprun.Cmd) func() error {
	planPath := c.RegisterString("plan", "", "plan.json", "plan file")
	all := c.RegisterBool("all", "", false, "also step through confident matches")
	key := c.RegisterString("key", "", os.Getenv("TMDB_API_KEY"), "TMDB API key or v4 read token")
	sum := c.AddSummary("plexify review")

	return func() error {
		if key == "" {
			key = c.Config().GetString("tmdb_api_key")
		}
		if key == "" {
			return errors.New("no TMDB key: set TMDB_API_KEY (in env or .env) or pass --key")
		}
		searcher, err := tmdb.New(key)
		if err != nil {
			return err
		}
		p, err := plexify.LoadPlan(planPath)
		if err != nil {
			return err
		}
		res, err := plexify.Review(
			c.Context(),
			p,
			planPath,
			searcher,
			plexify.WithReviewAll(all),
			plexify.WithReviewIO(c.Stdin(), c.Stdout()),
		)
		sum.SetCounter("total", int64(res.Total))
		sum.SetCounter("reviewed", int64(res.Reviewed))
		return err
	}
}
