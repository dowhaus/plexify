// Package tmdb provides a rate-limited client for The Movie Database (TMDB) v3 API.
package tmdb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const defaultBaseURL = "https://api.themoviedb.org/3"

// Sentinel errors returned by TMDB API calls.
var (
	ErrAuth     = errors.New("TMDB rejected the API key (401)")
	ErrNotFound = errors.New("not found on TMDB (404)")
)

// Candidate represents a movie result returned by TMDB.
type Candidate struct {
	ID         int     `json:"id"`
	Title      string  `json:"title"`
	OrigTitle  string  `json:"orig_title,omitempty"`
	Year       int     `json:"year"`
	Popularity float64 `json:"popularity,omitempty"`
	Runtime    int     `json:"runtime,omitempty"`
}

// ShowCand represents a TV series result returned by TMDB.
type ShowCand struct {
	ID         int     `json:"id"`
	Name       string  `json:"name"`
	OrigName   string  `json:"orig_name,omitempty"`
	Year       int     `json:"year"`
	Popularity float64 `json:"popularity,omitempty"`
	Fit        string  `json:"fit,omitempty"`
}

// Episode represents a single TV episode returned by TMDB.
type Episode struct {
	Season int
	Number int
	Name   string
}

// Searcher queries TMDB for movie candidates and details.
type Searcher interface {
	Search(ctx context.Context, title string, year int) ([]Candidate, error)
	Movie(ctx context.Context, id int) (Candidate, error)
}

// TVSearcher queries TMDB for TV series and episode lists.
type TVSearcher interface {
	SearchShow(ctx context.Context, name string, year int) ([]ShowCand, error)
	ShowByID(ctx context.Context, id int) (ShowCand, error)
	Seasons(ctx context.Context, id int) (map[int][]Episode, error)
}

// Client combines movie and TV TMDB search capabilities.
type Client interface {
	Searcher
	TVSearcher
}

// HTTPClient executes HTTP requests.
type HTTPClient interface {
	Do(req *http.Request) (*http.Response, error)
}

// Option configures a TMDB Client created by New.
type Option func(*client)

// WithBaseURL overrides the TMDB API base URL.
func WithBaseURL(base string) Option {
	return func(c *client) {
		if base != "" {
			c.base = strings.TrimRight(base, "/")
		}
	}
}

// WithHTTPClient overrides the HTTP client used for API requests.
func WithHTTPClient(hc HTTPClient) Option {
	return func(c *client) {
		if hc != nil {
			c.hc = hc
		}
	}
}

// WithSleep overrides the sleep function used for rate limiting and retries.
func WithSleep(fn func(time.Duration)) Option {
	return func(c *client) {
		if fn != nil {
			c.sleep = fn
		}
	}
}

type client struct {
	key         string
	base        string
	hc          HTTPClient
	sleep       func(time.Duration)
	last        time.Time
	seasonCache map[int]map[int][]Episode
}

// New constructs a TMDB Client using a v3 API key or v4 read-access token.
func New(apiKey string, opts ...Option) (Client, error) {
	if strings.TrimSpace(apiKey) == "" {
		return nil, errors.New("tmdb: api key is required")
	}
	c := &client{
		key:         apiKey,
		base:        defaultBaseURL,
		hc:          &http.Client{Timeout: 30 * time.Second},
		sleep:       time.Sleep,
		seasonCache: map[int]map[int][]Episode{},
	}
	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}
	return c, nil
}

func (c *client) get(ctx context.Context, path string, q url.Values, out any) error {
	if q == nil {
		q = url.Values{}
	}
	bearer := strings.HasPrefix(c.key, "eyJ")
	if !bearer {
		q.Set("api_key", c.key)
	}
	u := c.base + path + "?" + q.Encode()

	for attempt := range 4 {
		if err := ctx.Err(); err != nil {
			return err
		}
		if d := time.Since(c.last); d < 30*time.Millisecond {
			c.sleep(30*time.Millisecond - d)
		}
		c.last = time.Now()

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return err
		}
		if bearer {
			req.Header.Set("Authorization", "Bearer "+c.key)
		}
		resp, err := c.hc.Do(req)
		if err != nil {
			return err
		}
		if resp.StatusCode == http.StatusTooManyRequests {
			wait, convErr := strconv.Atoi(resp.Header.Get("Retry-After"))
			if closeErr := resp.Body.Close(); closeErr != nil {
				slog.Debug("close TMDB response body", "err", closeErr)
			}
			if convErr != nil || wait <= 0 {
				wait = 2
			}
			slog.Debug("TMDB rate limited, retrying", "path", path, "attempt", attempt+1, "wait_sec", wait)
			c.sleep(time.Duration(wait) * time.Second)
			continue
		}
		err = decodeResponse(path, resp, out)
		if closeErr := resp.Body.Close(); closeErr != nil {
			slog.Debug("close TMDB response body", "err", closeErr)
		}
		return err
	}
	return fmt.Errorf("TMDB %s: rate limited too many times", path)
}

func decodeResponse(path string, resp *http.Response, out any) error {
	switch resp.StatusCode {
	case http.StatusOK:
		return json.NewDecoder(resp.Body).Decode(out)
	case http.StatusUnauthorized:
		return ErrAuth
	case http.StatusNotFound:
		return fmt.Errorf("%s: %w", path, ErrNotFound)
	default:
		return fmt.Errorf("TMDB %s: HTTP %d", path, resp.StatusCode)
	}
}

type tmdbMovie struct {
	ID            int     `json:"id"`
	Title         string  `json:"title"`
	OriginalTitle string  `json:"original_title"`
	ReleaseDate   string  `json:"release_date"`
	Popularity    float64 `json:"popularity"`
	Runtime       int     `json:"runtime"`
}

func (m tmdbMovie) candidate() Candidate {
	y := 0
	if len(m.ReleaseDate) >= 4 {
		if v, err := strconv.Atoi(m.ReleaseDate[:4]); err == nil {
			y = v
		}
	}
	return Candidate{
		ID:         m.ID,
		Title:      m.Title,
		OrigTitle:  m.OriginalTitle,
		Year:       y,
		Popularity: m.Popularity,
		Runtime:    m.Runtime,
	}
}

// Search queries TMDB for movies matching title and optional year.
func (c *client) Search(ctx context.Context, title string, year int) ([]Candidate, error) {
	slog.Debug("searching TMDB movies", "title", title, "year", year)
	q := url.Values{"query": {title}, "include_adult": {"false"}}
	if year > 0 {
		q.Set("year", strconv.Itoa(year))
	}
	var r struct {
		Results []tmdbMovie `json:"results"`
	}
	if err := c.get(ctx, "/search/movie", q, &r); err != nil {
		return nil, err
	}
	out := make([]Candidate, 0, len(r.Results))
	for _, m := range r.Results {
		out = append(out, m.candidate())
	}
	slog.Debug("TMDB movie search complete", "title", title, "year", year, "results", len(out))
	return out, nil
}

// Movie fetches full details (including runtime) for a TMDB movie ID.
func (c *client) Movie(ctx context.Context, id int) (Candidate, error) {
	slog.Debug("fetching TMDB movie", "id", id)
	var m tmdbMovie
	if err := c.get(ctx, "/movie/"+strconv.Itoa(id), nil, &m); err != nil {
		return Candidate{}, err
	}
	return m.candidate(), nil
}

type tmdbShow struct {
	ID           int     `json:"id"`
	Name         string  `json:"name"`
	OriginalName string  `json:"original_name"`
	FirstAirDate string  `json:"first_air_date"`
	Popularity   float64 `json:"popularity"`
	Seasons      []struct {
		SeasonNumber int `json:"season_number"`
	} `json:"seasons"`
}

func (s tmdbShow) cand() ShowCand {
	y := 0
	if len(s.FirstAirDate) >= 4 {
		if v, err := strconv.Atoi(s.FirstAirDate[:4]); err == nil {
			y = v
		}
	}
	return ShowCand{
		ID:         s.ID,
		Name:       s.Name,
		OrigName:   s.OriginalName,
		Year:       y,
		Popularity: s.Popularity,
	}
}

// SearchShow queries TMDB for TV series matching name and optional first air year.
func (c *client) SearchShow(ctx context.Context, name string, year int) ([]ShowCand, error) {
	slog.Debug("searching TMDB TV shows", "name", name, "year", year)
	q := url.Values{"query": {name}, "include_adult": {"false"}}
	if year > 0 {
		q.Set("first_air_date_year", strconv.Itoa(year))
	}
	var r struct {
		Results []tmdbShow `json:"results"`
	}
	if err := c.get(ctx, "/search/tv", q, &r); err != nil {
		return nil, err
	}
	out := make([]ShowCand, 0, len(r.Results))
	for _, s := range r.Results {
		out = append(out, s.cand())
	}
	slog.Debug("TMDB TV search complete", "name", name, "year", year, "results", len(out))
	return out, nil
}

// ShowByID fetches TV series details for a TMDB TV ID.
func (c *client) ShowByID(ctx context.Context, id int) (ShowCand, error) {
	slog.Debug("fetching TMDB TV show", "id", id)
	var s tmdbShow
	if err := c.get(ctx, "/tv/"+strconv.Itoa(id), nil, &s); err != nil {
		return ShowCand{}, err
	}
	return s.cand(), nil
}

// Seasons fetches and caches all seasons and episodes for a TMDB TV ID.
func (c *client) Seasons(ctx context.Context, id int) (map[int][]Episode, error) {
	if m, ok := c.seasonCache[id]; ok {
		return m, nil
	}
	slog.Debug("fetching TMDB TV seasons", "id", id)
	var show tmdbShow
	if err := c.get(ctx, "/tv/"+strconv.Itoa(id), nil, &show); err != nil {
		return nil, err
	}
	out := map[int][]Episode{}
	for _, s := range show.Seasons {
		var sr struct {
			Episodes []struct {
				Number int    `json:"episode_number"`
				Name   string `json:"name"`
			} `json:"episodes"`
		}
		err := c.get(ctx, fmt.Sprintf("/tv/%d/season/%d", id, s.SeasonNumber), nil, &sr)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, e := range sr.Episodes {
			out[s.SeasonNumber] = append(out[s.SeasonNumber], Episode{
				Season: s.SeasonNumber,
				Number: e.Number,
				Name:   e.Name,
			})
		}
	}
	c.seasonCache[id] = out
	return out, nil
}
