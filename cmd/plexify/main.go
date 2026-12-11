package main

import (
	"github.com/dowhaus/appconf"
	"github.com/dowhaus/apprun"
	"github.com/dowhaus/plexify/internal/cmd"
)

func main() {
	cfg := appconf.New(appconf.WithEnvPrefix("plexify"))
	if path := apprun.FindConfig("plexify", "config.json"); path != "" {
		_ = cfg.LoadFile(path)
	}
	app := apprun.NewCLI(
		cmd.RootCmd,
		"plexify",
		"Rename a movie collection into Plex's naming scheme",
		apprun.WithConfig(cfg),
	)
	app.Run()
}
