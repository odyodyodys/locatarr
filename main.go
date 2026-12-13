// Command locatarr makes torrents grabbed by Radarr and Sonarr download
// straight into their library folder in qBittorrent.
package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

var version = "dev"

func main() {
	log.SetFlags(log.LstdFlags | log.LUTC)

	cfg, err := loadConfig()
	if err != nil {
		log.Fatalf("configuration: %v", err)
	}

	var radarr, sonarr *Arr
	if cfg.RadarrURL != "" {
		radarr = NewArr("radarr", cfg.RadarrURL, cfg.RadarrAPIKey)
	}
	if cfg.SonarrURL != "" {
		sonarr = NewArr("sonarr", cfg.SonarrURL, cfg.SonarrAPIKey)
	}
	q := NewQbit(cfg.QbitURL, cfg.QbitUsername, cfg.QbitPassword)
	q.apiKey = cfg.QbitAPIKey
	p := NewPlacer(q, radarr, sonarr)

	mux := http.NewServeMux()
	p.Routes(mux)
	srv := &http.Server{Addr: cfg.Listen, Handler: mux, ReadHeaderTimeout: 10 * time.Second}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go func() {
		p.CheckApps(ctx)
		p.Run(ctx, cfg.PollInterval)
	}()
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
	}()

	log.Printf("locatarr %s listening on %s (radarr: %t, sonarr: %t, poll: %s)",
		version, cfg.Listen, radarr != nil, sonarr != nil, cfg.PollInterval)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatalf("server: %v", err)
	}
}
