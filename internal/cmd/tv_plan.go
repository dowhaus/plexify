package cmd

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/dowhaus/apprun"
	"github.com/dowhaus/plexify/internal/fsutil"
	"github.com/dowhaus/plexify/internal/plextv"
	"github.com/dowhaus/plexify/internal/tmdb"
	"github.com/dowhaus/sets"
)

// TVPlanCmd scans the TV library, matches shows and episodes on TMDB, and writes a plan JSON file.
func TVPlanCmd(c *apprun.Cmd) func() error {
	root := c.RegisterString("root", "", "", "TV library root, e.g. /media/Video/TV", apprun.Required())
	out := c.RegisterString("out", "", "tv-plan.json", "plan file to write")
	key := c.RegisterString("key", "", os.Getenv("TMDB_API_KEY"), "TMDB API key or v4 read token")
	addIDs := c.RegisterBool("add-ids", "", false, "append {tmdb-ID} tags to show folder names")
	source := c.RegisterString("source", "", "tmdb", "metadata database to query", apprun.OneOf("tmdb"))
	only := c.RegisterStrings("only", "", nil, "only scan these show folders (comma or space separated)")
	overwrite := c.RegisterBool("overwrite", "", false, "overwrite existing plan file instead of resuming")
	sum := c.AddSummary("plexify tv plan")

	return func() error {
		if key == "" {
			key = c.Config().GetString("tmdb_api_key")
		}
		if key == "" {
			return errors.New("no TMDB key: set TMDB_API_KEY (in env or .env) or pass --key")
		}
		client, err := tmdb.New(key)
		if err != nil {
			return err
		}
		onlySet := sets.New[string]()
		for _, s := range only {
			onlySet.Add(strings.ToLower(strings.TrimSpace(s)))
		}
		shows, loose, err := plextv.Scan(root, onlySet)
		if err != nil {
			return err
		}
		absRoot, err := filepath.Abs(root)
		if err != nil {
			return err
		}
		p := &plextv.Plan{
			Root:    absRoot,
			WithIDs: addIDs,
			Created: time.Now(),
			Shows:   shows,
		}
		if !overwrite && fsutil.Exists(out) {
			prev, err := plextv.LoadPlan(out)
			if err != nil {
				return fmt.Errorf("load existing plan %s: %w (use --overwrite to replace)", out, err)
			}
			if err := plextv.MergePlan(prev, p); err != nil {
				return err
			}
		}
		slog.Info("TV library scanned", "source", source, "shows", len(shows), "loose_ignored", loose)

		resolver, err := plextv.NewResolver(client, plextv.WithIDs(addIDs))
		if err != nil {
			return err
		}
		ctx := c.Context()
		for i, sh := range p.Shows {
			if sh.Status != "" {
				if err := resolver.ResolvePending(ctx, sh); err != nil {
					if saveErr := plextv.SavePlan(p, out); saveErr != nil {
						slog.Warn("failed to save partial plan", "path", out, "err", saveErr)
					}
					return fmt.Errorf("at %s: %w (partial plan saved to %s)", sh.Dir, err, out)
				}
				continue
			}
			if err := resolver.MatchShow(ctx, sh); err != nil {
				if saveErr := plextv.SavePlan(p, out); saveErr != nil {
					slog.Warn("failed to save partial plan", "path", out, "err", saveErr)
				}
				return fmt.Errorf("at %s: %w (partial plan saved to %s)", sh.Dir, err, out)
			}
			slog.Info("matched show", "index", i+1, "total", len(p.Shows), "dir", sh.Dir, "status", sh.Status)
		}
		plextv.MarkDuplicates(p)
		if err := plextv.SavePlan(p, out); err != nil {
			return err
		}

		sum.SetField("plan", out)
		sum.SetCounter("shows", int64(len(shows)))
		sum.SetCounter("loose_ignored", int64(loose))
		for _, sh := range p.Shows {
			sum.Inc("show_" + sh.Status)
		}
		return nil
	}
}
