// Package cmd defines the apprun CLI command tree for plexify.
package cmd

import (
	"errors"

	"github.com/dowhaus/apprun"
)

// RootCmd configures the root plexify command and registers movies, tv, and undo.
func RootCmd(c *apprun.Cmd) func() error {
	c.AddSubCommand("movies", "Organize a movie library", MoviesCmd)
	c.AddSubCommand("tv", "Organize a TV show library", TVCmd)
	c.AddSubCommand("undo", "Restore moved files from an apply manifest (dry-run unless --update)", UndoCmd)

	return func() error {
		return errors.New("subcommand required; run \"plexify help\" for usage")
	}
}
