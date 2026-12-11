package cmd

import (
	"github.com/dowhaus/apprun"
	"github.com/dowhaus/plexify/internal/plextv"
)

// TVShowCmd prints the contents and status totals of a saved TV plan file.
func TVShowCmd(c *apprun.Cmd) func() error {
	planPath := c.RegisterString("plan", "", "tv-plan.json", "TV plan file")
	verbose := c.RegisterBool("details", "d", false, "list every episode")
	status := c.RegisterString("status", "", "", "only show this status", apprun.OneOf("", "auto", "review", "unmatched", "approved", "skip", "done", "pending"))
	sum := c.AddSummary("plexify tv show")

	return func() error {
		p, err := plextv.LoadPlan(planPath)
		if err != nil {
			return err
		}
		s, err := plextv.ShowPlan(p, verbose, status, c.Stdout())
		if err != nil {
			return err
		}
		sum.SetCounter("shows", int64(s.Shows))
		sum.SetCounter("episodes", int64(s.Episodes))
		sum.SetCounter("auto", int64(s.Auto))
		sum.SetCounter("approved", int64(s.Approved))
		sum.SetCounter("done", int64(s.Done))
		sum.SetCounter("review", int64(s.Review))
		sum.SetCounter("unmatched", int64(s.Unmatched))
		return nil
	}
}
