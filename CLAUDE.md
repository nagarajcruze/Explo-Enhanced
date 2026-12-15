# CLAUDE.md

Guide for working on **Explo-Enhanced**, a fork of [LumePart/Explo](https://github.com/LumePart/Explo). Explo is written in Go, with Python helpers that use ytmusicapi. The fork imports public YouTube Music playlists into a self-hosted library (Navidrome) and downloads only the songs that are missing. It is tuned for Indian film songs. What's done is listed in [README.md](README.md#changes-in-this-fork), and what's next in [ROADMAP.md](ROADMAP.md).

## ⚠️ Read first: what the tests are based on

**The real-world testing is almost all Tamil film music.** The owner's library is mostly Tamil, with some Telugu, Hindi, Malayalam and English. Every rule about titles was designed, tuned and checked by hand against:

- **Public Youtube playlists:** about 430 tracks in 5 YouTube Music playlists (Top Weekly Videos Tamil, Top Weekly Videos Hindi, Top 100 Music Videos India, 10s Tollywood Dance Hits, Bollywood Fire).
- **Real Tamil title patterns.** For example:
  - `Song | Film | Actors | Composer`;
  - Tamil script mixed with English letters: `தூது வளை அரச்சு-Thoothu Valai`;
  - the same word spelled differently in English letters: Andangkaka/Andangakka, Alagaro/Azhagaro, Thoothu/Thuthu;
  - `(From "Film")` singles;
  - dubbed versions that share a title, such as Tamil vs Telugu.

**Other languages were tested, but only offline.** A set of 1,277 chart videos from 30 countries (K-pop, J-pop, Latin, Arabic, African, …) is replayed against search results recorded once. That data was used to find wrong matches and to make sure nothing breaks. **It has never been checked against a real non-Tamil user library.**

If you change a rule for another language, treat it as unproven for that language. If you change a rule that affects Tamil titles, re-check the Tamil cases in the tests.

## Main principle: accuracy over coverage

The owner prefers "very accurate, even if it finds less". Every matching change follows these rules:

- **A track with no confident match keeps its own video audio. It must never become a different song.**
- **A wrong "you already have this" is worse than a duplicate download.** It leaves the right song missing from the playlist and puts another song in its place. A duplicate only wastes some disk space.
- **Rules that only reject a match are safe.** Rules that change the search query or the order of results are risky. For example, removing a date from a query once turned _Daddy Mummy_ (Villu, Tamil) into its Hindi remake.
- **The owner's choices:**
  - covers stay covers;
  - remix, live and instrumental videos keep their own audio;
  - fan edits (8D, slowed, sped up, nightcore, bass boosted) keep their own audio too. They are never swapped for the official song, and the edit stays in the saved name (`Thuli Thuli (Slowed Reverb)`) so the file never looks like the official song;
  - trailers, teasers and rehearsals are skipped;
  - mashups, jukeboxes and full albums are kept;
  - songs with no album stay "[Unknown Album]" with no cover art, and no album is guessed for them so that it can be easily identified and fixed with correct album.

## How a YouTube Music import flows

1. **Import (web UI):** [`youtube_music.go`](src/web/backend/playlist/youtube_music.go) runs [`ytmusic_playlist.py`](src/downloader/youtube_music/ytmusic_playlist.py). For each video, that script finds the official audio (`resolve()`) or keeps the video. It prints JSON with each track's `source`: `song`, `resolved` or `video`.
2. **Cache:** the tracks are saved to `data/cache/custom-<id>.json` ([`playlist.go`](src/web/backend/playlist/playlist.go)).
3. **Run:** [`main.go`](src/main/main.go) `loadCustomTracks()` reads the cache into `models.Track`.
4. **Library check:** [`subsonic.go`](src/client/subsonic.go) `SearchSongs()` asks Navidrome whether each song is already there.
   - Official songs are scored by `BestMatch()` in [`client.go`](src/client/client.go).
   - **Kept videos** (`VideoTitle != ""`) go through `matchKeptVideo()`, which needs proof (see below).
5. **Download:** [`youtube.go`](src/downloader/youtube.go) downloads that exact video ID and writes the tags. Cover art is added only when the song has an album (`wantsCover`).

**Adding a field to `models.Track` that must survive a run:** it has to be carried through 5 places:

1. the parse struct in `youtube_music.go`;
2. `PlaylistTrack` in `playlist.go`;
3. `cachedPrefetchTrack` in `playlist.go`;
4. `cachedTrack` in `WritePlaylistCache` (`playlist.go`);
5. `cachedTrack` in `main.go`.

Fields have been silently dropped here before. `TestCacheKeepsVideoFacts` in [`main_test.go`](src/main/main_test.go) checks the round trip.

## Library check for kept videos (`keptVideoMatch`)

A kept video's song name is a guess from its title, so a library song counts as "already have it" only with **proof**:

- the singer is named in the video title or listed on the video;
- the length is the same within 3 s;
- or the library album (the film) is named in the video title.

**More proof is needed when:**

- **one proof** is enough when the name is exact or only a filler word was dropped (Tamil, Anthem, Music…);
- **two proofs** are needed when any other word was dropped, the name is one word under 8 letters, or the spelling differs (a spelling difference also needs the singer).

**It is never a match when:**

- the full name is itself a real song on YouTube Music (`NameIsSong`: "Kanne Kalaimaane" is not "Kanne");
- the versions differ (a Live video is not the studio song);
- the video is a fan edit and the library song isn't (`Hukum Sped Up` is not your `Hukum`). The same holds for official songs in `BestMatch`: a fan edit only ever matches the same fan edit;
- the languages differ;
- the library song is more than 60 s longer than the video. (A video can cut a verse: a 283 s video of a 300 s song is real.)

## Lossless upgrades (`src/upgrade`)

`--upgrade-stats`, `--upgrade` and `--upgrade-file <path>` (also the Upgrades tab) work on the files under `DOWNLOAD_DIR`; the files on disk are the list, there is no database.

- **Finding a file's Navidrome song** (`find`): `search3` by title, then the same title, length ±2 s, format and album. A tie is broken by the artist, then by the path (only real with "Report Real Path" on). Still a tie: `ambiguous`, never guessed.
- **Replacing takes two scans** (`replace.go`). Navidrome keeps a song's ID for a moved file only when its tags (or its PID, or the path without extension) didn't change, so: (1) write the FLAC with the **old file's tags** to `UPGRADE_DIR`, move the old file to `.explo-trash` (`.ndignore`), scan, and check `getSong(id)` is now FLAC with its plays, else put everything back; (2) retag in place with MusicBrainz, scan, check again. Don't merge the two steps.
- **Proof the FLAC is the song:** FLAC codec, length ±3 s, Chromaprint bit error rate ≤ 0.15 (same recording in two encodings: under 0.05, 0.055 seen on a real upgrade; another song: 0.3 or more). The Soulseek file must be named with the title and the artist or album and have no version word the song lacks (`FILTER_LIST`). Searches (`losslessSearches`), in order until a file is accepted: `Title - Artist`, the wildcard artist, `Title Album`, `Title - <other credited artist>` (that artist must then be in the file name), the title alone if it has 3+ words or 12+ letters. Soulseek finds only files with every search word in their path; the fake slskd does the same. A refused file is not tried again, and its reason is the one saved.
- **Real CD quality** (`quality.go`): at least 16-bit/44.1 kHz, and no lossy "cliff": a FLAC made from MP3, AAC or Opus goes silent above the encoder's cut (MP3 128k ~16.5 kHz, AAC ~17.5, Opus and MP3 320k ~20). `cliff()` takes the sharpest drop between 12 and 21 kHz; ≥ 20 dB is refused. Measured on archive.org lossless recordings and their transcodes: real ≤ 16 dB, fakes 24–61 dB. VBR MP3 V0 and Vorbis q9 copies keep their top and pass (undetectable this way). Above 21 kHz is not judged: CDs made from 48 kHz masters stop at 21.5–22 kHz. A refused file is deleted and the next Soulseek result is tried.
- **Quality check** (`--quality-check=<folder>`, `CheckQuality`): the same rule (`judge`) over every FLAC under a folder, hidden folders skipped, on all CPUs; results by path in `quality.json` (`WEB_DATA_PATH`), reused while size and time are unchanged, saved every 100 files. Read only. The Upgrades tab shows counts and the files that aren't real CD quality.
- **Covers** (`coverFor`): YouTube downloads keep their cover in the folder's `cover.jpg` (Opus can't hold a picture), which a move leaves behind. A FLAC without a picture gets, in order: the old file's own picture, `cover.jpg`/`folder.jpg` next to the old file, Cover Art Archive's `front-500` for `musicbrainz_albumid`. Added at the retag step (scan 2). `fillCovers` does the same for earlier upgrades on every `--upgrade` run.
- **Files:** `upgrades.json` (written only by explo runs) and `upgrade-never.json` (written only by the web UI) in `WEB_DATA_PATH`; `upgrade.lock` stops two runs at once.
- **Tests** use a fake Navidrome that scans a real folder with Navidrome's moved-file rules, a fake slskd peer, and an `fpcalc` stand-in built on ffmpeg's chromaprint muxer (`fakes_test.go`). The Docker image has the real `fpcalc` (`apk add chromaprint`).

## Tests

```bash
go test ./src/...                                                        # Go: client, downloader, logging, main, musicbrainz, upgrade, util, web (needs ffmpeg)
python3 -B src/downloader/youtube_music/test_ytmusic_playlist.py         # needs ytmusicapi; makes no network calls
```

- Results on 2026-12-15: **Go 88 tests passing, Python 137 checks passing.**
- The Python test counts its checks instead of stopping at the first failure. It prints `N passed, M failed (lines …)`.
- Use `-B`, or delete `__pycache__/` afterwards: it must not be committed.

**Write the test first.** Use real titles where you can; most tests are real Tamil cases from the owner's library or playlists. Include cases that **must not** match next to the ones that must.

**Before/after measurement (required for any matching change):** the owner wants proof that nothing gets worse.

- Count right matches lost, wrong matches added, and wrong matches removed. Check each changed track by hand.
- **The bar: right matches lost = 0, wrong matches added = 0.**
- **The tools for this are not in the repo.** They lived in a temporary folder:
  - a replay of the 1,277-video corpus with recorded searches;
  - a fake Navidrome (an `httptest` server) that serves a library list to the real `SearchSongs()`;
  - the owner's library export.
- To rebuild them:
  - record the ytmusicapi search results to JSON once, and replay them with a fake `yt.search`;
  - for the library, serve a song list from an `httptest` server that answers `search3`. Every query word must start a word in the title, artist or album, like Navidrome. See `fakeNavidrome` in [`subsonic_test.go`](src/client/subsonic_test.go).
  - Delete any temporary `zz_*_test.go` files afterwards.

## Schedules (`src/web/backend/jobs`, `server.go`)

- **The web UI runs all schedules**, not cron: `Watch` re-reads `.env` and `custom-playlists.json` every 5 s and re-registers the jobs when either changes, so saves, imports and hand edits apply without a restart. `start.sh`'s cron keeps only the yt-dlp update.
- **Download runs:** every non-empty `<NAME>_SCHEDULE` runs `explo --config <.env> <NAME>_FLAGS` (`jobs.Runs`; the container env wins over `.env` when set, as `start.sh` did). They go one at a time and wait for a manual run (`RunScheduled`), and start 30 s after their minute.
- **Refreshes:** an imported playlist's `refresh_schedule` (cron, in `custom-playlists.json`, never in `.env`: every `*_SCHEDULE` there is a download run). One at a time; the playlist is marked busy from the moment its job fires, so its download waits (`WaitRefresh`, at most 30 min). The Refresh button runs the same `refresh`; a click while one is queued or running gets a 409. The old `refresh_days` becomes a schedule on load (weekly on the last refresh's weekday, 03:00).

## Facts that cost time to learn

- **YouTube throttles bursts.** A search may come back as an empty reply (`Expecting value: line 1 column 1`). `search()` retries 4 times. Without retries, one import left 108 songs as videos with no album.
- **yt-dlp needs a JavaScript runtime.** Without one it falls back to the `VISIONOS` client, whose links YouTube refuses in spells (403: 10 of 130 downloads, 2026-12-15; 0 of 120 with Node, Deno or QuickJS, which get `TVHTML5` links). The image has Node (Alpine has no Deno for arm/v7), and `/etc/yt-dlp.conf` turns it on and lets yt-dlp fetch its solver scripts from GitHub. Outside Docker, install Deno or set the same config. A lookup takes about 4 s instead of 2.
- **Without a login, YouTube Music** shows no video-to-song link ("counterpart") and no video description. yt-dlp's song and album fields were empty for Indian videos.
- **Navidrome's `search3` needs every query word to match**, which is why shorter names are retried. A word spelled differently can't be found; that's why the code searches the first 4 letters.
- **An empty album is "contained" in every album name.** This used to give free points in `rankResult`; it's fixed now, and it's easy to bring back by accident.
- **ytmusicapi video types:**
  - `ATV` is official audio;
  - `OMV` is an official music video, which lists the song's artists;
  - `UGC` is a user upload, which lists the uploader's channel;
  - `None` also occurs.
- **The fan-edit word list exists twice:** `FAN_EDIT` in `ytmusic_playlist.py` and `fanEditRe` in `client.go`. Change both together.
- **Many upstream Go files are not gofmt-formatted.** Don't reformat whole files; it buries the real change in the diff.
- **Only the Navidrome (Subsonic) client** has the kept-video check. Plex, Jellyfin, Emby and MPD still use `BestMatch` only.

## Working rules

- **The owner reviews and commits.** Don't commit or push unless asked. Work on a feature branch.
- **Keep README entries short:** one bullet per change, with an example. Detail belongs in code comments, tests and the ROADMAP.
- **Open plans** (see ROADMAP): writing MusicBrainz IDs to downloaded songs, song-radio import (`RD<videoId>`), and a play-count dashboard for upgrading downloads to lossless copies.
