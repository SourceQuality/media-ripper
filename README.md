# media-ripper

## Quick start

You need a Linux machine with a Blu-ray or DVD drive, and
[MakeMKV](https://www.makemkv.com/) 2.x installed with a registration key or
the [current beta key](https://forum.makemkv.com/forum/viewtopic.php?t=1053).
MakeMKV is not part of the download; see [Install](#install) for builds that
include it.

1. **Download** the latest release: the binary for your machine
   (`amd64`, `arm64` for a Pi 4/5, or `armv7`) and the three setup files.

   ```sh
   gh release download --repo SourceQuality/media-ripper \
     -p 'media-ripper-linux-amd64' -p config.example.yaml \
     -p media-ripper.service -p 99-media-ripper.rules
   ```

   This uses [`gh`](https://cli.github.com/). You can also download them from
   the [Releases page](https://github.com/SourceQuality/media-ripper/releases/latest).

2. **Install** the binary, a service user, the config and the service:

   ```sh
   sudo install -m 0755 media-ripper-linux-amd64 /usr/local/bin/media-ripper
   sudo useradd --system --home-dir /var/lib/media-ripper --shell /usr/sbin/nologin --groups cdrom media-ripper
   sudo install -d -o media-ripper -g media-ripper -m 0750 /etc/media-ripper
   sudo install -o media-ripper -g media-ripper -m 0640 config.example.yaml /etc/media-ripper/config.yaml
   sudo install -m 0644 99-media-ripper.rules /etc/udev/rules.d/
   sudo install -m 0644 media-ripper.service /etc/systemd/system/
   sudo udevadm control --reload && sudo udevadm trigger
   ```

3. **Configure** `/etc/media-ripper/config.yaml`. Only these need you:
   - `drives`, e.g. `[/dev/sr0]`
   - `output.path`, where your library lives
   - `makemkv.key`
   - something to identify discs: `arr.radarr` / `arr.sonarr` (URL and API
     key) or `metadata.tmdb_api_key`

   Everything else can wait for the Settings page.

4. **Check and start:**

   ```sh
   sudo -u media-ripper media-ripper check -config /etc/media-ripper/config.yaml
   sudo systemctl enable --now media-ripper
   ```

   `check` prints the MakeMKV version and the drive's state, and fails with
   the reason if MakeMKV's key or beta has expired.

5. **Open** `https://<this machine>:8080`, accept the certificate once (see
   [HTTPS](#https)), create your account (the first visit asks for a user
   name and password), and insert a disc.

New releases are installed automatically; see [Updates](#updates).

## What it is

Insert a disc. Walk away. Come back to the movie or the episodes in your
library, named for Plex or Jellyfin, with every audio track and subtitle, and
the tray open for the next one.

media-ripper is an unattended ripping daemon for Blu-ray and DVD. It is in the
same family as [ARM](https://github.com/automatic-ripping-machine/automatic-ripping-machine)
but with a narrower job: no prompts, no per-disc decisions, no transcoding
unless you ask. MakeMKV does the reading, the file is a bit-for-bit remux of
what is on the disc, and everything about how a disc is handled is decided in
one config file before the first disc goes in.

## What it does

For each drive, in a loop:

1. **Detect** a disc through the kernel's CD-ROM ioctl (no udev, works in
   Docker), fingerprint it, lock the tray.
2. **Scan** it with `makemkvcon` to list titles, chapters, segments and tracks.
3. **Identify** it: the volume label is cleaned up (`THE_MATRIX_1999`,
   `FRIENDS_S3_D2`, `WB_INCEPTION_BD`) and looked up on TMDB to get the
   movie's runtime or the season's episode list.
   A volume or part (`DUNE_PART_2`) belongs to the title if there is such a
   movie, and is the disc number otherwise.
4. **Select** the right titles. Movies: the title whose length matches the
   TMDB runtime, with Blu-ray decoy playlists collapsed by segment map and
   the real one chosen by chapter count and segment order. TV: every title
   that fits the episode length, play-all titles dropped, episodes numbered
   in disc order and carried over to the next disc of the season. Trailers,
   featurettes and menus are never ripped.
5. **Rip** with MakeMKV. No re-encode. All audio and subtitle tracks are kept
   unless you restrict languages.
6. **Eject** as soon as the last title is ripped and record the disc, so
   reinserting it does not rip it twice. The drive takes the next disc while
   the rest is done. Copies to the library run one at a time. If the working
   folder has no room for the next disc yet, that disc waits for the copies.
7. **Remux** (optional, stream copy only) to set the file title and apply the
   language filter, with mkvmerge or ffmpeg. A custom command slot is there
   if you ever want to transcode.
8. **Deliver** to the library path using your naming template. Copies go
   through a `.part` file and are size-checked, so a network share never sees
   a half-written file. With Radarr or Sonarr configured, the files go to a
   staging folder instead and the app imports them (see below).

A disc that cannot be identified is still ripped (longest title, or every
episode-shaped title if it looks like a TV set) into `_unidentified/`, so a
bad label never stops the machine. With OCR enabled it gets a second chance
first (see below).

## Radarr and Sonarr

Enable `arr.radarr` and/or `arr.sonarr` with the URL and API key. Movies
then go to `output.path/_incoming/` and media-ripper asks Radarr to import
exactly those files (a ManualImport, as a copy); TV goes the same way to
Sonarr. media-ripper then checks the app's own file list, and with
`import_mode: move` removes the staged copies itself, so the app never
needs write access to the staging folder. The app renames the files into
its own root folder and refreshes Plex or Jellyfin. If the title is not in
the library yet it is added first (unmonitored by default) using
`root_folder` and `quality_profile`. When Radarr runs in a different
container or machine, `path_map` translates this machine's paths into what
Radarr sees (and back). It needs an entry for the staging folder and one for
each root folder: media-ripper puts extras next to the movie and checks that
library files are complete. **Setup check** warns when a root folder is not
found on this machine, and names the entry to add if it can tell. If an import fails or is cut short by a restart,
the files stay in `_incoming/`, the job offers **Retry import**, and an
interrupted import runs again at the next start. An import that fails
because the app did not answer (busy, restarting, unreachable) is tried
again by itself: twice within a few minutes, then quietly about 10 minutes,
an hour and six hours later; only a success is announced. A refusal, such as
"Sample", is left for you.

The app is told what the file is: Remux-2160p or Remux-1080p (Sonarr:
Bluray-1080p Remux) for a Blu-ray, DVD for a DVD. The file name does not say,
so the app would take a remux for a WEBDL. A rip of a better quality than the
file in the library replaces it, and the disc's page says what was replaced.
Any other rip of a title the library already has is not imported by itself:
the disc is listed under Needs attention as **Already in library**, and
**Choose file** shows the quality and size of both files. **Keep library file**
deletes the new rip from the staging folder, after a check that the app still
has its own file and that it is complete. **Replace library file** imports the
new rip, and the app deletes the library file (into its recycling bin, if it
has one). A library file that media-ripper can't read is marked "not checked",
with the reason, and can only be replaced.

A disc that was ripped with two versions of an episode (with its intro and
without) has one of them imported, the one set as **Episode version**. The
other waits under **Choose files**, where the version is chosen for each
episode or for all of them. The files that are not chosen are deleted.

**Editions.** A movie's edition, such as Final Cut, is read from TheDiscDB or
the disc's label, and can be set under **Edition** when checking a disc or with
**Change title**, also for a movie that is imported already. When labelling,
the name of a main title is its edition. Radarr stores it and renames the file;
nothing has to be done in Radarr, except once: its movie format needs
`{edition-{Edition Tags}}`, which **Setup check** looks for. Plex reads the
edition from the file name (its server needs Plex Pass for that) and takes a
renamed file for a new one, so its watched status is lost. A rip of another
edition than the one in the library waits for a choice, whatever its quality.

An import that was interrupted can leave the first part of a film in the
library, and the app lists it as if it was whole. media-ripper finds these when
it checks the imports, for every rip that is still in the staging folder, and
lists the disc as **Incomplete in library** with **Replace file**. For this it
has to see the library: under the app's own path, or through `path_map`. After
an import the staged rip is deleted only when the app lists a file of the same
size and has it on its disk.

Radarr and Sonarr copy a large film for as long as the disks take, one
import at a time. media-ripper waits while the app says that it is at work
or that the import is queued: `arr.import_timeout` (default 10m) plus the
time the files take at 5 MB/s, about 4 hours for 80 GB. Time in the queue
does not count, up to 24 hours. If
the time does run out, or an import failed for another reason and the app finished it anyway,
the disc is marked imported once the app has the file, compared by size and
looked up on its disk. That is checked a minute after the start, every 15
minutes for imports the app was still working on, and at any time with
**Check imports**. A check only looks. The staged copies such discs leave
behind are listed under Needs attention and stay until you delete them
there; each file is looked up in the app once more before it goes.

If copying a finished rip fails (the share was unreachable, say), the rip is
kept in the workspace and the disc is not needed again. The job runs again
by itself as soon as the library storage answers, or offers **Retry
copy** in the web UI and on Discord. Only titles that were never ripped
need the disc. A kept rip is removed at the first start after
`output.resume_max_age`; a notice goes out a day before.

Copies run one at a time, and only a little is held in the kernel's write
cache, so a slow share does not delay other work or a restart for long.

The web UI also works while the share is not responding. It shows "Library
folder unavailable" until the share is back.

**A drive that disconnects** (USB drives can) is handled the same way: when a
disc could not be read and the drive disconnected meanwhile, the job runs again
once the disc is back, reusing what was already ripped, up to 3 times in a row.
After that the job fails and the disc is ejected. The drive may be at fault
(power, cable, USB adapter) or the disc: some drives reset on a disc they cannot
read. If other discs rip fine, suspect the disc. The service log has the times:
`journalctl -u media-ripper | grep -iE "drive|scan failed|rip failed"`. An eject
that failed is tried again when the drive returns. A drive gone for over 30
seconds is reported, and again when it is back.

**When someone else feeds the drive,** set `notify.discord.owner_channel_id`
or `owner_webhook_url`: technical events and failure details go there, and
the main channel gets plain messages like "Insert next disc" and
"Reinsert the disc to retry". The JSON webhook and ntfy still get every event.

**The LCD panel** of the web UI is in the Discord messages too, updated every
30 seconds while a disc runs. The bot needs the "Attach Files" permission for
it: open the invite link in Settings again, or allow it in the channel. Turn
it off with `notify.discord.panel: false`.

**A wrong title** is fixed from the disc's Discord message (**Set as movie**
or **Set as TV show**, then pick it from Radarr's or Sonarr's search) or with
**Change title** in the web UI, which has the same switch. It
works while the disc rips (the files are renamed and imported as corrected
once the copying is done), while it waits for review, and after it is done:
files the app did not take are imported again, and a movie Radarr took is
moved to the right movie, but only when the wrong entry is one media-ripper
added for this disc (unmonitored, holding only this disc's files). Episodes
Sonarr took are left to Sonarr unless the disc turns out to be a movie.

Switching between movie and TV, or naming an unidentified disc, chooses the
titles again by the usual rules: the main feature for a movie, the
episode-length titles in playback order from where the season stopped for TV
(set them one by one with **Check titles** if that is wrong). When those titles were
not ripped, a disc still in the drive is ripped again straight away, reusing
what was ripped; a disc already out is ripped as corrected the next time it
goes in, though it was ripped before. A wrong movie or series that
media-ripper added for the disc is taken out of Radarr or Sonarr (its files
stay on disk). The correction is remembered, so the disc is not misidentified
again.

**Extras** (manual mode) are not Radarr's or Sonarr's to import: they are
kept in `_incoming/_extras/` until the movie or show is imported, then
moved into its library folder, in the subfolders Plex and Jellyfin read
(`Featurettes`, `Trailers`, `Behind The Scenes`…). That folder belongs to
the app's user, so the user media-ripper runs as needs write access to the
movie and TV folders. Give it access to those folders only: adding it to the
other user's group also opens everything else that group can write to. Until
then extras stay in staging, marked "not placed" with the folder and the user, and
**Retry import** places them later.

Radarr and Sonarr also work as a metadata source: with `metadata.provider:
auto` their lookup endpoints are used after TMDB (or instead of it when no
TMDB key is set), so a TMDB key is optional once an *arr app is configured.

## Your own list of discs

If you keep a list of the discs you own in a Google Sheet, the **Checklist**
page shows what is ripped, what is not, and where the list and the library
disagree. The sheet is only ever read. media-ripper has no Google sign-in; it
downloads a copy from a link that Google itself serves as read-only, so nothing
here can change the sheet. You tick it yourself.

1. In the sheet, choose File, Share, Publish to web.
2. Choose the tab with the list, and Microsoft Excel (.xlsx) as the format, and
   press Publish.
3. Paste the link under Settings, Google Sheet, press **Read the list** to try
   it, and then **Save**.

Anyone who has that link can read the tab, so it is kept like a password. Stop
publishing in the same dialog to end it. Google updates the published copy by
itself, a few minutes after a change. The address of a sheet shared as "Anyone
with the link: Viewer" works too.

The tab is found by its name (`sheet.tab`), and its columns are:

| column | what |
| --- | --- |
| A | a tick box (ticked is ripped), or `X` (did not work) or `?` (some other problem) |
| B | the title |
| C | the year, or years for a show: `2008-13` |
| D | the kind of disc by the cell's colour (green 4K, blue Blu-ray, grey DVD), and `C` for Criterion |
| E | a note, if you like |

Rows are matched by title and year with your Radarr and Sonarr libraries and
with media-ripper's own history. Packaging notes in brackets, original titles
and "Matrix, The" are understood. **To check** lists discs
that were ripped here but are not ticked, ticked discs whose file is missing,
discs that are in the library from elsewhere, and 4K discs with a smaller file.
Where it cannot tell which film is meant, it asks, and remembers your answer in
its own records. A show counts as there when every episode is, of the seasons
its title names ("Seasons 1-3") or else of all of them. A Blu-ray that was
ripped does not count for the 4K disc or the DVD of the same film, nor one
season for another. When Radarr or Sonarr
cannot be reached, nothing is called missing.

## Identifying discs with useless labels

Many discs are labelled `BD_ROM` or `LOGICAL_VOLUME_ID`. Blu-rays usually
carry a real title in their on-disc metadata, which MakeMKV reports and the
pipeline already uses. Beyond that there is no audio or video fingerprint
database for films, so the remaining signal is what is on screen.
`metadata.ocr.enabled: true` samples frames from the first minutes and the
end credits of the ripped file, runs tesseract on them, and searches the
largest recurring text (the title card) on TMDB or Radarr/Sonarr. A match
is only accepted when the title's runtime agrees with the length of what
was ripped, which keeps studio logos and dialogue from producing wrong
names. It runs after the disc has been ejected and costs a few minutes of
CPU per unidentified disc. It needs `tesseract-ocr` and a language pack;
the Docker image includes English.

## Install

### Docker

```sh
git clone https://github.com/sourcequality/media-ripper
cd media-ripper/deploy
# edit docker-compose.yml: library path, /dev/sr0 and /dev/sg0 for your drive
MAKEMKV_ACCEPT_EULA=yes MR_TMDB_API_KEY=... MR_MAKEMKV_KEY=... docker compose up -d --build
```

The image builds MakeMKV from source (its license does not allow shipping
the binary), so the first build takes a few minutes. On first start a
`config/config.yaml` is created; edit it and `docker compose restart`.

### Release binaries

The binaries on the GitHub releases page are media-ripper only. MakeMKV is
a separate program you install yourself (makemkv.com, or the installer and
Docker image below, which build it on your machine): its licence does not
allow shipping it. `media-ripper check` reports the MakeMKV version and
fails when the beta has expired or the stored key is invalid. Each release
also carries `config.example.yaml`, the systemd unit and the udev rule; the
[Quick start](#quick-start) installs them.

### Debian / Ubuntu service

```sh
git clone https://github.com/sourcequality/media-ripper
cd media-ripper
make build
sudo sh deploy/install-debian.sh     # asks you to accept MakeMKV's licence
# or, after reading it: sudo MAKEMKV_ACCEPT_EULA=yes sh deploy/install-debian.sh
sudo nano /etc/media-ripper/config.yaml
sudo -u media-ripper media-ripper check
sudo systemctl enable --now media-ripper
```

The installer builds MakeMKV, creates a `media-ripper` user in the `cdrom`
group, installs a udev rule so that user can reach the drive's SCSI node,
and installs a systemd unit with `Restart=always`.

### Appliance / laptop

The binary is static (`CGO_ENABLED=0`) and `make release` cross-compiles for
amd64, arm64 and armv7. A minimal Debian netinstall plus the installer above
is enough for a dedicated box. For a laptop that should rip from the moment
it boots: install the service, set the BIOS to power on when the lid opens
or on AC, and mount the library share in `/etc/fstab` with `_netdev,nofail`
so a missing network never blocks boot.

## Configure

Everything lives in one YAML file. `config.example.yaml` documents every key;
the ones you must set:

| key | what |
| --- | --- |
| `output.path` | library root, e.g. `/mnt/media` |
| `metadata.tmdb_api_key` | free key from [themoviedb.org](https://www.themoviedb.org/settings/api); optional when Radarr/Sonarr are configured |
| `makemkv.key` | your MakeMKV key (or the current beta key) |

Useful knobs:

- `selection.languages: [eng, jpn]` keeps only those audio/subtitle tracks
  (untagged tracks always stay, and a file is never left without audio).
- `metadata.label_overrides` fixes discs with useless labels: map the label
  (`media-ripper label /dev/sr0` prints it) to what to search for, e.g.
  `"LOGICAL_VOLUME_ID": "Friends S1 D2"`.
- `output.movie_template` / `tv_template` control naming. Tokens: `{title}`
  `{year}` `{series}` `{season:02}` `{episode:02}` `{episode_title}` `{label}`
  `{title_id}` `{resolution}` `{source}` `{date}`, and `{edition}` for movies.
- `postprocess.mode: custom` with `custom_command` runs anything (ffmpeg with
  libx265, HandBrakeCLI) between rip and delivery. Bit rates only change if
  you put that there.
- `notify.ntfy_url` or `notify.webhook_url` for a push when a disc is done
  or fails.
- `makemkv.check_key` (on by default) warns before a beta key runs out. While
  one is in use, its last day is read from the
  [forum post](https://forum.makemkv.com/forum/viewtopic.php?t=1053) once a
  day. From a week before, the **Drives** page and your notifications say so with
  a link to the post, and again when the new key is there. If the forum cannot
  be read, **Setup check** says that.

Secrets can be passed as `MR_TMDB_API_KEY`, `MR_MAKEMKV_KEY` and friends
instead of being written into the file.

## Operate

```
media-ripper run                 # the daemon (what the service runs)
media-ripper scan /dev/sr0       # dry run: what would be ripped and why, no rip
media-ripper check               # validate config, tools, drives
media-ripper label /dev/sr0      # print the disc label, fingerprint, parsed query
media-ripper eject /dev/sr0
media-ripper rollback            # go back to the version before the last update
```

`scan` is the thing to run when a disc confuses the selector: it prints the
title list, the lookup result, which titles were picked and why each other
title was skipped.

The web UI on port 8080 has three pages:

- **Drives** has the current status as its heading, and shows each drive as a
  disc player: what it is doing, a picture from the rip, and when the disc is
  done. Discs that need labels or a review, failed copies and failed imports
  are listed at the end of the page under **Needs attention**, which can be
  collapsed; more than three failures of a kind take one line. Set
  `drive_names` to name the drives. **Display** changes what a drive shows
  during a rip: bars that follow the read speed, a snake that grows with the
  progress, or the time it is done. Nothing moves when the system is set to
  reduce motion.
  Long lists fold, here and on the other pages: a list of more than three
  titles starts folded and says how many are ripped, copied or imported. Each
  browser remembers what was opened or closed.
- **Shelf** lists every disc, with search. A disc's page has its titles, files
  and log, and its actions: review, change title, retry import or copy, choose
  between the rip and the library's file, edit titles, allow
  re-rip, submit to TheDiscDB, clear. The **Failed** filter lists failed rips,
  copies and imports, and **Clear failed** removes their records (see below).
  **Sets** has multi-disc movies, box sets and the
  next episode of each TV season. **Checklist** compares your own list of
  discs with what is ripped (see above).
- **Settings** opens on the setup check and edits every key in the config
  file. Save validates, writes the file and applies the change to the running
  daemon. Settings that need a restart are marked, and a **Restart** button
  appears. Keys set through `MR_*` environment variables are read-only. Saving
  rewrites the file without comments, so keep `config.example.yaml` as the
  reference.

**Themes.** The **Theme** menu in the menu bar changes how the Drives page and
the shelf look: Hi-Fi (1970s), VCR (1980s), LCD (1990s, the default), Video
store (1990s), DVD menu (2000), XMB (2006), Media center (2008) and Streaming
(today), each in **Dark** and **Light**. **Match disc year** picks the one of
the disc's own time. Each browser keeps its choice. **Display** is part of LCD.
Movie posters and wide pictures come from TMDB, else from Radarr or Sonarr,
and are kept in the `art` folder of the state directory. A disc without one
shows its title instead.

**Reviewing a disc.** The review lists every title of the disc and says what it
is: main movie or episode, extra or trailer, with the kind and name of an extra.
Titles that are not selected stay in the staging folder. A title that was not
ripped, or whose file is gone, can be selected too: the app remembers the choices
and rips the disc again when it goes back in. **Discard** imports nothing and
keeps the files; the disc's page can still **Review** it, and the disc is ripped
again when it goes back in. A finished disc whose movie or episodes did not get
into the library, such as a movie ripped as an extra, has **Edit titles** for the
same. `POST /api/reviews/{id}/approve` takes `labels` as `/api/jobs/{id}/labels`
does, with `"rerip": true` to have titles without a file ripped, and `GET /api/jobs/{id}/missing` lists the titles whose files are gone.

A disc with one feature-length title is not taken for a TV show by its name
alone: the label has to give a season, or the show's episodes have to be as long
as the disc's titles. Nothing that came out after the disc was made is matched.

**Seeing what a title is.** During a review, each title has four stills from
the ripped file and a Play button, which works for DVDs, Blu-rays and 4K alike (4K
shows about one picture a second, with its sound). A TV episode also gets its
official picture next to it, which follows the season and episode you type. It
comes from Sonarr when the series is in it, else from TMDB when
`metadata.tmdb_api_key` is set and `metadata.provider` is `auto` or `tmdb`. Files that were not handed to Radarr or Sonarr
can be played from the disc's page. While you *label* a disc nothing is ripped
yet, so there the stills come from the disc itself: that takes an ffmpeg with
libbluray, and works for playlists on Blu-rays, not for DVDs or lone clips.
If no title was selected automatically, the longest one of 40 minutes or more
(`selection.min_movie_duration`) is offered as the main movie. Ripping a movie
disc without a main movie asks first: extras alone are not imported as a movie.

**The picture while it rips.** The drive's panel shows a picture from the
title being ripped, about every ten seconds. It never reads the disc: it is
taken from the last few megabytes of the file MakeMKV is writing, at the lowest
priority, and only while the page is open in front of someone. If it cannot be
made there is no picture, and the rip goes on as if nobody had asked.

**Clearing failed discs.** Clear removes a disc's record, with its log, its
scan, what was saved for TheDiscDB and its files in the staging folder. The
dialog lists those files with their sizes and says which are not in the library.
A staged rip can be the only copy, and deleting it cannot be undone. Library
files are never deleted, nor files that another disc's record, a review or an
unfinished movie needs. While Radarr or Sonarr imports a file, does not answer
or has the staged file itself in its library, the record and its files stay.
After a failed copy, put the disc back in to finish it from the titles that were
kept. After a failed import, the disc is ripped again when it goes back in,
which is why Clear failed asks about those separately. Discs with anything
imported, that wait for a review, belong to an unfinished movie or are being
worked on are never cleared. `POST /api/history/clear` with `{"ids":["20261228-181401-123"]}`
does the same and answers how many went and how many were kept, or
`{"running":true}` until `GET /api/history/clear` has the answer. A record with
staged files is only cleared when `"files"` holds the list that
`POST /api/history/clear/files` gives for the same ids.

`POST /api/jobs/{id}/keep-library` and `/replace-library` settle a disc whose
files the library already has: the first deletes the rips from the staging
folder, the second imports them in the place of the library's files.
`POST /api/imports/check` compares the failed imports with Radarr and Sonarr
and marks the ones that made it, and `DELETE /api/imports/staged` deletes the
staged copies of files that are imported. `/choose-files` does either for
each file of a disc with two versions of an episode: the titles in `titles` are
imported and the other files are deleted. Whatever takes longer than 10
seconds is answered with 202 and `"running": true`, and goes on; `GET` on the
same two addresses gives the outcome.
`GET /api/status`, `/api/history`, `/api/series`, `/api/film-sets` and
`/api/config` give the same as JSON (`PUT /api/config` saves);
`POST /api/film-sets/{id}/done` marks a multi-disc movie as done;
`POST /api/series/next` with `{"series":"tmdb:1668","season":1,"next":5}` sets
the episode the next disc of a season starts with, and `/api/series/reset`
starts the season over. `/api/jobs/{id}/live` is the picture of a running rip
as a JPEG (204 when there is none), `/api/jobs/{id}/titles/{n}/thumb` and
`/preview?start=60` a still and a video of a title. `POST /api/update/check`
looks for a new release and `POST /api/update/install` installs it. `POST /api/restart` restarts the
app. While a disc or a file is being worked on it only does so with
`{"now":true}`, or `{"wait":true}` to wait until that is done.

State lives in `workspace/state/`: `history.jsonl`, `discs.json` (ripped
fingerprints), `series.json` (next episode per season), `filmsets.json`
(films waiting for more discs), `beta-keys.json` (when MakeMKV's beta keys
run out) and `sheet-picks.json` (what you said rows of your checklist are). All
plain JSON;
delete an entry to make the daemon forget it.

## Updates

media-ripper checks GitHub twice a day and installs a new release when no disc
is in a drive and nothing is running. It then restarts, which takes a few
seconds. It does not wait for Radarr and Sonarr: they go on importing during the
restart. To install by hand instead, turn off **Install updates automatically**
in Settings → Updates and logging and use **Install** there or on the Drives
page.

- Downloads are checked against the SHA-256 that GitHub publishes.
- If a new version does not start, the previous one is used again and you get a
  notification.
- To go back yourself, run `sudo -u media-ripper media-ripper rollback`, then
  `sudo systemctl restart media-ripper`. In Docker: `docker exec media-ripper
  media-ripper rollback`, then `docker restart media-ripper`. That release is
  not installed automatically again.
- Updates are kept in `.media-ripper/updates` in the service's home folder
  (`/var/lib/media-ripper`, or `/config` in Docker). The installed binary is not
  changed; it starts the update. `media-ripper version` prints the version of
  the installed binary, Settings the one that is running.
- Not updated: MakeMKV, the other tools, the systemd unit, the udev rule and the
  Docker image.
- You can still install a newer binary over the old one and restart the service.
- Builds without a version number, such as a plain `go build`, are not updated.

## HTTPS

The web UI uses HTTPS by default (`web.tls: auto`). On first start
media-ripper makes a certificate on this machine for its host name, every
address it has and any names in `web.tls_hosts` (a Tailscale or DNS name),
and renews it before it expires. Browsers ask once to trust it, since no
public authority signed it: compare the SHA-256 fingerprint the browser
shows with the one in Settings → Web (also in the log at startup). Plain
`http://` on the same port is redirected to `https://`.

- **Your own certificate** (Let's Encrypt, a home CA): `web.tls: files` with
  `web.tls_cert` and `web.tls_key`.
- **Behind a reverse proxy** such as `tailscale serve`: point it at
  `https+insecure://localhost:8080` (the proxy talks HTTPS to the ripper and
  the browser talks to the proxy), or set `web.tls: off` if the proxy is the
  only way in.
- `web.tls: off` serves plain HTTP.

## Sign-in

The web UI and API need a sign-in. The first visit asks you to create the
account; until then nothing else is reachable. Passwords are stored only as
PBKDF2-SHA256 hashes (600,000 iterations), sessions are signed cookies
(HttpOnly, SameSite=Strict, 30 days), changing the password signs out every
other browser, and repeated wrong passwords make that address wait (15 s,
doubling to 5 minutes).

- **Locked out?** `sudo -u media-ripper media-ripper passwd -config
  /etc/media-ripper/config.yaml` sets a new password, then restart the service.
- **Scripts and Prometheus** use an API token from Settings → Security, sent
  as `Authorization: Bearer <token>`. It is shown once; only its hash is kept.
- `auth.enabled: false` turns sign-in off. Only do that on a network nobody
  else can reach.

## Metrics

`GET /metrics` (with an API token, see Sign-in) serves Prometheus text: discs by result, titles delivered
and imported, bytes and hours delivered, verified discs, reviews waiting,
drive activity and speeds, and the library storage's state, probe time and
free space. `GET /api/stats` has the same totals as JSON; the Shelf page
shows them.

## Multi-disc movies

Some films are split over two or more discs. Each disc is ripped as usual, but
what it gives waits in `_incoming/_parts/` until every disc is there. The page
and the notification say which disc to put in next; the order does not matter,
and other discs can go in between. Then the discs are joined into one file,
which goes into the library (or to Radarr) like any film.

- **Recognised by itself:** a disc whose label or TheDiscDB entry has a disc
  number and whose feature is 25% to 80% of the film's listed length. A bonus
  disc of a film that was already ripped whole is not taken for a part.
- **Held for you to check:** a disc whose label has a disc number but whose
  length fits the listed film, because half of a long cut can be as long as the
  usual one, and a disc without a number that is much shorter than the film.
  This works with and without Radarr. It does not apply to discs TheDiscDB
  verified, or with `arr.import_policy: always`.
- **Marked by you:** for other discs, tick **Movie spans
  multiple discs** when checking its titles, labelling it, or with **Change title**, and
  say which disc it is.
- **On the Sets page** you can finish a film without a missing disc, add or
  remove a disc, or remove the set (the files stay in `_parts`).
- **Joined elsewhere:** when discs could not be joined here and you did it
  yourself, press **Mark as done**, on the Sets page or a disc's own page. The
  discs then count as ripped, also after the set was removed. When Radarr has
  a file of the movie about as large as the discs together, the front page
  offers it. Ripped discs that are still in `_parts` are not deleted.

Joining needs `mkvmerge` (mkvtoolnix; in the Docker image and installed by the
Debian installer). Nothing is re-encoded, and chapters carry on from disc to
disc. A sound track or subtitle that is not on every disc cannot run through
the whole film; the disc's page names the ones that end early or were left
out. While joining, the library needs room for the film twice. A join that takes
longer than `postprocess.timeout` goes on for as long as it keeps writing; it
is stopped once nothing has been written for 30 minutes.

With `output.split_films: parts` the discs stay separate files,
`Film (2001) - part1.mkv` and so on, which Plex and Jellyfin play as one film.
With Radarr they are always joined, because Radarr keeps one file per movie.

## TV episode numbering

When the disc is in [TheDiscDB](https://thediscdb.com), its catalogue says
which episode each title is, so episodes get their real numbers and names,
extras are skipped by name, and discs can go in **in any order**. The
catalogue is read from its GitHub repository (`TheDiscDb/data`): one
listing a day, then only the disc files of the identified title, cached
under the workspace. A disc matches when its titles' playlists and exact
sizes agree with a catalogued disc; nothing else is read from the disc.
Turn it off with `metadata.thediscdb.enabled: false`.

Some discs have every episode twice, with its intro and without, and the
catalogue lists both. A library keeps one file per episode, so one of the two
is ripped: `selection.episode_version` is `with_intro` (default) or
`no_intro`. The other stays on the disc, and **Label first** lists it to be
selected instead.

TMDB and Sonarr know the episodes of a season but not which ones are on
which disc, so for discs TheDiscDB does not have, media-ripper numbers the
episode-length titles in playback order starting from the season's stored
"next episode", then advances it. Insert disc 1, 2, 3 of such a season in
order and the numbering is right. If you go out of order, reset the season
in the UI or API, or set the label override for that disc. Titles about
twice the episode length become `S01E03-E04`.

## Limits

- UHD Blu-ray needs a drive with LibreDrive-compatible firmware; that is a
  MakeMKV concern, not something this daemon can work around.
- The fingerprint is a hash of the disc's volume descriptors. Two pressings
  of the same title usually share it, which is what you want for "already
  ripped"; a boxed set whose discs all carry an identical label and
  descriptors (rare) would need `rerip_same_disc: true`.
- Only Linux. The drive layer is Linux ioctls.

## Develop

```sh
make test      # unit tests plus an end-to-end run against a fake makemkvcon
make vet
make build
```

Layout: `cmd/media-ripper` (CLI), `internal/drive` (ioctls, label,
fingerprint), `internal/makemkv` (robot-mode parser and runner),
`internal/metadata` (label parsing, TMDB, *arr provider), `internal/arr`
(Radarr/Sonarr client), `internal/checklist` (reading and matching your own
list), `internal/ocr` (title-card recognition),
`internal/selector` (title choice), `internal/naming`,
`internal/postprocess`, `internal/pipeline` (the per-drive state machine),
`internal/store`, `internal/updates` (finding, installing and undoing
updates), `internal/web`.

## License

GNU General Public License v3.0; see [LICENSE](LICENSE). MakeMKV is not
part of this project and has its own license. The fonts of the web UI have
theirs in `internal/web/ui/fonts`.

This product uses the TMDB API but is not endorsed or certified by TMDB.
