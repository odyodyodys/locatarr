package main

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
)

// Config holds the runtime settings. Every value comes from the environment.
// Secrets can also be read from a file named by the same variable plus "_FILE".
type Config struct {
	Listen       string
	PollInterval time.Duration

	QbitURL      string
	QbitUsername string
	QbitPassword string
	QbitAPIKey   string

	RadarrURL    string
	RadarrAPIKey string

	SonarrURL    string
	SonarrAPIKey string
}

func loadConfig() (Config, error) {
	c := Config{
		Listen:       envOr("LOCATARR_LISTEN", ":8282"),
		QbitURL:      strings.TrimRight(os.Getenv("QBIT_URL"), "/"),
		QbitUsername: os.Getenv("QBIT_USERNAME"),
		RadarrURL:    strings.TrimRight(os.Getenv("RADARR_URL"), "/"),
		SonarrURL:    strings.TrimRight(os.Getenv("SONARR_URL"), "/"),
	}

	var err error
	if c.QbitPassword, err = secret("QBIT_PASSWORD"); err != nil {
		return c, err
	}
	if c.QbitAPIKey, err = secret("QBIT_API_KEY"); err != nil {
		return c, err
	}
	if c.QbitAPIKey != "" && (c.QbitUsername != "" || c.QbitPassword != "") {
		return c, errors.New("set QBIT_API_KEY or QBIT_USERNAME and QBIT_PASSWORD, not both")
	}
	if c.RadarrAPIKey, err = secret("RADARR_API_KEY"); err != nil {
		return c, err
	}
	if c.SonarrAPIKey, err = secret("SONARR_API_KEY"); err != nil {
		return c, err
	}

	c.PollInterval, err = time.ParseDuration(envOr("POLL_INTERVAL", "60s"))
	if err != nil || c.PollInterval < time.Second {
		return c, fmt.Errorf("POLL_INTERVAL must be a duration of at least 1s, for example 60s")
	}

	if c.QbitURL == "" {
		return c, errors.New("QBIT_URL is required")
	}
	if (c.RadarrURL == "") != (c.RadarrAPIKey == "") {
		return c, errors.New("RADARR_URL and RADARR_API_KEY must be set together")
	}
	if (c.SonarrURL == "") != (c.SonarrAPIKey == "") {
		return c, errors.New("SONARR_URL and SONARR_API_KEY must be set together")
	}
	if c.RadarrURL == "" && c.SonarrURL == "" {
		return c, errors.New("set RADARR_URL and RADARR_API_KEY, or SONARR_URL and SONARR_API_KEY, or both")
	}
	return c, nil
}

func envOr(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

// secret returns NAME, or the trimmed content of the file named by NAME_FILE.
func secret(name string) (string, error) {
	v := os.Getenv(name)
	f := os.Getenv(name + "_FILE")
	if v != "" && f != "" {
		return "", fmt.Errorf("set %s or %s_FILE, not both", name, name)
	}
	if f == "" {
		return v, nil
	}
	b, err := os.ReadFile(f)
	if err != nil {
		return "", fmt.Errorf("cannot read %s_FILE: %w", name, err)
	}
	return strings.TrimSpace(string(b)), nil
}
