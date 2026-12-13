package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"
)

// Placer receives the Radarr and Sonarr "On Grab" webhooks, points each new
// torrent at its library folder before it starts, and makes the app register
// the file in place when the download is complete.
type Placer struct {
	qbit   *Qbit
	radarr *Arr // nil when not configured
	sonarr *Arr // nil when not configured

	mu   sync.Mutex
	done map[string]bool // completed torrents already handled in this run

	// How long to wait for qBittorrent to finish moving a torrent after
	// setLocation, and how often to ask.
	moveWait time.Duration
	moveStep time.Duration
}

func NewPlacer(q *Qbit, radarr, sonarr *Arr) *Placer {
	return &Placer{qbit: q, radarr: radarr, sonarr: sonarr, done: map[string]bool{},
		moveWait: 60 * time.Second, moveStep: time.Second}
}

// grabPayload holds the fields of the Radarr and Sonarr webhook this tool uses.
type grabPayload struct {
	EventType          string `json:"eventType"`
	DownloadClientType string `json:"downloadClientType"`
	DownloadID         string `json:"downloadId"`
	Movie              *struct {
		ID         int    `json:"id"`
		FolderPath string `json:"folderPath"`
	} `json:"movie"`
	Series *struct {
		ID   int    `json:"id"`
		Path string `json:"path"`
	} `json:"series"`
	Episodes []struct {
		SeasonNumber int `json:"seasonNumber"`
	} `json:"episodes"`
}

func (p *Placer) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("POST /radarr", p.handle("radarr"))
	mux.HandleFunc("POST /sonarr", p.handle("sonarr"))
}

func (p *Placer) handle(app string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if (app == "radarr" && p.radarr == nil) || (app == "sonarr" && p.sonarr == nil) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": app + " is not configured"})
			return
		}
		var g grabPayload
		if err := json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(&g); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
			return
		}
		// A dropped webhook connection must not stop a placement halfway.
		result, status := p.onGrab(context.WithoutCancel(r.Context()), app, &g)
		writeJSON(w, status, map[string]string{"result": result})
	}
}

func (p *Placer) onGrab(ctx context.Context, app string, g *grabPayload) (string, int) {
	switch {
	case g.EventType == "Test":
		log.Printf("%s: test event received", app)
		return "test ok", http.StatusOK
	case g.EventType != "Grab":
		return "ignored: event " + g.EventType, http.StatusOK
	case !strings.EqualFold(g.DownloadClientType, "qBittorrent"):
		return "ignored: not qBittorrent", http.StatusOK
	case g.DownloadID == "":
		log.Printf("%s: grab webhook without downloadId, ignored", app)
		return "missing downloadId", http.StatusBadRequest
	}
	hash := strings.ToLower(g.DownloadID)
	log.Printf("%s: grab received for torrent %s", app, hash)

	dest, err := p.destination(ctx, app, g)
	if err != nil {
		var skip *skipError
		if errors.As(err, &skip) {
			// The folder cannot be determined. Leave the torrent in qBittorrent's
			// default folder and start it, so nothing waits forever.
			log.Printf("%s: torrent %s left in default folder: %s", app, hash, skip.reason)
			if err := p.qbit.Start(ctx, hash); err != nil {
				log.Printf("%s: torrent %s start failed: %v", app, hash, err)
				return "start failed", http.StatusBadGateway
			}
			return "left in default folder: " + skip.reason, http.StatusOK
		}
		log.Printf("%s: torrent %s: %v", app, hash, err)
		return "error: " + err.Error(), http.StatusBadGateway
	}

	if err := p.qbit.SetLocation(ctx, hash, dest); err != nil {
		log.Printf("%s: torrent %s set location failed, torrent not started: %v", app, hash, err)
		return "set location failed", http.StatusBadGateway
	}
	if err := p.waitForSavePath(ctx, app, hash, dest); err != nil {
		log.Printf("%s: torrent %s %v, torrent not started", app, hash, err)
		return "save path not confirmed", http.StatusBadGateway
	}
	if err := p.qbit.Start(ctx, hash); err != nil {
		log.Printf("%s: torrent %s start failed: %v", app, hash, err)
		return "start failed", http.StatusBadGateway
	}
	log.Printf("%s: torrent %s placed in %q and started", app, hash, dest)
	return "placed", http.StatusOK
}

type skipError struct{ reason string }

func (e *skipError) Error() string { return e.reason }

func (p *Placer) destination(ctx context.Context, app string, g *grabPayload) (string, error) {
	if app == "radarr" {
		if g.Movie == nil || g.Movie.FolderPath == "" {
			return "", errors.New("payload has no movie.folderPath")
		}
		return g.Movie.FolderPath, nil
	}

	if g.Series == nil || g.Series.Path == "" || g.Series.ID == 0 {
		return "", errors.New("payload has no series.id or series.path")
	}
	seasons := map[int]bool{}
	for _, e := range g.Episodes {
		seasons[e.SeasonNumber] = true
	}
	if len(seasons) != 1 {
		return "", &skipError{fmt.Sprintf("release covers %d seasons", len(seasons))}
	}
	var season int
	for s := range seasons {
		season = s
	}

	series, err := p.sonarr.Series(ctx, g.Series.ID)
	if err != nil {
		return "", err
	}
	if !series.SeasonFolder {
		return g.Series.Path, nil
	}
	naming, err := p.sonarr.Naming(ctx)
	if err != nil {
		return "", err
	}
	name, ok := seasonFolderName(naming, season)
	if !ok {
		return "", &skipError{"season folder format uses tokens other than {season}"}
	}
	return strings.TrimRight(g.Series.Path, "/") + "/" + name, nil
}

// Run checks qBittorrent for completed torrents every interval until ctx ends.
func (p *Placer) Run(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		p.checkCompleted(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (p *Placer) checkCompleted(ctx context.Context) {
	list, err := p.qbit.Completed(ctx)
	if err != nil {
		log.Printf("completion check: %v", err)
		return
	}
	var fresh []Torrent
	finishedCount := 0
	for _, t := range list {
		if t.AmountLeft != 0 {
			continue
		}
		finishedCount++
		p.mu.Lock()
		seen := p.done[strings.ToLower(t.Hash)]
		p.mu.Unlock()
		if !seen {
			fresh = append(fresh, t)
		}
	}
	log.Printf("completion check: %d finished torrent(s), %d new", finishedCount, len(fresh))

	for _, t := range fresh {
		hash := strings.ToLower(t.Hash)
		finished, err := p.onCompleted(ctx, hash, t.SavePath)
		if err != nil {
			log.Printf("torrent %s completion: %v (will retry)", hash, err)
			continue
		}
		if finished {
			p.mu.Lock()
			p.done[hash] = true
			p.mu.Unlock()
		}
	}
}

// onCompleted returns true when the torrent needs no further work in this run.
func (p *Placer) onCompleted(ctx context.Context, hash, savePath string) (bool, error) {
	if p.radarr != nil {
		id, err := p.radarr.GrabbedItem(ctx, hash)
		if err != nil {
			return false, err
		}
		if id > 0 {
			return true, p.registerMovie(ctx, hash, id, savePath)
		}
	}
	if p.sonarr != nil {
		id, err := p.sonarr.GrabbedItem(ctx, hash)
		if err != nil {
			return false, err
		}
		if id > 0 {
			return true, p.registerSeries(ctx, hash, id, savePath)
		}
	}
	log.Printf("torrent %s: finished, not grabbed by a configured app, ignored", hash)
	return true, nil
}

// CheckApps logs whether each configured app answers with the given settings.
// It only reports, it never stops Locatarr.
func (p *Placer) CheckApps(ctx context.Context) {
	if v, err := p.qbit.webAPIVersion(ctx); err != nil {
		log.Printf("check qbittorrent: FAILED: %v", err)
	} else {
		log.Printf("check qbittorrent: OK, Web API %s", v)
	}
	for _, a := range []*Arr{p.radarr, p.sonarr} {
		if a == nil {
			continue
		}
		if s, err := a.Status(ctx); err != nil {
			log.Printf("check %s: FAILED: %v", a.name, err)
		} else {
			log.Printf("check %s: OK, %s %s", a.name, s.AppName, s.Version)
		}
	}
}

func (p *Placer) registerMovie(ctx context.Context, hash string, id int, savePath string) error {
	m, err := p.radarr.Movie(ctx, id)
	if err != nil {
		return err
	}
	if !samePath(m.Path, savePath) {
		log.Printf("radarr: torrent %s finished, grabbed for movie %d, but saved in %q, not the movie folder %q, ignored", hash, id, savePath, m.Path)
		return nil
	}
	log.Printf("radarr: torrent %s finished in the movie folder, refreshing movie %d", hash, id)
	status, err := p.radarr.RunCommand(ctx, map[string]any{"name": "RefreshMovie", "movieIds": []int{id}}, 10*time.Minute)
	if err != nil {
		return err
	}
	m, err = p.radarr.Movie(ctx, id)
	if err != nil {
		return err
	}
	if status == "completed" && m.HasFile && m.MovieFile != nil && under(m.MovieFile.Path, savePath) {
		log.Printf("radarr: torrent %s registered as %q", hash, m.MovieFile.Path)
	} else {
		log.Printf("radarr: torrent %s refresh %s, file not registered yet", hash, status)
	}
	return nil
}

func (p *Placer) registerSeries(ctx context.Context, hash string, id int, savePath string) error {
	s, err := p.sonarr.Series(ctx, id)
	if err != nil {
		return err
	}
	if !under(savePath, s.Path) {
		log.Printf("sonarr: torrent %s finished, grabbed for series %d, but saved in %q, outside the series folder %q, ignored", hash, id, savePath, s.Path)
		return nil
	}
	log.Printf("sonarr: torrent %s finished in the series folder, refreshing series %d", hash, id)
	status, err := p.sonarr.RunCommand(ctx, map[string]any{"name": "RefreshSeries", "seriesIds": []int{id}}, 10*time.Minute)
	if err != nil {
		return err
	}
	files, err := p.sonarr.EpisodeFiles(ctx, id)
	if err != nil {
		return err
	}
	n := 0
	for _, f := range files {
		if under(f.Path, savePath) {
			n++
		}
	}
	log.Printf("sonarr: torrent %s refresh %s, %d episode file(s) registered under %q", hash, status, n, savePath)
	return nil
}

func clean(p string) string { return path.Clean(strings.ReplaceAll(p, "\\", "/")) }

func samePath(a, b string) bool { return clean(a) == clean(b) }

// under reports whether p is dir or inside dir.
func under(p, dir string) bool {
	p, dir = clean(p), clean(dir)
	return p == dir || strings.HasPrefix(p, strings.TrimRight(dir, "/")+"/")
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// waitForSavePath asks qBittorrent until it reports dest as the torrent's save
// path. qBittorrent moves a torrent that has metadata in a background job and
// reports the new save path only when that job has finished.
func (p *Placer) waitForSavePath(ctx context.Context, app, hash, dest string) error {
	start := time.Now()
	deadline := start.Add(p.moveWait)
	for {
		t, err := p.qbit.Torrent(ctx, hash)
		if err != nil {
			return fmt.Errorf("read back failed: %w", err)
		}
		if samePath(t.SavePath, dest) {
			if waited := since(start); waited >= p.moveStep {
				log.Printf("%s: torrent %s save path confirmed after %s", app, hash, waited)
			}
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("save path is still %q after %s, expected %q", t.SavePath, p.moveWait, dest)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(p.moveStep):
		}
	}
}
