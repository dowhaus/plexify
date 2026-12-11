package tmdb_test

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/dowhaus/plexify/internal/tmdb"
)

func TestTVSearchShowByIDAndSeasons(t *testing.T) {
	seasonCalls := 0
	hc := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/v3/search/tv":
			return jsonResp(http.StatusOK, `{"results":[{"id":4608,"name":"30 Rock","original_name":"30 Rock","first_air_date":"2006-10-11","popularity":80}]}`), nil
		case "/v3/tv/4608":
			return jsonResp(http.StatusOK, `{"id":4608,"name":"30 Rock","first_air_date":"2006-10-11","seasons":[{"season_number":1},{"season_number":99}]}`), nil
		case "/v3/tv/4608/season/1":
			seasonCalls++
			return jsonResp(http.StatusOK, `{"episodes":[{"episode_number":1,"name":"Pilot"}]}`), nil
		case "/v3/tv/4608/season/99":
			return jsonResp(http.StatusNotFound, `{}`), nil
		default:
			return jsonResp(http.StatusNotFound, `{}`), nil
		}
	})

	c, err := tmdb.New("k", tmdb.WithBaseURL("https://example.invalid/v3"), tmdb.WithHTTPClient(hc), tmdb.WithSleep(func(time.Duration) {}))
	if err != nil {
		t.Fatal(err)
	}
	shows, err := c.SearchShow(context.Background(), "30 Rock", 2006)
	if err != nil || len(shows) != 1 || shows[0].ID != 4608 {
		t.Fatalf("SearchShow: err=%v shows=%+v", err, shows)
	}
	sh, err := c.ShowByID(context.Background(), 4608)
	if err != nil || sh.Year != 2006 {
		t.Fatalf("ShowByID: err=%v sh=%+v", err, sh)
	}
	seasons, err := c.Seasons(context.Background(), 4608)
	if err != nil || len(seasons[1]) != 1 || seasons[1][0].Name != "Pilot" {
		t.Fatalf("Seasons: err=%v seasons=%+v", err, seasons)
	}
	// Cached on second call.
	_, _ = c.Seasons(context.Background(), 4608)
	if seasonCalls != 1 {
		t.Errorf("expected cached Seasons call, got %d HTTP season fetches", seasonCalls)
	}

	if _, err := c.ShowByID(context.Background(), 999); !errors.Is(err, tmdb.ErrNotFound) {
		t.Errorf("expected ErrNotFound, got %v", err)
	}
}
