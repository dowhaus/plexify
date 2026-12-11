package cmd

import (
	"errors"
	"os"

	"github.com/dowhaus/apprun"
	"github.com/dowhaus/plexify/internal/plextv"
	"github.com/dowhaus/plexify/internal/tmdb"
)

// TVReviewCmd walks through uncertain TV shows and episodes interactively.
func TVReviewCmd(c *apprun.Cmd) func() error {
	planPath := c.RegisterString("plan", "", "tv-plan.json", "TV plan file")
	all := c.RegisterBool("all", "", false, "also step through confident shows")
	key := c.RegisterString("key", "", os.Getenv("TMDB_API_KEY"), "TMDB API key or v4 read token")
	sum := c.AddSummary("plexify tv review")

	return func() error {
		if key == "" {
			key = c.Config().GetString("tmdb_api_key")
		}
		if key == "" {
			return errors.New("no TMDB key: set TMDB_API_KEY (in env or .env) or pass --key")
		}
		client, err := tmdb.New(key)
		if err != nil {
			return err
		}
		p, err := plextv.LoadPlan(planPath)
		if err != nil {
			return err
		}
		resolver, err := plextv.NewResolver(client, plextv.WithIDs(p.WithIDs))
		if err != nil {
			return err
		}
		res, err := plextv.Review(
			c.Context(),
			p,
			planPath,
			resolver,
			plextv.WithReviewAll(all),
			plextv.WithReviewIO(c.Stdin(), c.Stdout()),
		)
		sum.SetCounter("shows_reviewed", int64(res.ShowsReviewed))
		sum.SetCounter("episodes_reviewed", int64(res.EpisodesReviewed))
		return err
	}
}
