# Locatarr

Radarr and Sonarr download a movie or an episode into a separate downloads folder. They put it into your library only when the download is complete. Until then your media player cannot see the file.

Locatarr makes qBittorrent save each download straight into the folder of that movie or season. The file is in your library from the first minute and can be played while it is still downloading.

## How it works

1. Radarr or Sonarr picks a download and hands it to qBittorrent. At the same moment it sends Locatarr a short message with the download's ID and the folder of the movie or series. (Radarr and Sonarr call this message a *webhook*.)
2. Locatarr tells qBittorrent to save that download in that folder, waits until qBittorrent confirms the new folder, and starts the download.
3. When the download is complete, Locatarr asks Radarr or Sonarr to look into the folder again, so they register the file.

## What you need

| | |
|---|---|
| qBittorrent | Tested with 5.2.0 |
| Radarr | Tested with 7.0.3 |
| Sonarr | Version 4 |
| Locatarr | A Docker image for `linux/amd64` and `linux/arm64`, or the program built from this repository |

Radarr, Sonarr and qBittorrent must see your media under **the same path**. If Radarr knows a movie folder as `/media/movies/Example (2020)`, qBittorrent must be able to write to exactly `/media/movies/Example (2020)`. With Docker this means: mount the same host folder at the same path in all three containers.

## Settings

Locatarr reads its settings from environment variables: `NAME=value` pairs given to the program when it starts.

| Variable | Required | Default | Meaning |
|---|---|---|---|
| `QBIT_URL` | yes | | Address of qBittorrent's web interface, for example `http://qbittorrent:8080` |
| `QBIT_API_KEY` | one of the two logins | | qBittorrent API key (a long password for programs). Needs qBittorrent 5.2.0 or later. |
| `QBIT_USERNAME`, `QBIT_PASSWORD` | one of the two logins | | qBittorrent web interface user and password |
| `RADARR_URL` | to use Radarr | | Address of Radarr, for example `http://radarr:7878` |
| `RADARR_API_KEY` | to use Radarr | | Radarr API key |
| `SONARR_URL` | to use Sonarr | | Address of Sonarr, for example `http://sonarr:8989` |
| `SONARR_API_KEY` | to use Sonarr | | Sonarr API key |
| `POLL_INTERVAL` | no | `60s` | How often Locatarr asks qBittorrent for finished downloads |
| `LOCATARR_LISTEN` | no | `:8282` | Port on which Locatarr receives the messages from Radarr and Sonarr |

Set Radarr, Sonarr, or both. Each password or key can also come from a file: use `QBIT_API_KEY_FILE`, `QBIT_PASSWORD_FILE`, `RADARR_API_KEY_FILE` or `SONARR_API_KEY_FILE` with the path of a file that holds only the value.

Where to find the keys:

| Key | Where |
|---|---|
| Radarr, Sonarr | Settings, General, Security, **API Key** |
| qBittorrent | Options, Web UI, **API Key**, Generate API key |

## Run with Docker

```sh
docker run -d --name locatarr --network <network of your other containers> \
  -e QBIT_URL=http://qbittorrent:8080 \
  -e QBIT_API_KEY=<qBittorrent API key> \
  -e RADARR_URL=http://radarr:7878 \
  -e RADARR_API_KEY=<Radarr API key> \
  -e SONARR_URL=http://sonarr:8989 \
  -e SONARR_API_KEY=<Sonarr API key> \
  ghcr.io/odyodyodys/locatarr:latest
```

## Run with Docker Compose

Add this service to the Compose file that holds qBittorrent, Radarr and Sonarr, so all four share one network:

```yaml
  locatarr:
    image: ghcr.io/odyodyodys/locatarr:latest
    container_name: locatarr
    restart: unless-stopped
    environment:
      - QBIT_URL=http://qbittorrent:8080
      - QBIT_API_KEY=<qBittorrent API key>
      - RADARR_URL=http://radarr:7878
      - RADARR_API_KEY=<Radarr API key>
      - SONARR_URL=http://sonarr:8989
      - SONARR_API_KEY=<Sonarr API key>
```

Locatarr needs no folders and no published port. Do not publish port 8282 outside that network: it has no password, and anyone who can reach it can move your downloads.

Images have a version tag (for example `0.3.1`) and `latest`.

## Run without Docker

You need Go 1.24 or later.

```sh
git clone https://github.com/odyodyodys/locatarr.git
cd locatarr
go build -o locatarr .

QBIT_URL=http://localhost:8080 QBIT_API_KEY=<key> \
RADARR_URL=http://localhost:7878 RADARR_API_KEY=<key> \
./locatarr
```

## Getting started

### 1. Start Locatarr

Start it in one of the three ways above and read its log (`docker logs locatarr`). You should see:

```
locatarr <version> listening on :8282 (radarr: true, sonarr: true, poll: 1m0s)
check qbittorrent: OK, Web API <version>
check radarr: OK, Radarr <version>
check sonarr: OK, Sonarr <version>
```

A line `check <app>: FAILED: <reason>` names the address or key that is wrong. If all your containers start together, the first check can fail because the other apps are not ready yet. The next lines, one minute later, then show no error.

### 2. qBittorrent

| Where | Setting | Value | Why |
|---|---|---|---|
| Options, Downloads, Saving Management | **Keep incomplete torrents in** | Unticked (the default) | When ticked, qBittorrent keeps the file in another folder until it is complete. |
| Options, BitTorrent, Seeding Limits | Action after **then** | **Stop torrent** or **Remove torrent** | **Never choose "Remove torrent and its files".** The files of the download are now your library files, and that choice deletes them. |

Seeding limits are qBittorrent's rules for how long it keeps sharing a finished download and what it does afterwards.

### 3. Radarr

Do these in this order.

**a. Send new downloads to Locatarr.** Settings, Connect, **+**, **Webhook**:

| Field | Value |
|---|---|
| Name | `Locatarr` |
| Notification Triggers | Tick only **On Grab** |
| Webhook URL | `http://locatarr:8282/radarr` |
| Method | `POST` |

Click **Test**. Locatarr's log shows `radarr: test event received`. Click **Save**.

**b. Switch off Radarr's own import.** Settings, Download Clients, switch on **Show Advanced** at the top, section **Completed Download Handling**, untick **Enable**, Save.

Radarr's import expects the file in a downloads folder. **If it stays on, Radarr can delete the file that is already in the movie folder.** Because the import is off, Radarr no longer removes finished downloads from qBittorrent. The seeding limit from step 2 does that.

**c. Let Locatarr start each download.** Settings, Download Clients, click your qBittorrent entry:

| Field | Value | Why |
|---|---|---|
| Initial State | **Stopped** | Nothing is written before Locatarr has set the folder. Locatarr starts the download right after. |
| Sequential Order | Ticked | The file is downloaded from its beginning to its end, so the start is playable first. |
| First and Last First | Ticked | MP4 files keep the data a player needs at the end of the file. |

**d. Check one default.** Settings, Media Management, with **Show Advanced** on, section **File Management**: **Rescan Movie Folder after Refresh** must be **Always**.

### 4. Sonarr

The same four steps, with two differences: the Webhook URL is `http://locatarr:8282/sonarr`, and the setting in step d is called **Rescan Series Folder after Refresh**.

Locatarr saves an episode or a season in the season folder that Sonarr uses for that series, for example `Example Show/Season 2`.

### 5. Try it

Add a movie in Radarr and let it search. Locatarr's log shows:

```
radarr: grab received for torrent <id>
radarr: torrent <id> placed in "/media/movies/Example (2020)" and started
```

qBittorrent now shows the download with that folder as its save path, and the file appears in the movie folder at once. When the download is complete:

```
radarr: torrent <id> finished in the movie folder, refreshing movie <number>
radarr: torrent <id> registered as "/media/movies/Example (2020)/<file>"
```

Radarr now shows the movie as downloaded.

## Log lines when something is wrong

| Line | Meaning |
|---|---|
| `<app>: <request> -> HTTP 401` | The API key for that app is wrong. |
| `... no such host` or `connection refused` | The address for that app is wrong, or the app is not running. |
| No `grab received` line after a new download | Radarr or Sonarr did not send the message. Check the Webhook from step 3a. |
| `save path is still "<x>" after 1m0s, expected "<y>", torrent not started` | qBittorrent did not move the download within one minute. The download stays stopped. Check that qBittorrent can write to `<y>`. |
| `left in default folder: <reason>` | Sonarr only. The download covers several seasons, or the season folder name uses more than the season number. It is started in qBittorrent's default folder. |

## License

MIT
