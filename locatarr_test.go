package main

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeQbit records calls and keeps one torrent's save path.
type fakeQbit struct {
	mu       sync.Mutex
	calls    []string
	savePath string
	keepPath bool // ignore setLocation, to simulate a failed move
	lag      int  // info calls that still report the old path after setLocation
	pending  string
	version  string
}

func (f *fakeQbit) server(t *testing.T) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		_ = r.ParseForm()
		f.calls = append(f.calls, r.URL.Path)
		switch r.URL.Path {
		case "/api/v2/app/webapiVersion":
			_, _ = w.Write([]byte(f.version))
		case "/api/v2/torrents/setLocation":
			if !f.keepPath {
				f.pending = r.Form.Get("location")
				if f.lag == 0 {
					f.savePath = f.pending
				}
			}
		case "/api/v2/torrents/info":
			if f.pending != "" {
				if f.lag > 0 {
					f.lag--
				} else {
					f.savePath = f.pending
				}
			}
			_ = json.NewEncoder(w).Encode([]Torrent{{Hash: "abc123", SavePath: f.savePath}})
		case "/api/v2/torrents/start", "/api/v2/torrents/resume":
		default:
			t.Errorf("unexpected qBittorrent call %s", r.URL.Path)
		}
	}))
}

func (f *fakeQbit) called(path string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.calls {
		if c == path {
			return true
		}
	}
	return false
}

func fakeSonarr(t *testing.T, seasonFolder bool, format string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Api-Key") != "key" {
			t.Errorf("missing API key header")
		}
		switch r.URL.Path {
		case "/api/v3/series/7":
			_ = json.NewEncoder(w).Encode(Series{ID: 7, Path: "/library/tv/Example Show", SeasonFolder: seasonFolder})
		case "/api/v3/config/naming":
			_ = json.NewEncoder(w).Encode(Naming{SeasonFolderFormat: format, SpecialsFolderFormat: "Specials"})
		default:
			t.Errorf("unexpected Sonarr call %s", r.URL.Path)
		}
	}))
}

func grab(t *testing.T, p *Placer, app, body string) (string, int) {
	t.Helper()
	var g grabPayload
	if err := json.Unmarshal([]byte(body), &g); err != nil {
		t.Fatal(err)
	}
	return p.onGrab(context.Background(), app, &g)
}

const radarrGrab = `{"eventType":"Grab","downloadClientType":"qBittorrent","downloadId":"ABC123",
 "movie":{"id":3,"folderPath":"/library/movies/Example Movie (2020)"}}`

func TestRadarrGrabPlacesThenStarts(t *testing.T) {
	fq := &fakeQbit{savePath: "/client-default", version: "2.11.2"}
	qs := fq.server(t)
	defer qs.Close()
	p := NewPlacer(NewQbit(qs.URL, "", ""), NewArr("radarr", "http://unused", "key"), nil)

	result, status := grab(t, p, "radarr", radarrGrab)
	if status != http.StatusOK || result != "placed" {
		t.Fatalf("got %q %d", result, status)
	}
	if fq.savePath != "/library/movies/Example Movie (2020)" {
		t.Fatalf("save path %q", fq.savePath)
	}
	if !fq.called("/api/v2/torrents/start") || fq.called("/api/v2/torrents/resume") {
		t.Fatalf("expected start (web API 2.11+), calls %v", fq.calls)
	}
}

func TestOlderWebAPIUsesResume(t *testing.T) {
	fq := &fakeQbit{version: "2.9.3"}
	qs := fq.server(t)
	defer qs.Close()
	p := NewPlacer(NewQbit(qs.URL, "", ""), NewArr("radarr", "http://unused", "key"), nil)
	if _, status := grab(t, p, "radarr", radarrGrab); status != http.StatusOK {
		t.Fatalf("status %d", status)
	}
	if !fq.called("/api/v2/torrents/resume") {
		t.Fatalf("expected resume, calls %v", fq.calls)
	}
}

func TestNotStartedWhenLocationDoesNotStick(t *testing.T) {
	fq := &fakeQbit{savePath: "/client-default", keepPath: true, version: "2.11.2"}
	qs := fq.server(t)
	defer qs.Close()
	p := NewPlacer(NewQbit(qs.URL, "", ""), NewArr("radarr", "http://unused", "key"), nil)
	p.moveWait, p.moveStep = 50*time.Millisecond, 10*time.Millisecond

	if _, status := grab(t, p, "radarr", radarrGrab); status != http.StatusBadGateway {
		t.Fatalf("status %d", status)
	}
	if fq.called("/api/v2/torrents/start") {
		t.Fatal("torrent was started although its save path did not change")
	}
}

func TestTestAndOtherEvents(t *testing.T) {
	fq := &fakeQbit{}
	qs := fq.server(t)
	defer qs.Close()
	p := NewPlacer(NewQbit(qs.URL, "", ""), NewArr("radarr", "http://unused", "key"), nil)

	for _, body := range []string{
		`{"eventType":"Test"}`,
		`{"eventType":"Download","downloadClientType":"qBittorrent","downloadId":"ABC123"}`,
		`{"eventType":"Grab","downloadClientType":"Transmission","downloadId":"ABC123"}`,
	} {
		if _, status := grab(t, p, "radarr", body); status != http.StatusOK {
			t.Fatalf("%s: status %d", body, status)
		}
	}
	if len(fq.calls) != 0 {
		t.Fatalf("qBittorrent was called: %v", fq.calls)
	}
}

func TestSonarrSeasonFolder(t *testing.T) {
	for _, tc := range []struct {
		seasonFolder bool
		format, want string
	}{
		{true, "Season {season}", "/library/tv/Example Show/Season 3"},
		{true, "Season {season:00}", "/library/tv/Example Show/Season 03"},
		{false, "Season {season}", "/library/tv/Example Show"},
	} {
		fq := &fakeQbit{version: "2.11.2"}
		qs := fq.server(t)
		ss := fakeSonarr(t, tc.seasonFolder, tc.format)
		p := NewPlacer(NewQbit(qs.URL, "", ""), nil, NewArr("sonarr", ss.URL, "key"))

		body := `{"eventType":"Grab","downloadClientType":"qBittorrent","downloadId":"ABC123",
		 "series":{"id":7,"path":"/library/tv/Example Show"},"episodes":[{"seasonNumber":3},{"seasonNumber":3}]}`
		if result, status := grab(t, p, "sonarr", body); status != http.StatusOK {
			t.Fatalf("%v: %q %d", tc, result, status)
		}
		if fq.savePath != tc.want {
			t.Fatalf("%v: save path %q", tc, fq.savePath)
		}
		qs.Close()
		ss.Close()
	}
}

func TestSonarrMultiSeasonLeftInPlaceAndStarted(t *testing.T) {
	fq := &fakeQbit{savePath: "/client-default", version: "2.11.2"}
	qs := fq.server(t)
	defer qs.Close()
	ss := fakeSonarr(t, true, "Season {season}")
	defer ss.Close()
	p := NewPlacer(NewQbit(qs.URL, "", ""), nil, NewArr("sonarr", ss.URL, "key"))

	body := `{"eventType":"Grab","downloadClientType":"qBittorrent","downloadId":"ABC123",
	 "series":{"id":7,"path":"/library/tv/Example Show"},"episodes":[{"seasonNumber":1},{"seasonNumber":2}]}`
	result, status := grab(t, p, "sonarr", body)
	if status != http.StatusOK || !strings.HasPrefix(result, "left in default folder") {
		t.Fatalf("got %q %d", result, status)
	}
	if fq.called("/api/v2/torrents/setLocation") || !fq.called("/api/v2/torrents/start") {
		t.Fatalf("calls %v", fq.calls)
	}
}

func TestSeasonFolderName(t *testing.T) {
	n := &Naming{SeasonFolderFormat: "Season {season:00}", SpecialsFolderFormat: "Specials"}
	if got, ok := seasonFolderName(n, 4); !ok || got != "Season 04" {
		t.Fatalf("got %q %t", got, ok)
	}
	if got, ok := seasonFolderName(n, 0); !ok || got != "Specials" {
		t.Fatalf("specials: got %q %t", got, ok)
	}
	n.SeasonFolderFormat = "{Series Title} Season {season}"
	if _, ok := seasonFolderName(n, 1); ok {
		t.Fatal("format with other tokens must not be rendered")
	}
}

func TestCompletionRefreshesRadarr(t *testing.T) {
	fq := &fakeQbit{}
	qs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fq.mu.Lock()
		fq.calls = append(fq.calls, r.URL.Path)
		fq.mu.Unlock()
		if r.URL.Query().Get("filter") != "completed" {
			t.Errorf("unexpected qBittorrent call %s", r.URL.String())
		}
		_ = json.NewEncoder(w).Encode([]Torrent{{Hash: "abc123", SavePath: "/library/movies/Example Movie (2020)", Progress: 1}})
	}))
	defer qs.Close()

	var mu sync.Mutex
	refreshed := 0
	rs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.URL.Path == "/api/v3/history":
			if r.URL.Query().Get("downloadId") != "ABC123" || r.URL.Query().Get("eventType") != "1" {
				_, _ = w.Write([]byte(`{"records":[]}`))
				return
			}
			_, _ = w.Write([]byte(`{"records":[{"movieId":3,"downloadId":"ABC123"}]}`))
		case r.URL.Path == "/api/v3/movie/3":
			if refreshed == 0 {
				_, _ = w.Write([]byte(`{"id":3,"path":"/library/movies/Example Movie (2020)","hasFile":false}`))
				return
			}
			_, _ = w.Write([]byte(`{"id":3,"path":"/library/movies/Example Movie (2020)","hasFile":true,
			 "movieFile":{"path":"/library/movies/Example Movie (2020)/example.mkv"}}`))
		case r.URL.Path == "/api/v3/command" && r.Method == http.MethodPost:
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["name"] != "RefreshMovie" {
				t.Errorf("command %v", body)
			}
			refreshed++
			_, _ = w.Write([]byte(`{"id":9,"status":"completed"}`))
		default:
			t.Errorf("unexpected Radarr call %s %s", r.Method, r.URL.Path)
		}
	}))
	defer rs.Close()

	p := NewPlacer(NewQbit(qs.URL, "", ""), NewArr("radarr", rs.URL, "key"), nil)
	p.checkCompleted(context.Background())
	p.checkCompleted(context.Background()) // second pass must not refresh again

	if refreshed != 1 {
		t.Fatalf("refresh count %d", refreshed)
	}
}

func TestVersionAtLeast(t *testing.T) {
	for v, want := range map[string]bool{"2.11.0": true, "2.11.2": true, "2.9.3": false, "3.0": true, "2.10.99": false} {
		if got := versionAtLeast(v, 2, 11, 0); got != want {
			t.Errorf("%s: got %t", v, got)
		}
	}
}

func TestUnder(t *testing.T) {
	if !under("/a/b/c.mkv", "/a/b") || !under("/a/b", "/a/b/") || under("/a/bc/x", "/a/b") {
		t.Fatal("under() wrong")
	}
}

func TestAPIKeyHeaderAndNoLogin(t *testing.T) {
	var mu sync.Mutex
	var paths []string
	qs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		if got := r.Header.Get("Authorization"); got != "Bearer test-key" {
			t.Errorf("%s: Authorization header %q", r.URL.Path, got)
		}
		if r.URL.Path == "/api/v2/app/webapiVersion" {
			_, _ = w.Write([]byte("2.11.2"))
		}
	}))
	defer qs.Close()

	q := NewQbit(qs.URL, "", "")
	q.apiKey = "test-key"
	if err := q.Start(context.Background(), "abc123"); err != nil {
		t.Fatal(err)
	}
	for _, p := range paths {
		if p == "/api/v2/auth/login" {
			t.Fatal("login was called although an API key is set")
		}
	}
}

// captureLog returns everything logged while fn runs.
func captureLog(t *testing.T, fn func()) string {
	t.Helper()
	var buf strings.Builder
	var mu sync.Mutex
	log.SetOutput(writerFunc(func(p []byte) (int, error) {
		mu.Lock()
		defer mu.Unlock()
		return buf.Write(p)
	}))
	defer log.SetOutput(os.Stderr)
	fn()
	mu.Lock()
	defer mu.Unlock()
	return buf.String()
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

func TestCheckAppsLogsOKAndFailed(t *testing.T) {
	qs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("2.11.2"))
	}))
	defer qs.Close()
	rs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"appName":"Radarr","version":"1.2.3"}`))
	}))
	defer rs.Close()
	ss := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer ss.Close()

	p := NewPlacer(NewQbit(qs.URL, "", ""), NewArr("radarr", rs.URL, "key"), NewArr("sonarr", ss.URL, "bad"))
	out := captureLog(t, func() { p.CheckApps(context.Background()) })
	for _, want := range []string{
		"check qbittorrent: OK, Web API 2.11.2",
		"check radarr: OK, Radarr 1.2.3",
		"check sonarr: FAILED",
		"sonarr: GET /api/v3/system/status -> HTTP 401",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("log lacks %q:\n%s", want, out)
		}
	}
}

func TestCompletionSummaryAndIgnoredDecision(t *testing.T) {
	qs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]Torrent{{Hash: "abc123", SavePath: "/elsewhere"}, {Hash: "def456", AmountLeft: 5}})
	}))
	defer qs.Close()
	rs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"records":[]}`))
	}))
	defer rs.Close()

	p := NewPlacer(NewQbit(qs.URL, "", ""), NewArr("radarr", rs.URL, "key"), nil)
	out := captureLog(t, func() {
		p.checkCompleted(context.Background())
		p.checkCompleted(context.Background())
	})
	for _, want := range []string{
		"completion check: 1 finished torrent(s), 1 new",
		"torrent abc123: finished, not grabbed by a configured app, ignored",
		"completion check: 1 finished torrent(s), 0 new",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("log lacks %q:\n%s", want, out)
		}
	}
}

func TestGrabReceivedLoggedOnlyForQbittorrent(t *testing.T) {
	fq := &fakeQbit{savePath: "/client-default", version: "2.11.2"}
	qs := fq.server(t)
	defer qs.Close()
	p := NewPlacer(NewQbit(qs.URL, "", ""), NewArr("radarr", "http://unused", "key"), nil)
	out := captureLog(t, func() {
		grab(t, p, "radarr", radarrGrab)
		grab(t, p, "radarr", `{"eventType":"Grab","downloadClientType":"Transmission","downloadId":"XYZ"}`)
		grab(t, p, "radarr", `{"eventType":"Download","downloadClientType":"qBittorrent","downloadId":"XYZ"}`)
	})
	if !strings.Contains(out, "radarr: grab received for torrent abc123") {
		t.Errorf("grab not logged:\n%s", out)
	}
	if strings.Contains(out, "xyz") || strings.Contains(out, "XYZ") {
		t.Errorf("ignored webhooks were logged:\n%s", out)
	}
}

func TestStartsAfterBackgroundMoveFinishes(t *testing.T) {
	fq := &fakeQbit{savePath: "/client-default", lag: 3, version: "2.11.2"}
	qs := fq.server(t)
	defer qs.Close()
	p := NewPlacer(NewQbit(qs.URL, "", ""), NewArr("radarr", "http://unused", "key"), nil)
	p.moveWait, p.moveStep = 2*time.Second, 10*time.Millisecond

	result, status := grab(t, p, "radarr", radarrGrab)
	if status != http.StatusOK || result != "placed" {
		t.Fatalf("got %q %d", result, status)
	}
	if !fq.called("/api/v2/torrents/start") {
		t.Fatalf("torrent not started, calls %v", fq.calls)
	}
}
