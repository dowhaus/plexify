package cmd

import (
	"path/filepath"
	"strings"
	"time"

	"github.com/dowhaus/apprun"
	"github.com/dowhaus/plexify/internal/plextv"
	"github.com/dowhaus/sets"
)

// TVApplyCmd moves matched episodes into Plex's layout (dry-run unless --update is set).
func TVApplyCmd(c *apprun.Cmd) func() error {
	planPath := c.RegisterString("plan", "", "tv-plan.json", "TV plan file")
	yes := c.RegisterBool("yes", "", false, "do not ask for confirmation when --update is set")
	only := c.RegisterStrings("only", "", nil, "only apply these show folders (comma or space separated)")
	manifest := c.RegisterString("manifest", "", "", "undo manifest to write (default: timestamped next to plan)")
	sum := c.AddSummary("plexify tv apply")

	return func() error {
		update := c.GetBool("update")
		p, err := plextv.LoadPlan(planPath)
		if err != nil {
			return err
		}
		if manifest == "" {
			manifest = filepath.Join(filepath.Dir(planPath), "manifest-"+time.Now().Format("20060102-150405")+".jsonl")
		}
		onlySet := sets.New[string]()
		for _, s := range only {
			onlySet.Add(strings.ToLower(strings.TrimSpace(s)))
		}
		res, err := plextv.Apply(
			p,
			plextv.WithUpdate(update),
			plextv.WithYes(yes),
			plextv.WithOnly(onlySet),
			plextv.WithManifest(manifest),
			plextv.WithApplyIO(c.Stdin(), c.Stdout()),
		)
		sum.SetField("dry_run", !update)
		sum.SetCounter("todo", int64(res.Todo))
		sum.SetCounter("done", int64(res.Done))
		sum.SetCounter("already_done", int64(res.Already))
		sum.SetCounter("failed", int64(res.Failed))
		sum.SetCounter("left_alone", int64(res.Left))
		return err
	}
}
