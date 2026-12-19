# Elsewhere

An amber-on-black terminal music player with YouTube Music discovery and [Melisma](https://github.com/KrishBnsl/Melisma) recommendations.

### Start listening

On Linux and macOS, run `elsewhere` for the online player. No downloads, account sign-in, Music folder or initial scan are required. The first launch asks for favorite artists, genres, favorite songs and listening moods. Separate answers with commas or press Enter to skip a question. Each listener has a separate preferences file. A new database starts with a listener named Listener. If you have several profiles, set `DHUNN_USER` to the one you want.

| Key | Action |
|---|---|
| / | Search YouTube Music |
| Tab | Switch between songs, artists, albums and playlists during a search |
| ↑ / ↓ and Enter | Choose a song to play or open a collection |
| Esc / H | Go back / return to For You |
| R / P | Refresh the list / edit your preferences |
| Space / > / * | Pause or resume / skip / like the playing song |
| + / - / X / Q | Change volume / stop / quit |
| F / B / S / D | While a song plays: wander further out / come back toward home / a surprise next / never again |
| : | Steer Melisma: `:drift`, `:usual`, `:new`, `:surprise`, `:toward NAME` or `:vibe WORDS` |

While a song plays, Elsewhere measures the songs in its YouTube Music radio list that Melisma hasn't heard yet (up to 12 per song, three at a time, each from a 1 MiB sample analyzed in memory). The line above the playing song shows the song Melisma ranks highest with its reason, updating as songs are measured and as soon as you steer, and that song plays next. Melisma picks by how songs sound, your taste and its skip model. With Melisma's CLAP model installed (`dhunn model download`, about 790 MB), each measured song also gets a CLAP embedding, which captures style and mood; for streamed songs it counts for half of "sounds like". Embedding takes a second or two of CPU per song, in the background. Measured songs are kept, so as radio lists repeat fewer need measuring. Without Melisma, songs follow YouTube's radio order. Melisma ranks starting tracks using your listening history, audio features and skip model when available. For You combines related YouTube Music mixes with your preferences. Refresh the home page to pick up recent feedback. Searches, including recommendation queries derived from your preferences and listening, go to YouTube Music. The unofficial catalog integration uses public results, which can change or be unavailable in your region. It does not sync a Google account.

Online playback requires a `dhunn` that speaks engine protocol 2, current `yt-dlp`, `mpv`, `ffmpeg` and Node or Deno. For catalog browsing install `uv` (it resolves the pinned ytmusicapi package and the yt-dlp Python package on first use) or install Python 3 with `ytmusicapi==1.12.4` and `yt-dlp[default]`.

One YouTube worker process starts with the player and stays open for the session, and one mpv plays every song. While a song plays, Elsewhere already finds the playable link for the next one, so the next song usually starts in well under a second. Resting the cursor on a song for a moment does the same before you press Enter. The links are kept only in memory, for up to 90 minutes. Without the Python yt-dlp package, Elsewhere falls back to running the `yt-dlp` command for each song, which is slower. The worker logs to `youtube.log` in Elsewhere's cache folder. The two binaries should be in the same folder. This development version is not yet in the published installer.

For the existing local player, run `elsewhere ~/Music` or pass another folder. Windows continues to use local mode by default.

### Recommendation sources and privacy

The online player shows the first results immediately after the YouTube Music lookup. While For You is open it mixes in related recordings, preserves a place for each available favorite artist and reranks the remaining tracks. The detail line shows where each suggestion came from. Album and playlist playback keeps its original order. A song picked from For You or a search plays first, and then Melisma chooses each next song.

* Melisma uses positive listening history, skips, likes, imported tracks and matching analyzed entries in Elsewhere's likes and playlists. Skips, likes and finished songs steer the session and train your taste profile and skip model.
* YouTube Music supplies the playable IDs, artist and song results, radio, mood and genre playlists. MusicBrainz supplies recording and contributor relationships. ListenBrainz supplies related artists. ReccoBeats supplies similar tracks and audio descriptors. AcousticBrainz contributes only when matching descriptors exist for both recordings. External features are compared within each service, never substituted for Melisma's DSP measurements.
* For You sends a rotating song title and artist to public metadata services. Only track and artist queries or public IDs are sent, not the listener database or audio samples. Public metadata responses are reused for seven days in the Elsewhere metadata cache. Last.fm responses are not cached. Set `ELSEWHERE_DISABLE=external` to use YouTube alone or list providers separated by commas, e.g. `ELSEWHERE_DISABLE=lastfm,reccobeats,acousticbrainz`.
* Last.fm is optional. Set `LASTFM_API_KEY` in your environment or put just the API key in `~/.config/Elsewhere/lastfm.key` with permissions 0600. No account password or API secret is needed. The key file follows XDG_CONFIG_HOME when set.
* Background analysis runs continuously during online playback, including while you search or browse. It pauses when you pause or stop. The **DSP +N** counter shows new background measurements this session. Melisma skips cached previews and the current and buffered tracks. It draws from the recommendation list and the playback lineup, then fetches related songs when those run out. The player processes one preview at a time, starting at most once every 30 seconds by default. Set `ELSEWHERE_PREVIEW_SECONDS` to a whole number from 10 through 3600 to change the interval. Longer intervals use less data. Each preview reads up to 1 MiB of compressed media into the analyzer and inspects 45 seconds starting 20 seconds in, past the intro (shorter samples start at the beginning). If YouTube asks for a sign-in to confirm you're not a bot, previews pause for 15 minutes while playback continues. Network transfer may be higher because of buffering and retries. Audio passes through pipes and RAM. The persistent preview index in Melisma's database contains a video ID, DSP version, feature vector and measurement time. Previews create no plays, likes, songs or training observations. They may still generate requests to YouTube. Set `ELSEWHERE_PREVIEWS=off` to stop background audio requests. Playing a song still enables normal stream learning.

### Optional history imports

Run `dhunn user list` first, then use the matching profile name in place of NAME. Use an extracted Google Takeout YouTube Music watch-history JSON file or Last.fm scrobble CSV with artist, album, track and UTC date. For Spotify and Apple Music use the existing export formats. Reimporting the same events is safe.

```sh
dhunn import youtube watch-history.json --user NAME
dhunn import lastfm scrobbles.csv --user NAME
dhunn import spotify /path/to/extended-history --user NAME
dhunn import apple /path/to/apple-export --user NAME
```

Only entries identified as YouTube Music are accepted from Takeout. If a file lacks music markers, it may import no tracks. Sources without elapsed playback time supply recommendations without guessed listens or skips. Refresh For You with R after importing.

### Install

One command installs Elsewhere and [Melisma](https://github.com/KrishBnsl/Melisma), the engine that chooses what plays next, and sets Melisma up.

macOS and Linux:

```sh
curl -fsSL https://raw.githubusercontent.com/KrishBnsl/elsewhere/main/install.sh | sh
```

Windows (PowerShell, then run Elsewhere in Windows Terminal):

```powershell
irm https://raw.githubusercontent.com/KrishBnsl/elsewhere/main/install.ps1 | iex
```

It installs `elsewhere` and `dhunn` (to `~/.local/bin`, or `%LOCALAPPDATA%\Programs\Elsewhere` on Windows) and adds that folder to your PATH if needed. Use `--music` to request an optional local scan on Linux or macOS.

Ready-made programs exist for macOS on Apple Silicon, Linux (x86_64 and arm64) and Windows (x86_64), for local playback. Linux needs glibc 2.38 or newer (Ubuntu 24.04, Debian 13, Fedora 39, Arch or later) and ALSA, which desktop systems already have (PipeWire and PulseAudio provide it). On an Intel Mac, or with `sh -s -- --source`, the installer builds both from source instead, which needs Git, [Go](https://go.dev/dl) 1.25 or newer and [Rust](https://rustup.rs), plus a C compiler, `pkg-config` and the ALSA headers on Linux.

Options for `install.sh` (put them after `sh -s --` when piping):
- `--music <folder>`, `--name <name>`, `--bin-dir <folder>`;
- `--no-setup`, `--no-modify-path`, `--yes`;
- `--uninstall` removes the two programs and leaves your library, likes and history.

`install.ps1` takes the same options as `-Music`, `-Name`, `-BinDir`, `-NoSetup`, `-NoModifyPath`, `-Yes` and `-Uninstall`:

```powershell
& ([scriptblock]::Create((irm https://raw.githubusercontent.com/KrishBnsl/elsewhere/main/install.ps1))) -Music D:\Music
```

Run `elsewhere update` from your shell to install the latest release of Elsewhere and Melisma together. On Linux and macOS it also fetches the newest yt-dlp for YouTube Music (with `uv`; otherwise it tells you the pip command), and the player checks for a newer yt-dlp at most once a day. If song links keep failing, the player shows "YouTube changed something · run elsewhere update". `elsewhere --version` lists the yt-dlp and ytmusicapi in use. The updater checks the release bundle's SHA-256 and puts both binaries alongside the running executable. Close any open player before updating. Your music, session, playlists and Melisma data stay in place. Use `elsewhere --version` to check your build.

If your installed version predates the updater, rerun the installer above once a release includes it. On platforms without a prebuilt bundle, rebuild from source to update.

On macOS, Elsewhere plays through the system's own audio. On Linux and Windows, Melisma's `dhunn audio` plays the sound, measures the spectrum and reads tags and covers, so `dhunn` must stay installed alongside it. Linux and Windows don't show the system output volume. Chiptune Radio needs Game Music Emu (`brew install game-music-emu`, or `libgme0` on Linux) and isn't available on Windows.

To build Elsewhere alone from this folder, use Go 1.25 or newer and the macOS Command Line Tools for Xcode:

```sh
mkdir -p "$HOME/.local/bin"
go build -trimpath -ldflags='-s -w' -o "$HOME/.local/bin/elsewhere" ./cmd/elsewhere
```

Every push is built and tested on macOS, Linux and Windows by GitHub Actions (`.github/workflows/build.yml`), which also packages the downloads. Pushing a `v*` tag publishes them as a release:

```sh
git tag v0.2.0 && git push origin v0.2.0
```

`scripts/release.sh <tag>` still builds and publishes just the Apple Silicon download from this Mac. When testing on a Mac, `go test -tags dhunn_audio ./...` runs the Linux/Windows audio path through `dhunn audio`.

Once installed, run `elsewhere` from any directory, or pass a different library with `elsewhere "/path/to/your/music"`. The built executable uses macOS audio frameworks and runs without Go.

### Local library

With a folder argument, the library reads embedded titles, artists, album names, and album artists, including Vorbis comments in FLAC files. Tracks with the same tagged album and album artist can group across folders. Untagged files fall back to folder and filenames. Tracks play in natural path order. **Liked Songs** stays at the top of the library. Press `*` to like or unlike the selected track, or the current track in Now Playing. Likes persist locally between launches. Playlists appear below Liked Songs. Use `/np` then Enter to name a playlist. Tab moves to the optional description. Use `/ap` then Enter to open the fuzzy playlist picker for the selected or playing song. Type to filter, use the arrows to move, and press Enter to add. Playlist entries retain the order in which songs were added.

Starting a track opens a centered Now Playing popup. It checks for a local `cover`, `folder`, or `front` image (JPG or PNG) and embedded art. If neither is available and artist tags are present, it asks whether to download a cover. Press Y or Enter to search [MusicBrainz](https://musicbrainz.org/doc/MusicBrainz_API/Search/ReleaseGroupSearch) by album title and artist, then fetches the front cover from the [Cover Art Archive](https://musicbrainz.org/doc/Cover_Art_Archive/API). Elsewhere saves the approved cover as `cover.jpg` or `cover.png` beside the song and refreshes Now Playing during playback. Press N to skip or C to bring the prompt back. Existing covers are preserved. Kitty and Ghostty display native images in Now Playing when run directly. Other terminals and multiplexers use the colored text cover. Press Esc to browse while playback continues or M to reopen the popup. The volume row shows app volume and, when available, the Mac output volume. The amber spectrum reads the track being played and overlays the bars on falling characters. Press L to switch to synced lyrics. Elsewhere checks for a matching `.lrc` file next to the audio file, such as `Blue Hour.lrc` next to `Blue Hour.flac`. If there is no local file, it sends the track title, artist, tagged album when available, and duration to [LRCLIB](https://lrclib.net/docs) in the background. Successful results are cached as `.lrc` files under the user cache directory for offline use. The viewer highlights each timestamped line as it plays, for example `[00:12.50]The first line`.

### Discovery from local mode

Run **/discover** (or **/yt**) to start continuous streaming on Linux or macOS. You need a Melisma profile with analyzed songs, plus `mpv`, `ffmpeg` and a current `yt-dlp` on PATH. Install Node or Deno for YouTube extraction.

Elsewhere asks Melisma for its next picks, searches YouTube Music for their artists and titles, then follows related mixes through yt-dlp. YouTube receives these searches and playback requests. Audio streams directly to mpv on the default output. The next song's link is fetched while the current one plays. Nothing is imported into your music folder. A connection delay between songs is normal.

Space pauses, **>** skips and **+/-** change volume. In Now Playing, **\*** steers the next lookup toward the current track. Use **/discover off** or play a local album to stop.

With a named listener and the stream-aware `dhunn` beside Elsewhere, Melisma keeps the video ID, title, artist, duration, audio feature vector and listening events in its local database. Discovery samples up to 45 seconds from the first MiB of streamed audio in memory. It saves no audio files. A very early skip can leave too little audio to analyze, but the event is still logged once playback starts. Paused time is excluded from skip positions.

In local mode, the next time the engine starts it rebuilds your taste profile and skip model from these events alongside your local history. Streamed tracks cannot be picked for offline playback. Guest sessions and old engines keep discovery feedback session-only. The opt-in integration test `ELSEWHERE_TEST_YOUTUBE=1 go test ./internal/app -run TestDiscoveryLive` uses a temporary profile and zero playback volume.

### Melisma

Elsewhere can hand the choosing to [Melisma](https://github.com/KrishBnsl/Melisma), a recommender that learns your taste from the sound of your music and from how you listen. Elsewhere looks for `dhunn` beside its own binary, then on your PATH (`cargo install --path crates/dhunn-cli` in the Melisma folder), and starts it in the background as `dhunn engine`. The top bar shows how it's doing: starting, ready with how many songs it knows, choosing (with its mode and exploration level), stopped, or not installed. Set `MELISMA_ENGINE` to use a different executable, or to `off` to never start it.

Type `/melisma` to let it choose. If a song is playing, it keeps playing and Melisma carries on from it; otherwise its first pick starts now. Now Playing is then headed **MELISMA** with the mode and exploration level, and shows up to two reasons for each pick. When an album or the queue runs out, Melisma carries on from there even if you didn't ask. Choosing an album yourself hands the choosing back to you.

| Command | What Melisma does |
| --- | --- |
| `/melisma` | Chooses from here on |
| `/drift`, `/usual`, `/new` | Wanders gradually, stays with what you play most, or heads for music you've never played |
| `/toward name` | Travels in small steps toward an artist, album or song |
| `/vibe words` | Travels toward a described sound (needs `dhunn embed`) |
| `/friend name` | Travels into the part of a friend's taste you don't share yet |
| F / B / S / D in Now Playing | Further out, back toward home, a surprise, never again (also `/further`, `/back`, `/surprise`, `/never`) |
| `/q` | After your queue, what it would play if you listen straight through. Enter plays one now |
| `/taste` | What it has learned about you |
| `/analyze` | Listens to songs in this library it doesn't know yet, then restarts with them |

Songs Melisma hasn't analyzed show a `·` beside them in the track list. It ignores them until `/analyze` (or `dhunn analyze`) has run. It hears what you play, finish, skip, pause and like. Your likes from Elsewhere are shared when it starts, and un-liking a song tells it too. That history stays in Melisma's own library database, not in Elsewhere. Choosing another song yourself doesn't count as skipping the current one. Its messages go to `engine.log` and `analyze.log` in Elsewhere's cache folder.

### Radio

Type `/radio` and press Enter to open the station picker. Type to filter, use the arrows to move, and press Enter to tune in. Choose **Stop radio** from the picker to stop. **Anime FM** streams [LISTEN.moe](https://listen.moe/), and **Game OST** and **Remix Lab** stream [Rainwave](https://rainwave.cc/). **Vocaloid & Doujin** streams [R/a/dio](https://r-a-d.io/), a mix of Vocaloid, anime, doujin and game tracks. **Lofi Beats** streams laut.fm's [lofi](https://laut.fm/lofi) station, and **Chillhop** streams [FluxFM](https://www.fluxfm.de/)'s Chillhop channel. Both show the song on air, with its cover from MusicBrainz when one exists and a lamp-lit desk at night otherwise. The live stations show track details and artwork when their feeds provide it. Anime FM falls back to the show or artist image when a song has no album cover, and R/a/dio looks covers up on MusicBrainz and falls back to the DJ's avatar. Space pauses a live station and reconnects to the live broadcast on resume.

Run `brew install game-music-emu` once to enable **Chiptune Radio**. Elsewhere shuffles [chiptune.app](https://chiptune.app/)'s game catalog, plays a supported tune, and lines up another game automatically. Press `<` to go back to the previous tune and `>` to go forward through the session history or pick a new game. Elsewhere keeps the last eight tunes until you choose **Stop radio**. Radio uses supported Nintendo, Sega, and VGM files from the catalog. Now Playing shows the game or console artwork from chiptune.app when available, with an amber arcade cabinet as the fallback. Local playback works without the decoder.

| Key | Action |
| --- | --- |
| ↑ / ↓ or j / k | Move the selection |
| Tab or ← / → | Switch between albums and tracks |
| Enter | Play the selected album or track, then continue through the album |
| Space | Pause or resume |
| / | Find music. A command list opens above the prompt: type to fuzzy-filter it, Tab or ↑/↓ to highlight a command, Enter to run it. Without a highlight, Enter keeps searching |
| : | Open the command list (`:q` quit, `:themes`, `:radio`, `:queue`). Same keys as `/` |
| /np, Enter | Create a playlist |
| /dp, Enter | Find and delete a playlist, with confirmation |
| /ap, Enter | Add the selected or playing song to a playlist |
| /radio, Enter | Open the fuzzy station picker |
| /themes, Enter | Pick a color theme. Moving previews it, Enter keeps it, Esc cancels. The choice is remembered |
| Esc | Close Now Playing or cancel an active search |
| m | Toggle Now Playing |
| v | Toggle the spectrum and rain in Now Playing |
| L | Open synced lyrics or switch back to Now Playing visuals |
| `>` / `<` | Next or previous track (`n` / `p` also work) |
| ← / → in Now Playing | Seek backward or forward 10 seconds (`[` / `]` also work) |
| - / + | Adjust app volume |
| * | Like or unlike the selected or playing track |
| q | Add the selected track (or album) to your queue, or remove it if already queued. In Now Playing it acts on the playing track |
| N / Q | Play the selection next / append it to the end of the queue |
| /q or /queue, Enter | Open the queue: your queued songs first, then (when Melisma is choosing) what it would play next. ↑↓ select, J/K reorder, `q` remove, X clear, S save as a playlist, Enter play now |
| :q, Enter | Quit |

### Playback and library shortcuts

- Elsewhere restores the last local track, position, queue and volume for each library. Press Space to resume.
- Press **g** or use **/find** to search songs, artists, albums and playlists together. Enter plays the result, Tab puts it next, and Right reveals it in the library.
- Press **N** to play the selection next or **Q** to append it, and **q** to add or remove it. **/q** (or **/queue**) opens the queue, where J/K reorder your own entries, q removes one, X clears them and S saves the queue as a playlist.
- **/repeat** cycles through track, album and off. **/shuffle** shuffles the current collection. Albums use disc and track numbers where tagged.
- Consecutive tracks can transition gaplessly during sequential playback. **/crossfade** opts into a roughly three-second blend.
- **/gain** cycles through track ReplayGain, album ReplayGain and off. **/output** opens the audio output picker. On macOS this changes the system output.
- Desktop media controls support play, pause, next and previous when available. On Linux and Windows, the newer player controls and output picker require a matching `dhunn` build.

### Listening modes

- **/tape** saves your five most recent local track plays in order. Use **/tape 10** for a longer tape. The cassette card shows the date and runtime, and saving creates a regular playlist.
- **/trip rainy neon** starts a Melisma journey toward a described sound (requires CLAP embeddings). **/trip to artist** heads toward a song, album, or artist. Now Playing shows the destination, route progress when available, and Melisma’s reasons. Use F, B, and S to steer.
- **/blind** hides the current song’s details, artwork, and lyrics in Now Playing. Press R to reveal the song. The next local track is hidden again until you toggle **/blind** off.
- **/timecapsule** resurfaces a local track you haven’t heard in at least 30 days or a forgotten like. The player shows the reason. It uses Elsewhere’s saved listening history and can also use matched history imported into Melisma.

### Share songs with friends

Elsewhere uses the hosted friends service by default. If someone sends you an invite, open Elsewhere and choose **/accept**. Paste the code, enter your display name, and press Enter. Elsewhere remembers your name. Press R in **/friends** to change it. Then use **/friends**, **/inbox**, or **/jam**. The service operator uses **/connect Your Name** once with the setup key before creating the first invite.

Play or select an analyzed song and use **/send**, then pick a friend. Song cards contain the title, artist, album and decoded-audio hash. The recipient presses Enter in **/inbox** to play their own analyzed copy. Different encodings or masters can have different hashes. Music files, local paths, and play history stay on-device. In **/friends**, select a friend, press d, then Enter to disconnect.

For a self-hosted service, set `ELSEWHERE_FRIENDS_URL` to its HTTPS address on both players. For local testing, run `go run ./cmd/friends-service -data /path/to/friends.json` with `ELSEWHERE_FRIENDS_SETUP_KEY` set to a long random secret, then use `ELSEWHERE_FRIENDS_URL=http://127.0.0.1:8787`. Set `ELSEWHERE_FRIENDS_URL=off` to disable Friends entirely.

#### Host it on a free tier

The repository includes a [Render Blueprint](render.yaml) for a free web service. Create a Neon Free Postgres database, then create a Render Blueprint from this repository and supply Neon's TLS connection string as the `DATABASE_URL` secret. Render generates `ELSEWHERE_FRIENDS_SETUP_KEY` for the first device's `/connect`. Keep that key with the service operator.

The service listens on Render's `PORT`, initializes its Postgres storage, and exposes `/healthz` for Render and `/readyz` for the player. Without `DATABASE_URL`, it uses the local JSON file. A new Postgres database starts with a fresh set of connections.

Start both players with `ELSEWHERE_FRIENDS_URL` set to the Render HTTPS address. When a free instance sleeps, newer Elsewhere builds display **Waking friends service…** and retry readiness for up to 85 seconds. The action is sent once the service is ready.

#### Jam rooms

Open **/jam**, select a connected friend, and press Enter to invite them. They open **/jam** and press Enter to join. Either listener can select a local track and run **/jam add**. If your friend is missing the current recording, Elsewhere sends a temporary copy of the audio you queued (up to 32 MiB). When the sender has FFmpeg with the LAME MP3 encoder, Elsewhere converts FLAC to 192 kbps MP3 before sending. Only the sender needs FFmpeg. Both players and the Friends service must support transfers. Queue only audio you can share. The host controls play/pause (Space), seek ([ and ]), and skip (N). The service schedules playback and each player corrects drift against the room clock. Use **/jam leave** to end the two-person room.

#### Taste sync

Run **/taste-sync on** once to share a sound summary with your connected friends. Melisma uses your selected listener profile and averages features from several tracks before sharing. It skips private sessions and keeps track IDs, file paths and play history local. Elsewhere refreshes the summary in the background and removes it from the service when you run **/taste-sync off**. Received summaries are matched to your own library, even when you own different songs. Melisma can credit a friend in ordinary recommendations, and **/friend NAME** starts a session toward their sound when there is a good local match.

### Themes

`/themes` offers **Amber** (default), **MAGI**, **Phosphor**, **Synthwave**, **Ice**, **Sakura** and **Mono**. Themes change colors, frame styles, labels and the spectrum animation. **MAGI** is modeled on the NERV MAGI system from Neon Genesis Evangelion: orange on black with slanted frames, hex rain, and a strip of three computers that vote on the current state. MELCHIOR·1 follows playback (承認 playing, 保留 paused, 否決 stopped), BALTHASAR·2 the like on the current track, and CASPER·3 the queue. The choice is saved in `Elsewhere/theme` in your config folder.

### Project layout

```
cmd/elsewhere/         the player's entry point (go build ./cmd/elsewhere)
cmd/friends-service/   the self-hostable friends service
internal/app/          the terminal player: library, playlists, queue, display, themes,
                       commands, session, Melisma engine client, friends and jam clients
internal/audio/        playback, tags, artwork and media keys (system audio on macOS,
                       Melisma's `dhunn audio` elsewhere)
internal/radio/        LISTEN.moe, R/a/dio and Rainwave feeds, the chiptune catalog and decoder
internal/covers/       online album-art lookup (MusicBrainz, Cover Art Archive)
internal/lyrics/       .lrc files and LRCLIB
internal/kitty/        Kitty graphics protocol for native cover images
internal/melisma/      finds the Melisma engine and its log files
internal/youtube/      YouTube Music: the ytmusicapi/yt-dlp worker, stream links and samples
internal/update/       `elsewhere update`, the self-updater
internal/friendshare/  the friends service's API, storage and server
internal/console/      Windows console setup and shutdown signals
internal/fsutil/       atomic file writes and file locks
internal/version/      the build version (set with -ldflags -X)
scripts/               release tooling   tests/   the terminal smoke test
```

Packages under `internal/` don't depend on `internal/app`; the player depends on them. `go test ./...` covers every package, and `python3 tests/smoke.py` drives the built player in a pseudo-terminal.

Run the terminal smoke test with `python3 tests/smoke.py`.
