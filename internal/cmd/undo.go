package cmd

import (
	"github.com/dowhaus/apprun"
	"github.com/dowhaus/plexify/internal/fsutil"
)

// UndoCmd restores files moved by apply (dry-run unless --update is set).
func UndoCmd(c *apprun.Cmd) func() error {
	manifest := c.RegisterString("manifest", "", "", "manifest written by apply", apprun.Required())
	sum := c.AddSummary("plexify undo")

	return func() error {
		update := c.GetBool("update")
		res, err := fsutil.Undo(
			manifest,
			fsutil.WithUndoUpdate(update),
			fsutil.WithUndoOut(c.Stdout()),
		)
		sum.SetField("dry_run", !update)
		sum.SetCounter("restored", int64(res.Restored))
		sum.SetCounter("skipped", int64(res.Skipped))
		return err
	}
}
