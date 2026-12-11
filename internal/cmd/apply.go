package cmd

import (
	"path/filepath"
	"time"

	"github.com/dowhaus/apprun"
	"github.com/dowhaus/plexify/internal/plexify"
)

// ApplyCmd moves matched files into Plex's layout (dry-run unless --update is set).
func ApplyCmd(c *apprun.Cmd) func() error {
	planPath := c.RegisterString("plan", "", "plan.json", "plan file")
	yes := c.RegisterBool("yes", "", false, "do not ask for confirmation when --update is set")
	onlyApproved := c.RegisterBool("only-approved", "", false, "skip confident matches not explicitly approved")
	manifest := c.RegisterString("manifest", "", "", "undo manifest to write (default: timestamped next to plan)")
	sum := c.AddSummary("plexify apply")

	return func() error {
		update := c.GetBool("update")
		p, err := plexify.LoadPlan(planPath)
		if err != nil {
			return err
		}
		if manifest == "" {
			manifest = filepath.Join(filepath.Dir(planPath), "manifest-"+time.Now().Format("20060102-150405")+".jsonl")
		}
		res, err := plexify.Apply(
			p,
			plexify.WithUpdate(update),
			plexify.WithYes(yes),
			plexify.WithOnlyApproved(onlyApproved),
			plexify.WithManifest(manifest),
			plexify.WithApplyIO(c.Stdin(), c.Stdout()),
		)
		sum.SetField("dry_run", !update)
		sum.SetCounter("todo", int64(res.Todo))
		sum.SetCounter("done", int64(res.Done))
		sum.SetCounter("already_done", int64(res.Already))
		sum.SetCounter("failed", int64(res.Failed))
		sum.SetCounter("skipped", int64(res.Skipped))
		return err
	}
}
