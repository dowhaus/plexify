package main

import (
	"log/slog"

	"github.com/dowhaus/appconf"
	"github.com/dowhaus/apprun"
	"github.com/dowhaus/plexify/internal/cmd"
)

func main() {
	cfg := appconf.New(appconf.WithEnvPrefix("plexify"))
	if path := apprun.FindConfig("plexify", "config.json"); path != "" {
		if err := cfg.LoadFile(path); err != nil {
			slog.Warn("failed to load config file", "path", path, "err", err)
		}
	}
	app := apprun.NewCLI(
		cmd.RootCmd,
		"plexify",
		"Rename a movie collection into Plex's naming scheme",
		apprun.WithConfig(cfg),
	)
	app.Run()
}
