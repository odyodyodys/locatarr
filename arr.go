package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Arr is a minimal client for the Radarr and Sonarr v3 API.
type Arr struct {
	name   string // "radarr" or "sonarr", used in logs
	base   string
	apiKey string
	http   *http.Client
}

func NewArr(name, base, apiKey string) *Arr {
	return &Arr{name: name, base: base, apiKey: apiKey, http: &http.Client{Timeout: 30 * time.Second}}
}

func (a *Arr) do(ctx context.Context, method, path string, query url.Values, in, out any) error {
	u := a.base + "/api/v3" + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return err
	}
	req.Header.Set("X-Api-Key", a.apiKey)
	req.Header.Set("Accept", "application/json")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	log.Printf("%s: %s /api/v3%s", a.name, method, path)
	start := time.Now()
	resp, err := a.http.Do(req)
	if err != nil {
		log.Printf("%s: %s /api/v3%s -> failed after %s: %v", a.name, method, path, since(start), err)
		return err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		log.Printf("%s: %s /api/v3%s -> HTTP %d (%s)", a.name, method, path, resp.StatusCode, since(start))
		return fmt.Errorf("%s %s %s: HTTP %d", a.name, method, path, resp.StatusCode)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(b, out)
}

type historyPage struct {
	Records []struct {
		MovieID    int    `json:"movieId"`
		SeriesID   int    `json:"seriesId"`
		DownloadID string `json:"downloadId"`
	} `json:"records"`
}

// GrabbedItem returns the movie ID (Radarr) or series ID (Sonarr) that grabbed
// the torrent, or 0 when this app did not grab it.
func (a *Arr) GrabbedItem(ctx context.Context, hash string) (int, error) {
	// Radarr and Sonarr store the hash in upper case, qBittorrent reports lower case.
	for _, id := range []string{strings.ToUpper(hash), strings.ToLower(hash)} {
		var page historyPage
		q := url.Values{"downloadId": {id}, "eventType": {"1"}, "pageSize": {"10"}}
		if err := a.do(ctx, http.MethodGet, "/history", q, nil, &page); err != nil {
			return 0, err
		}
		for _, r := range page.Records {
			if !strings.EqualFold(r.DownloadID, hash) {
				continue
			}
			if r.MovieID > 0 {
				return r.MovieID, nil
			}
			if r.SeriesID > 0 {
				return r.SeriesID, nil
			}
		}
	}
	return 0, nil
}

type Movie struct {
	ID        int    `json:"id"`
	Path      string `json:"path"`
	HasFile   bool   `json:"hasFile"`
	MovieFile *struct {
		Path string `json:"path"`
	} `json:"movieFile"`
}

func (a *Arr) Movie(ctx context.Context, id int) (*Movie, error) {
	var m Movie
	return &m, a.do(ctx, http.MethodGet, "/movie/"+strconv.Itoa(id), nil, nil, &m)
}

type Series struct {
	ID           int    `json:"id"`
	Path         string `json:"path"`
	SeasonFolder bool   `json:"seasonFolder"`
}

func (a *Arr) Series(ctx context.Context, id int) (*Series, error) {
	var s Series
	return &s, a.do(ctx, http.MethodGet, "/series/"+strconv.Itoa(id), nil, nil, &s)
}

type Naming struct {
	SeasonFolderFormat   string `json:"seasonFolderFormat"`
	SpecialsFolderFormat string `json:"specialsFolderFormat"`
}

func (a *Arr) Naming(ctx context.Context) (*Naming, error) {
	var n Naming
	return &n, a.do(ctx, http.MethodGet, "/config/naming", nil, nil, &n)
}

type EpisodeFile struct {
	Path string `json:"path"`
}

func (a *Arr) EpisodeFiles(ctx context.Context, seriesID int) ([]EpisodeFile, error) {
	var files []EpisodeFile
	q := url.Values{"seriesId": {strconv.Itoa(seriesID)}}
	return files, a.do(ctx, http.MethodGet, "/episodefile", q, nil, &files)
}

type command struct {
	ID     int    `json:"id"`
	Status string `json:"status"`
}

// RunCommand posts a command and waits until it is no longer queued or started.
func (a *Arr) RunCommand(ctx context.Context, body map[string]any, wait time.Duration) (string, error) {
	var c command
	if err := a.do(ctx, http.MethodPost, "/command", nil, body, &c); err != nil {
		return "", err
	}
	deadline := time.Now().Add(wait)
	for time.Now().Before(deadline) {
		switch c.Status {
		case "completed", "failed", "aborted", "cancelled", "orphaned":
			return c.Status, nil
		}
		select {
		case <-ctx.Done():
			return c.Status, ctx.Err()
		case <-time.After(2 * time.Second):
		}
		if err := a.do(ctx, http.MethodGet, "/command/"+strconv.Itoa(c.ID), nil, nil, &c); err != nil {
			return "", err
		}
	}
	return c.Status, fmt.Errorf("%s command %d still %q after %s", a.name, c.ID, c.Status, wait)
}

type systemStatus struct {
	AppName string `json:"appName"`
	Version string `json:"version"`
}

// Status returns the application name and version (GET /api/v3/system/status).
func (a *Arr) Status(ctx context.Context) (*systemStatus, error) {
	var s systemStatus
	return &s, a.do(ctx, http.MethodGet, "/system/status", nil, nil, &s)
}

// since returns the elapsed time rounded to milliseconds, for log lines.
func since(t time.Time) time.Duration { return time.Since(t).Round(time.Millisecond) }
