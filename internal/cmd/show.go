package cmd

import (
	"github.com/dowhaus/apprun"
	"github.com/dowhaus/plexify/internal/plexify"
)

// ShowCmd prints the contents and status totals of a saved plan file.
func ShowCmd(c *apprun.Cmd) func() error {
	planPath := c.RegisterString("plan", "", "plan.json", "plan file")
	status := c.RegisterString("status", "", "", "only show this status", apprun.OneOf("", "auto", "review", "unmatched", "approved", "skip"))
	sum := c.AddSummary("plexify show")

	return func() error {
		p, err := plexify.LoadPlan(planPath)
		if err != nil {
			return err
		}
		counts, err := plexify.Show(p, status, c.Stdout())
		if err != nil {
			return err
		}
		for k, v := range counts {
			sum.SetCounter(k, int64(v))
		}
		return nil
	}
}
