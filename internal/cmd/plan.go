package cmd

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/dowhaus/apprun"
	"github.com/dowhaus/plexify/internal/fsutil"
	"github.com/dowhaus/plexify/internal/plexify"
	"github.com/dowhaus/plexify/internal/tmdb"
)

// PlanCmd scans the movie library, queries TMDB, and writes a plan JSON file.
func PlanCmd(c *apprun.Cmd) func() error {
	root := c.RegisterString("root", "", "", "movie library root, e.g. /media/Video/Movies", apprun.Required())
	out := c.RegisterString("out", "", "plan.json", "plan file to write")
	boxed := c.RegisterString("boxed", "", "Boxed Sets", "boxed-set folder under root (leading numbers stripped)")
	key := c.RegisterString("key", "", os.Getenv("TMDB_API_KEY"), "TMDB API key or v4 read token")
	addIDs := c.RegisterBool("add-ids", "", false, "append {tmdb-ID} tags to folder and file names")
	source := c.RegisterString("source", "", "tmdb", "metadata database to query", apprun.OneOf("tmdb"))
	limit := c.RegisterInt("limit", "", 0, "only look at the first N files")
	noProbe := c.RegisterBool("no-ffprobe", "", false, "do not use ffprobe runtimes to break ties")
	overwrite := c.RegisterBool("overwrite", "", false, "overwrite existing plan file instead of resuming")
	sum := c.AddSummary("plexify plan")

	return func() error {
		if key == "" {
			key = c.Config().GetString("tmdb_api_key")
		}
		if key == "" {
			return errors.New("no TMDB key: set TMDB_API_KEY (in env or .env) or pass --key (free at themoviedb.org/settings/api)")
		}
		searcher, err := tmdb.New(key)
		if err != nil {
			return err
		}
		items, already, err := plexify.Scan(root, boxed, limit)
		if err != nil {
			return err
		}
		absRoot, err := filepath.Abs(root)
		if err != nil {
			return err
		}

		p := &plexify.Plan{
			Root:    absRoot,
			Boxed:   boxed,
			WithIDs: addIDs,
			Created: time.Now(),
			Items:   items,
		}
		if !overwrite && fsutil.Exists(out) {
			prev, err := plexify.LoadPlan(out)
			if err != nil {
				return fmt.Errorf("load existing plan %s: %w (use --overwrite to replace)", out, err)
			}
			if err := plexify.MergePlan(prev, p); err != nil {
				return err
			}
		}
		slog.Info("library scanned", "source", source, "to_process", len(items), "already_compliant", already)

		opts := []plexify.MatchOption{plexify.WithRoot(absRoot), plexify.WithIDs(addIDs)}
		if !noProbe {
			opts = append(opts, plexify.WithProber(plexify.ProbeRuntime))
		}
		matcher, err := plexify.NewMatcher(searcher, opts...)
		if err != nil {
			return err
		}

		ctx := c.Context()
		reused := 0
		for i, it := range p.Items {
			if it.Status != "" {
				reused++
				continue
			}
			if err := matcher.Match(ctx, p, it); err != nil {
				if saveErr := plexify.SavePlan(p, out); saveErr != nil {
					slog.Warn("failed to save partial plan", "path", out, "err", saveErr)
				}
				return fmt.Errorf("at %s: %w (partial plan saved to %s)", it.Src, err, out)
			}
			if (i+1)%25 == 0 {
				slog.Info("matching progress", "matched", i+1, "total", len(p.Items))
			}
		}
		sum.SetCounter("reused", int64(reused))

		if err := plexify.SavePlan(p, out); err != nil {
			return err
		}

		sum.SetField("plan", out)
		sum.SetCounter("already_compliant", int64(already))
		for _, it := range p.Items {
			sum.Inc(it.Status)
		}
		slog.Info("wrote plan", "path", out)
		return nil
	}
}
