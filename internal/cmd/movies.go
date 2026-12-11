package cmd

import (
	"errors"

	"github.com/dowhaus/apprun"
)

// MoviesCmd registers movie library subcommands.
func MoviesCmd(c *apprun.Cmd) func() error {
	c.AddSubCommand("plan", "Scan movie library, look up on TMDB, and write a plan", PlanCmd)
	c.AddSubCommand("show", "Print what the movie plan would do", ShowCmd)
	c.AddSubCommand("review", "Walk through uncertain movie matches interactively", ReviewCmd)
	c.AddSubCommand("apply", "Move matched movies into Plex layout (dry-run unless --update)", ApplyCmd)
	c.AddSubCommand("undo", "Restore moved files from an apply manifest (dry-run unless --update)", UndoCmd)

	return func() error {
		return errors.New("subcommand required; run \"plexify movies help\" for usage")
	}
}
