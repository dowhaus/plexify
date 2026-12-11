# plexify

Renames movie and TV show collections into Plex's naming scheme using TMDB to resolve titles, years, and episode metadata.

**Movies:**

    Crash/crash_1996.avi
      -> Crash (1996)/Crash (1996).avi
    Boxed Sets/Indiana Jones/2 - Temple of Doom.avi
      -> Indiana Jones and the Temple of Doom (1984)/Indiana Jones and the Temple of Doom (1984).avi

**TV Shows:**

    Current/30 Rock/Season 3/14 - The Funcooker.avi
      -> Current/30 Rock (2006)/Season 03/30 Rock (2006) - s03e14 - The Funcooker.avi

Pass `--add-ids` to append `{tmdb-ID}` tags for exact Plex matching (metadata source is selected with `--source`, currently `tmdb`).

## Setup

    go build -o plexify ./cmd/plexify
    cp config.json.example config.json   # set tmdb_api_key (auto-loaded from ., /etc/plexify, or --config)

## Movies Usage

    ./plexify movies plan   --root /media/Video/Movies --out plan.json
    ./plexify movies show   --plan plan.json
    ./plexify movies review --plan plan.json
    ./plexify movies apply  --plan plan.json              # dry-run by default
    ./plexify movies apply  --plan plan.json --update     # apply moves (add --yes to skip prompt)

Try a small slice first with `--limit 50`.

## TV Usage

    ./plexify tv plan   --root /media/Video/TV --out tv-plan.json
    ./plexify tv show   --plan tv-plan.json               # add -d / --details to list every episode
    ./plexify tv review --plan tv-plan.json
    ./plexify tv apply  --plan tv-plan.json               # dry-run by default
    ./plexify tv apply  --plan tv-plan.json --update      # apply moves (add --only "30 Rock" for one show)

## Undo

    ./plexify undo --manifest manifest-YYYYMMDD-HHMMSS.jsonl            # dry-run restore
    ./plexify undo --manifest manifest-YYYYMMDD-HHMMSS.jsonl --update   # restore original layout

## Dry-Run Default (`--update` / `-u`)

`apply` and `undo` default to dry-run mode and only modify files when `--update` (`-u`) is passed.
`plan` and `review` only read media files and write the plan JSON staging file.

## Safety

- `apply` only moves `auto` and `approved` items.
- Refuses to overwrite existing files, rejects path-escaping destinations, and flags duplicate destinations.
- Moves are recorded in a JSONL manifest so `undo` can restore the original layout.
- Empty source directories (including OS clutter like `.DS_Store` and `Thumbs.db`) are cleaned up; directories with remaining files are left untouched.
