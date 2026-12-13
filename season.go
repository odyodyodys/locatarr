package main

import (
	"fmt"
	"regexp"
	"strings"
)

// seasonToken matches Sonarr's season number token: {season} or {season:00}.
var seasonToken = regexp.MustCompile(`(?i)\{season(?::(0+))?\}`)

// seasonFolderName renders Sonarr's season (or specials) folder format for one
// season. It supports the season number token only. A format with any other
// token returns ok=false, so the caller leaves the torrent where it is.
func seasonFolderName(n *Naming, season int) (string, bool) {
	format := n.SeasonFolderFormat
	if season == 0 {
		format = n.SpecialsFolderFormat
	}
	if strings.TrimSpace(format) == "" {
		return "", false
	}
	name := seasonToken.ReplaceAllStringFunc(format, func(tok string) string {
		pad := seasonToken.FindStringSubmatch(tok)[1]
		return fmt.Sprintf("%0*d", len(pad), season)
	})
	if strings.ContainsAny(name, "{}/\\") {
		return "", false
	}
	return name, true
}
