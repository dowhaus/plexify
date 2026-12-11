package tmdb_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/dowhaus/plexify/internal/tmdb"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) Do(req *http.Request) (*http.Response, error) {
	return f(req)
}

func jsonResp(code int, body string) *http.Response {
	return &http.Response{
		StatusCode: code,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func TestNewValidation(t *testing.T) {
	if _, err := tmdb.New(""); err == nil {
		t.Fatal("expected error for empty api key")
	}
}

func TestSearchAndMovie(t *testing.T) {
	calls := 0
	hc := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.URL.Query().Get("api_key") != "k" && req.Header.Get("Authorization") != "Bearer eyJtoken" {
			return jsonResp(http.StatusUnauthorized, `{"status_message":"no"}`), nil
		}
		switch req.URL.Path {
		case "/v3/search/movie":
			if req.URL.Query().Get("year") == "1996" {
				return jsonResp(http.StatusOK, `{"results":[{"id":1,"title":"Crash","original_title":"Crash","release_date":"1996-10-17","popularity":10}]}`), nil
			}
			return jsonResp(http.StatusOK, `{"results":[{"id":2,"title":"Crash","release_date":"2004-05-06","popularity":50},{"id":1,"title":"Crash","release_date":"1996-10-17","popularity":10}]}`), nil
		case "/v3/movie/1":
			return jsonResp(http.StatusOK, `{"id":1,"title":"Crash","release_date":"1996-10-17","runtime":100}`), nil
		default:
			return jsonResp(http.StatusNotFound, `{}`), nil
		}
	})

	c, err := tmdb.New("k", tmdb.WithBaseURL("https://example.invalid/v3/"), tmdb.WithHTTPClient(hc), tmdb.WithSleep(func(time.Duration) {}))
	if err != nil {
		t.Fatal(err)
	}
	res, err := c.Search(context.Background(), "Crash", 0)
	if err != nil || len(res) != 2 || res[1].Year != 1996 {
		t.Fatalf("search: err=%v res=%+v", err, res)
	}
	resYear, err := c.Search(context.Background(), "Crash", 1996)
	if err != nil || len(resYear) != 1 || resYear[0].ID != 1 {
		t.Fatalf("search year: err=%v res=%+v", err, resYear)
	}
	m, err := c.Movie(context.Background(), 1)
	if err != nil || m.Runtime != 100 || m.Year != 1996 {
		t.Fatalf("movie: err=%v m=%+v", err, m)
	}

	// v4 bearer token path
	bearer, err := tmdb.New("eyJtoken", tmdb.WithBaseURL("https://example.invalid/v3"), tmdb.WithHTTPClient(hc), tmdb.WithSleep(func(time.Duration) {}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bearer.Search(context.Background(), "Crash", 0); err != nil {
		t.Fatalf("bearer search: %v", err)
	}

	// 401 unauthorized
	bad, _ := tmdb.New("wrong", tmdb.WithBaseURL("https://example.invalid/v3"), tmdb.WithHTTPClient(hc), tmdb.WithSleep(func(time.Duration) {}))
	if _, err := bad.Search(context.Background(), "Crash", 0); err == nil || !strings.Contains(err.Error(), "401") {
		t.Errorf("expected 401 error, got %v", err)
	}
	if _, err := bad.Movie(context.Background(), 1); err == nil || !strings.Contains(err.Error(), "401") {
		t.Errorf("expected 401 error for Movie, got %v", err)
	}

	// 404 non-OK HTTP status
	if _, err := c.Movie(context.Background(), 999); err == nil || !strings.Contains(err.Error(), "404") {
		t.Errorf("expected 404 error, got %v", err)
	}
}

func TestRateLimitAndErrors(t *testing.T) {
	attempts := 0
	hc := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		attempts++
		if attempts == 1 {
			resp := jsonResp(http.StatusTooManyRequests, `{}`)
			resp.Header.Set("Retry-After", "1")
			return resp, nil
		}
		return jsonResp(http.StatusOK, `{"results":[]}`), nil
	})
	c, _ := tmdb.New("k", tmdb.WithBaseURL("https://example.invalid"), tmdb.WithHTTPClient(hc), tmdb.WithSleep(func(time.Duration) {}))
	if _, err := c.Search(context.Background(), "x", 0); err != nil {
		t.Fatalf("expected retry to succeed, got %v", err)
	}

	// Exhaust all 4 rate-limit attempts
	always429 := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return jsonResp(http.StatusTooManyRequests, `{}`), nil
	})
	c429, _ := tmdb.New("k", tmdb.WithBaseURL("https://example.invalid"), tmdb.WithHTTPClient(always429), tmdb.WithSleep(func(time.Duration) {}))
	if _, err := c429.Search(context.Background(), "x", 0); err == nil || !strings.Contains(err.Error(), "rate limited") {
		t.Errorf("expected rate limit error, got %v", err)
	}

	// Transport error
	errClient := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return nil, errors.New("boom")
	})
	cErr, _ := tmdb.New("k", tmdb.WithBaseURL("https://example.invalid"), tmdb.WithHTTPClient(errClient), tmdb.WithSleep(func(time.Duration) {}))
	if _, err := cErr.Search(context.Background(), "x", 0); err == nil {
		t.Error("expected transport error")
	}

	// Canceled context
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.Search(ctx, "x", 0); !errors.Is(err, context.Canceled) {
		t.Errorf("expected context.Canceled, got %v", err)
	}

	// Bad URL in NewRequestWithContext
	cBadURL, _ := tmdb.New("k", tmdb.WithBaseURL("://bad-url"), tmdb.WithHTTPClient(hc), tmdb.WithSleep(func(time.Duration) {}))
	if _, err := cBadURL.Search(context.Background(), "x", 0); err == nil {
		t.Error("expected URL parse error")
	}
}
