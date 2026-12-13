package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Qbit is a minimal qBittorrent Web API client.
type Qbit struct {
	base     string
	username string
	password string
	apiKey   string // sent as "Authorization: Bearer", replaces the login (qBittorrent 5.2.0+)
	http     *http.Client

	mu       sync.Mutex
	loggedIn bool
	version  string
}

type Torrent struct {
	Hash       string  `json:"hash"`
	Name       string  `json:"name"`
	SavePath   string  `json:"save_path"`
	Progress   float64 `json:"progress"`
	AmountLeft int64   `json:"amount_left"`
	State      string  `json:"state"`
}

func NewQbit(base, username, password string) *Qbit {
	jar, _ := cookiejar.New(nil)
	return &Qbit{
		base:     base,
		username: username,
		password: password,
		http:     &http.Client{Timeout: 30 * time.Second, Jar: jar},
	}
}

// login authenticates with username and password when they are configured. With an
// API key, or without credentials (qBittorrent authentication bypass), no login runs.
func (q *Qbit) login(ctx context.Context) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.loggedIn || q.apiKey != "" || (q.username == "" && q.password == "") {
		return nil
	}
	form := url.Values{"username": {q.username}, "password": {q.password}}
	body, status, err := q.raw(ctx, http.MethodPost, "/api/v2/auth/login", form)
	if err != nil {
		return err
	}
	if status != http.StatusOK || strings.TrimSpace(string(body)) != "Ok." {
		return fmt.Errorf("qBittorrent login failed (HTTP %d)", status)
	}
	q.loggedIn = true
	return nil
}

func (q *Qbit) raw(ctx context.Context, method, path string, form url.Values) ([]byte, int, error) {
	var req *http.Request
	var err error
	if method == http.MethodPost {
		req, err = http.NewRequestWithContext(ctx, method, q.base+path, strings.NewReader(form.Encode()))
		if err == nil {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
	} else {
		u := q.base + path
		if len(form) > 0 {
			u += "?" + form.Encode()
		}
		req, err = http.NewRequestWithContext(ctx, method, u, nil)
	}
	if err != nil {
		return nil, 0, err
	}
	if q.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+q.apiKey)
	}
	log.Printf("qbittorrent: %s %s", method, path)
	start := time.Now()
	resp, err := q.http.Do(req)
	if err != nil {
		log.Printf("qbittorrent: %s %s -> failed after %s: %v", method, path, since(start), err)
		return nil, 0, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if resp.StatusCode != http.StatusOK {
		log.Printf("qbittorrent: %s %s -> HTTP %d (%s)", method, path, resp.StatusCode, since(start))
	}
	return body, resp.StatusCode, err
}

// call logs in when needed and retries once after a 403 (expired session).
func (q *Qbit) call(ctx context.Context, method, path string, form url.Values) ([]byte, error) {
	for attempt := 0; attempt < 2; attempt++ {
		if err := q.login(ctx); err != nil {
			return nil, err
		}
		body, status, err := q.raw(ctx, method, path, form)
		if err != nil {
			return nil, err
		}
		if status == http.StatusForbidden && attempt == 0 {
			q.mu.Lock()
			q.loggedIn = false
			q.mu.Unlock()
			continue
		}
		if status != http.StatusOK {
			return nil, fmt.Errorf("qBittorrent %s %s: HTTP %d: %s", method, path, status, strings.TrimSpace(string(body)))
		}
		return body, nil
	}
	return nil, fmt.Errorf("qBittorrent %s %s: forbidden", method, path)
}

func (q *Qbit) Torrent(ctx context.Context, hash string) (*Torrent, error) {
	body, err := q.call(ctx, http.MethodGet, "/api/v2/torrents/info", url.Values{"hashes": {hash}})
	if err != nil {
		return nil, err
	}
	var list []Torrent
	if err := json.Unmarshal(body, &list); err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, fmt.Errorf("torrent %s not found in qBittorrent", hash)
	}
	return &list[0], nil
}

func (q *Qbit) Completed(ctx context.Context) ([]Torrent, error) {
	body, err := q.call(ctx, http.MethodGet, "/api/v2/torrents/info", url.Values{"filter": {"completed"}})
	if err != nil {
		return nil, err
	}
	var list []Torrent
	return list, json.Unmarshal(body, &list)
}

func (q *Qbit) SetLocation(ctx context.Context, hash, location string) error {
	_, err := q.call(ctx, http.MethodPost, "/api/v2/torrents/setLocation",
		url.Values{"hashes": {hash}, "location": {location}})
	return err
}

// Start starts a stopped torrent. Web API 2.11.0 (qBittorrent 5) renamed
// "resume" to "start".
func (q *Qbit) Start(ctx context.Context, hash string) error {
	v, err := q.webAPIVersion(ctx)
	if err != nil {
		return err
	}
	path := "/api/v2/torrents/resume"
	if versionAtLeast(v, 2, 11, 0) {
		path = "/api/v2/torrents/start"
	}
	_, err = q.call(ctx, http.MethodPost, path, url.Values{"hashes": {hash}})
	return err
}

func (q *Qbit) webAPIVersion(ctx context.Context) (string, error) {
	q.mu.Lock()
	v := q.version
	q.mu.Unlock()
	if v != "" {
		return v, nil
	}
	body, err := q.call(ctx, http.MethodGet, "/api/v2/app/webapiVersion", nil)
	if err != nil {
		return "", err
	}
	v = strings.TrimSpace(string(body))
	q.mu.Lock()
	q.version = v
	q.mu.Unlock()
	return v, nil
}

func versionAtLeast(v string, major, minor, patch int) bool {
	want := []int{major, minor, patch}
	parts := strings.Split(v, ".")
	for i := 0; i < 3; i++ {
		n := 0
		if i < len(parts) {
			n, _ = strconv.Atoi(parts[i])
		}
		if n != want[i] {
			return n > want[i]
		}
	}
	return true
}
