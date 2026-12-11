package cmd

import (
	"errors"

	"github.com/dowhaus/apprun"
)

// TVCmd registers TV library subcommands.
func TVCmd(c *apprun.Cmd) func() error {
	c.AddSubCommand("plan", "Scan TV library, look up shows/episodes on TMDB, and write a plan", TVPlanCmd)
	c.AddSubCommand("show", "Print what the TV plan would do", TVShowCmd)
	c.AddSubCommand("review", "Walk through uncertain shows and episodes interactively", TVReviewCmd)
	c.AddSubCommand("apply", "Move matched episodes into Plex layout (dry-run unless --update)", TVApplyCmd)
	c.AddSubCommand("undo", "Restore moved files from an apply manifest (dry-run unless --update)", UndoCmd)

	return func() error {
		return errors.New("subcommand required; run \"plexify tv help\" for usage")
	}
}
