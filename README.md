# Locatarr

Locatarr makes torrents grabbed by Radarr and Sonarr download **straight into their library folder** in qBittorrent. The file is in the movie or season folder from the first byte, so a media server or a network share can see it while it is still downloading.

## Why

- Radarr and Sonarr never tell qBittorrent where to save a torrent. They send only a category, so every download lands in one shared download folder.
- They place the file in the library only when the download is complete (Completed Download Handling).

Locatarr sets the save location of each grabbed torrent to the folder Radarr or Sonarr chose for it, before the torrent starts. When the download is complete, it asks Radarr or Sonarr to rescan that folder, so the file is registered where it already is.

## How it works

**On grab** (Radarr or Sonarr webhook, event "On Grab"):

1. A `Test` event is answered and ignored. Other events and other download clients are ignored.
2. The destination is read:
   - Radarr: the movie folder (`movie.folderPath` in the webhook).
   - Sonarr: the series folder, plus the season folder built from Sonarr's season folder format when the series uses season folders.
3. qBittorrent `setLocation` points the torrent at the destination. qBittorrent creates the folder.
4. Locatarr waits until qBittorrent reports the destination as the save path (once per second, up to 60 seconds): qBittorrent moves a torrent in the background and reports the new path only when the move is done. If the path does not change in time, the torrent is **not started** and the error is logged.
5. The torrent is started.

A Sonarr release that covers more than one season, or a season folder format with tokens other than `{season}` / `{season:00}`, cannot be mapped to one folder. Such a torrent is started in qBittorrent's default folder and the reason is logged.

**On completion** (Locatarr checks qBittorrent every `POLL_INTERVAL`):

1. For each completed torrent not handled yet, Radarr and Sonarr history are searched for the grab with that torrent hash.
2. If the torrent's save path is the movie folder (or inside the series folder), Locatarr sends `RefreshMovie` or `RefreshSeries` and waits for it to finish.
3. It logs whether the file is now registered.

Locatarr stores nothing on disk. After a restart, it checks each completed torrent once more.

## Requirements

- qBittorrent with the Web API (4.x or 5.x). Locatarr uses `start` on Web API 2.11.0 and later, and `resume` before.
- Radarr and/or Sonarr with the v3 API.
- **The same paths in every container.** The folder Radarr or Sonarr reports must be the same path inside qBittorrent. Locatarr has no path mapping.

## Required settings

| Where | Setting | Value | Why |
|---|---|---|---|
| Radarr / Sonarr, download client qBittorrent | Initial State | **Stopped** | No data is written before the save location is set. |
| Radarr / Sonarr, Settings, Download Clients | Completed Download Handling | **Off** | With the file already in its final folder, the normal import fails or removes the file. |
| Radarr / Sonarr, Settings, Connect | Webhook | Event **On Grab** only, URL `http://<locatarr host>:8282/radarr` or `/sonarr`, method POST | The grab event carries the torrent hash and the destination folder. |
| Radarr / Sonarr, Settings, Media Management | Rescan Folder after Refresh | **Always** | The completion refresh must scan the folder. |
| qBittorrent, Options, Downloads | Keep incomplete torrents in | **Off** | Otherwise qBittorrent moves the files only at completion. |
| Radarr / Sonarr, download client qBittorrent | Sequential Order | On, for playback while downloading | qBittorrent then fetches pieces roughly in order. |
| Radarr / Sonarr, download client qBittorrent | First and Last First | Your choice | MP4 files usually keep their index at the end of the file. |

## Configuration

All settings are environment variables. Each secret can also be read from a file: set `NAME_FILE` instead of `NAME`.

| Variable | Required | Default | Meaning |
|---|---|---|---|
| `QBIT_URL` | yes | | qBittorrent Web UI address, for example `http://qbittorrent:8080` |
| `QBIT_USERNAME` | no | | qBittorrent user. Leave empty when qBittorrent bypasses authentication for Locatarr's network. |
| `QBIT_PASSWORD` | no | | qBittorrent password (or `QBIT_PASSWORD_FILE`) |
| `QBIT_API_KEY` | no | | qBittorrent Web UI API key (or `QBIT_API_KEY_FILE`), qBittorrent 5.2.0 or later. Sent as `Authorization: Bearer`. Use it instead of username and password. |
| `RADARR_URL` | with Radarr | | For example `http://radarr:7878` |
| `RADARR_API_KEY` | with Radarr | | Radarr API key (or `RADARR_API_KEY_FILE`) |
| `SONARR_URL` | with Sonarr | | For example `http://sonarr:8989` |
| `SONARR_API_KEY` | with Sonarr | | Sonarr API key (or `SONARR_API_KEY_FILE`) |
| `POLL_INTERVAL` | no | `60s` | How often completed torrents are checked |
| `LOCATARR_LISTEN` | no | `:8282` | Listen address of the webhook server |

At least one of Radarr or Sonarr must be configured.

## Run

Images are published to `ghcr.io/odyodyodys/locatarr` for `linux/amd64` and `linux/arm64`. Each release has a version tag (for example `0.1.0`) and moves `latest`.

```sh
docker run -d --name locatarr \
  -e QBIT_URL=http://qbittorrent:8080 \
  -e QBIT_USERNAME=admin -e QBIT_PASSWORD_FILE=/run/secrets/qbit_password \
  -e RADARR_URL=http://radarr:7878 -e RADARR_API_KEY_FILE=/run/secrets/radarr_api_key \
  -e SONARR_URL=http://sonarr:8989 -e SONARR_API_KEY_FILE=/run/secrets/sonarr_api_key \
  ghcr.io/odyodyodys/locatarr:latest
```

Run it on the same container network as qBittorrent, Radarr and Sonarr. It does not need any media volume. The container runs as a non-root user (UID 65532), so secret files must be readable by it.

Build it yourself: `docker build -t locatarr .`, or `go build` and run the binary with the same variables.

## Releases

Pushing a tag `vX.Y.Z` builds and publishes the image (`.github/workflows/release.yml`).

## Endpoints

| Method and path | Use |
|---|---|
| `POST /radarr` | Radarr webhook |
| `POST /sonarr` | Sonarr webhook |
| `GET /health` | Health check |

## Logs

| When | Line |
|---|---|
| Start | `locatarr <version> listening on ...`, then one check line per app: `check qbittorrent: OK, Web API 2.11.2`, `check radarr: OK, Radarr <version>`, or `check <app>: FAILED: <reason>`. The check only reports, it never stops Locatarr. |
| Every request | `<app>: <method> <path>`. A failed request adds `-> HTTP <code> (<time>)` or `-> failed after <time>: <error>`. |
| Grab webhook for qBittorrent | `<app>: grab received for torrent <hash>`, then the placement result. Other events and other clients are not logged. |
| Each completion check | `completion check: <n> finished torrent(s), <m> new` |
| Each new finished torrent | Whether it was refreshed in Radarr or Sonarr, or why it was ignored |

## Security

- The webhook endpoints have **no authentication**. Anyone who can reach them can move a torrent known to qBittorrent into a folder taken from the request. Keep Locatarr on an internal network and do not publish its port.
- API keys and passwords are sent only as request headers or the qBittorrent login form. They are never logged. Logs show the method and path of each request.

## Consequences

Know these before you use it:

- This setup goes against the Radarr and Sonarr guidance, which says not to download into a root folder. Locatarr keeps the client's download folder outside the library, so their "download client places downloads in the root folder" health check does not fire, but the files are written inside the library.
- With Completed Download Handling off, Radarr and Sonarr no longer rename, move or hardlink the file at completion, and they no longer remove finished torrents.
- Seeding ends by qBittorrent's own share limits. **Never use "Remove torrent and its files"**: the torrent's files are the library files.
- The torrent's own top folder and extra files (sample, nfo, text) are written inside the movie or season folder.
- Deleting a movie or series in Radarr or Sonarr deletes its folder, including the files of a torrent that is still seeding.
- If the destination already holds a file with the same name, qBittorrent keeps it and keeps downloading into it.
- Playback while downloading depends on the player and the file. Parts that are not downloaded yet read as zeros, and sequential mode is not strictly in order.

## Verification checklist

| # | Test | Pass when |
|---|---|---|
| 1 | Save the webhook in Radarr and Sonarr ("Test") | Locatarr logs the test and changes nothing. |
| 2 | Grab a movie (`.torrent` link) | The torrent is added stopped, its save path becomes the movie folder, then it starts. Nothing is written to the default folder. |
| 3 | Grab a movie (magnet link) | As test 2. Files appear once the torrent's file list is known. |
| 4 | Grab a series season | The save path is the season folder in Sonarr's format. |
| 5 | Stop Locatarr, then grab | The torrent stays stopped and nothing is written. |
| 6 | Play at about 10% downloaded, in each player you use | Playback starts and continues while the download stays ahead. |
| 7 | Let the download finish | Radarr or Sonarr shows the file at its path. No import error. Nothing deleted. |
| 8 | Let seeding end | The file stays in the library. |
| 9 | Restart qBittorrent during a download | The torrent keeps its new save path. |
| 10 | Add a torrent by hand, without a category | Locatarr does nothing with it. |
| 11 | Radarr and Sonarr System, Status | No "download client places downloads in the root folder" warning. |
| 12 | Read Locatarr's logs | No API key or password appears. |

## Development

```sh
go vet ./...
go test ./...
```

## License

MIT
