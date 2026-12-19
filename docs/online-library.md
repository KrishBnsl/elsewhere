# Plan: Melisma recommendations over YouTube Music

Status: draft v3.1 · 2026-12-19 · Branch: `online-library`

v3.1: songs you play are also analyzed in full (§5). v3 changes: the first version measures radio lists instead of estimating unmeasured songs (test 3); samples use 20–65 s (test 2); bot checks cause backoff (test 1); cold start comes from imports; an optional, read-only YouTube Music sign-in.

## 1. Goal

A YouTube Music player whose picks come from Melisma, by how songs sound. No music folder, no account needed, no initial scan.

YouTube Music clients like Flow, SimpMusic and Metrolist rerank by metadata and behaviour. Sound-based recommenders like AudioMuse-AI need your files. Elsewhere analyzes a short sample of each streamed song so Melisma can place it in its sound space.

## 2. Ground rules

1. **Two products, one contract.** Melisma is the recommender, Elsewhere the player. They meet only at the `dhunn engine` protocol and `dhunn inspect`.
   - Melisma knows nothing about YouTube, yt-dlp, mpv, links, accounts or Elsewhere. Songs are opaque refs (`yt:<video id>`) with metadata and features.
   - Elsewhere owns the catalog, accounts, fetching, playback, UI and the data budget.
   - Protocol changes are versioned and announced in `hello`.
2. **YouTube code lives in one place:** Elsewhere's worker and the `internal/youtube` package.
3. **yt-dlp stays current:** one command to update, and a clear message when YouTube changes.
4. **Everything stored can be rebuilt from video IDs.** Links and audio stay in memory. Stored data is the listener's own (likes, events, imports) or a cache.
5. **The account is optional and read-only.** Signed out, everything works. Signed in, the account is used to read your library and history, optionally for playback, and **never for measuring**.

## 3. How a session works

1. **Startup.** Elsewhere starts `dhunn engine` and checks it speaks protocol 2. An old engine means YouTube's own order, with a note in the top bar.
2. **First run only:** four taste questions, then the import step (§6). The top songs of what you import are measured right away, so Melisma knows your taste within minutes.
3. **You choose a starting point:** a song, an artist, For You, or `:toward`, `:vibe`.
4. **While a song plays,** Elsewhere fetches that song's YouTube radio list (about 24 songs) and measures the ones not yet measured, one at a time, within the budget (§5). Measured songs are kept, so the work shrinks as lists start repeating.
5. **Picking.** Before the song ends, Elsewhere asks Melisma `next` with the measured songs from the list, plus measured songs it already knows near the current one. Melisma ranks them with its usual steering: your taste regions, the skip model, the mode, and where the session is heading. It returns the pick, backups and "why" lines.
6. **Playback.** The pick's link is already resolved, so it starts in about 0.1 s.
7. **Learning.** `played`, `finished`, `skip` with position, `like`, `dislike` go to Melisma by ref, and update your profile as they do for local songs.

Steering keys on the online screen: **F** further, **B** back, **S** surprise, **D** never again, and `:drift`, `:usual`, `:new`, `:toward NAME`, `:vibe WORDS`.

| Mode | How it works in this version |
|---|---|
| `usual`, `drift`, further, back, never again | Scoring over the measured set |
| `toward NAME` | Elsewhere also fetches that artist's or song's radio and top songs and adds them to the set |
| `new`, surprise | As far as the radio list reaches; Melisma prefers songs you haven't played |
| `vibe WORDS` | Needs CLAP embeddings for streams (§11) |

## 4. The contract: engine protocol v2

Refs are `namespace:id` strings chosen by the client. Melisma stores and returns them exactly and never parses the id. Version 1 messages with `path` keep working.

```jsonc
→ {"op":"hello","protocol":2,"pool":"external"}
← {"ok":true,"protocol":2,"capabilities":["refs","measure","next-from","import"],"user":"…","songs":1840}

// A measurement. `summary` is `dhunn inspect --json` on the sample.
→ {"op":"measure","ref":"yt:def","title":"…","artist":"…","duration":231,
   "kind":"dsp-sample","window":[20,65],"summary":{…}}
← {"ok":true,"linked":null}          // or "yt:xyz" when it's another upload of a known song

// Pick the next song from a set the client offers.
→ {"op":"next","from":["yt:def","yt:ghi", …]}
← {"ok":true,"ref":"yt:def","why":["close to Weird Fishes"],"order":["yt:def","yt:…"]}

// Rank a list the user is looking at (For You, search results).
→ {"op":"rank","refs":["yt:…", …]}
← {"ok":true,"ranks":[{"ref":"yt:…","score":0.71,"measured":true}, …]}

// Imported listening (§6)
→ {"op":"import","source":"yt-likes",
   "songs":[{"ref":"yt:abc","title":"…","artist":"…","ts":"2026-11-02T21:14:00Z"}, …]}

// Events, as today but with refs
→ {"op":"played","ref":"yt:def"}  {"op":"finished"}  {"op":"skip","pos":12.5}
→ {"op":"like","ref":"yt:def"}    {"op":"dislike"}   {"op":"from","ref":"yt:def"}
→ {"op":"mode","mode":"drift"}    {"op":"further"}   {"op":"back"}   {"op":"surprise"}
```

`pool: "external"` replaces the `ELSEWHERE_ONLINE=1` environment variable Elsewhere sets today. The protocol reference lives in Melisma (`crates/dhunn-cli/src/engine.rs` and its architecture doc).

## 5. Measuring

**What is measured.** The 1 MiB sample holds about 65 s of audio at 130 kbps. Decode **20–65 s**, skipping the intro, and run `dhunn inspect`. In test 2 this found the song's own full track 25 of 28 times, against 21 of 28 for 0–45 s, at no extra cost.

**Hybrid: samples for candidates, full tracks for songs you play.**

| Song | Features | Extra data |
|---|---|---|
| Candidate (might play) | `dsp-sample`: 20–65 s of a 1 MiB sample | 1 MiB |
| Song you play | `dsp-sample` (cut from the same download) **and** `dsp-full`: the whole track | about 4 MB per song played, fetched in ranged 4 MiB chunks alongside playback |

- **Steering compares like with like.** Every song has a `dsp-sample` vector, so ranking, taste regions, the skip model's similarity features and journeys all use samples. Sample and full features share only about half their nearest neighbours, so they are never compared with each other.
- **What full tracks are for in this version:**
  1. **Calibration.** Every song you play gives a pair: its sample and its full-track features. After a few hundred pairs, Melisma fits a mapping from sample features to full-track features (per dimension, checked in eval) and applies it to every sample. That moves the whole pool closer to full-track accuracy without fetching more.
  2. **Explanations** for songs you've played ("similar tempo, 84 BPM") use full-track values.
  3. **A later switch.** Once most songs that matter have full features, eval decides whether steering moves to full tracks.
- **Limits:** full-track fetching pauses when the playback buffer is low, and is skipped for uploads over 12 minutes (mixes, live sets) and when `ELSEWHERE_PREVIEWS=off`.

**Budget, tapering.** Each song is measured once, ever. The budget follows how much is left to learn:

| Situation | Measurements per song played |
|---|---|
| Import burst on first run | top 100–150 imported songs, about 3 min and 100 MiB |
| Early sessions, most of the radio list unmeasured | up to 12 |
| Most of the list already measured | only the new ones |
| `ELSEWHERE_PREVIEWS=off` | 0 (only the songs you play are measured, from their own stream) |

`ELSEWHERE_MEASURE_BUDGET` sets the maximum. One measurement at a time, never while paused or stopped, and playback requests always first.

**Bot checks.** On "Please sign in" or "confirm you're not a bot", stop measuring for 15 minutes, then resume at half the pace. Playback continues. Measurements never switch to the account.

**Cost.** In test 1 a measurement took 1.6 s median (link 1.1 s, 1 MiB fetch 0.2 s, analysis 0.25 s). One bot check in 110 measurements over 46 minutes.

## 6. Cold start: imports

Imports give Melisma your taste before you've played anything here. Elsewhere reads them (YouTube access stays in Elsewhere) and sends refs to Melisma with `import`.

| Source | Needs sign-in? | Sent as | Weight in Melisma |
|---|---|---|---|
| Liked songs | yes | `yt-likes` | like (+2) |
| Recent history | yes | `yt-history` | play (+1), dated |
| Your library playlists | yes | `yt-playlist:<name>` | +1 per playlist, at most +2 |
| Playlist links you paste (public or unlisted) | no | `yt-playlist:<name>` | as above, if you say it's yours; otherwise seeds only |
| Google Takeout file (history, playlists) | no | `takeout` | as history and playlists above |

- Matching is exact, since imports are already YouTube IDs.
- History has no listening duration, so imports never count as listens or skips (as Melisma already treats such imports).
- **Measure imports first:** liked songs (most recent first), then recent history, then playlists. The top 100–150 right away ("Learning your taste · 64/120"), the rest at background pace over the next sessions.
- **The skip model still needs real listening:** about 30 plays with both listens and skips. Until then steering uses taste and continuity only, as it already does below that threshold.
- Imported songs also seed candidates: their radio lists are the first ones measured.

**First run:** after the taste questions, "Where's your music?": paste playlist links, choose a Takeout file, `:signin`, or skip. `:import <link or file>` works any time.

## 7. Optional sign-in

**What it gives:** liked songs, history and library playlists to import (§6), fewer bot checks on playback, and Premium bitrate and age-restricted songs where your account allows them.

**What it costs:**
- yt-dlp's wiki warns that using an account risks temporary or permanent bans, and suggests modest request rates. Measuring is the high-rate traffic, so it never uses the account.
- Sign-in is by browser cookies: yt-dlp no longer supports OAuth, and ytmusicapi's OAuth needs your own Google API client. The cookies give access to the whole Google account.

**How:**
- `:signin` explains what is read and the ban risk, then reads YouTube cookies from a browser you choose (yt-dlp's cookie extractor) and checks them with one library request. YouTube rotates cookies in open tabs; the message says how to avoid that.
- Cookies are stored in the system keyring, or a file with permissions 0600 when there is no keyring. Never logged, never sent anywhere but YouTube.
- **Used for:** reading likes, history and library playlists (on `:import` and when For You refreshes, at most once an hour), and playback of songs you chose, if you allow it.
- **Never used for:** measuring, candidate lists, or a retry after a bot check.
- `:signout` deletes the cookies. Imported data stays, since it's keyed by IDs.
- Melisma sees none of this; it receives `import` messages.

This reverses the README's "does not sync a Google account", so the README changes with it: reading only, never writing to the account.

## 8. Keeping yt-dlp current

- `elsewhere update` also refreshes the worker's yt-dlp (`uv run --upgrade-package yt-dlp …`, or prints `python3 -m pip install -U yt-dlp` without uv), and prints the old and new versions.
- At most once a day, the worker checks for a newer yt-dlp in the background while the cached one keeps working.
- Repeated extraction failures show "YouTube changed something · run `elsewhere update`".
- `ytmusicapi` stays pinned and moves with Elsewhere releases.
- `elsewhere --version` lists yt-dlp and ytmusicapi versions.

## 9. What is stored, and where

| Data | Where | Rebuildable from IDs? |
|---|---|---|
| Stream links, audio samples | memory only | never stored |
| YouTube cookies (if signed in) | keyring, or 0600 file | the user's own; `:signout` deletes |
| Taste answers, online session | Elsewhere config | user data, refs |
| Song metadata cache | Elsewhere cache | yes |
| Sample features | Melisma database | yes, measure again |
| Imports, events | Melisma database | user data, refs |

## 10. Order of work

**Before anything: the unpushed Melisma work.** Elsewhere already calls `rank` and `stream`, and its README documents `dhunn import youtube` and `dhunn import lastfm`. None of these are in Melisma on GitHub. If they exist locally, push them first, then adapt them to refs.

| # | Repo | What | Needs |
|---|---|---|---|
| E1 | Elsewhere | `internal/youtube` package; yt-dlp updates; 20–65 s window; bot-check backoff | — |
| M1 | Melisma | Protocol v2: `hello`, refs, `measure` with kinds and duplicate linking, `next` with `from`, `rank`, events by ref, `import`; store migration | unpushed work |
| E2 | Elsewhere | Melisma picks online: radio-list measuring with the tapering budget, full-track analysis of played songs, `next` before each song ends, steering keys and `:` commands, "why" lines, For You on `rank`; a YouTube-order comparison mode (§13) | M1 |
| E3 | Elsewhere | Imports: playlist links, Takeout, first-run step, the measuring burst | M1 |
| E4 | Elsewhere | Optional sign-in: cookies, keyring, likes, history, library; `:signin`, `:signout`; README | E3 |

E1 and M1 can be built at the same time.

**Later, when needed:**
- Sample-to-full calibration in Melisma, once a few hundred played songs have both kinds (§5).
- Full tracks for new candidates in steady state, with byte limits, if eval shows samples hold picks back.
- Elsewhere feeding mpv itself, so played songs' full tracks cost no extra data.
- Estimates for unmeasured songs and a measuring planner (the v2 design), if eval shows radio lists leave good songs out. Test 3: a radio list's average predicts a song's features better than its neighbours in the list, but only weakly within one list (ρ 0.2–0.3).
- The friends' shared measurement cache, to cut YouTube traffic.
- The UI merge: online songs as normal tracks in the main player, with likes, playlists and queue.
- Windows (`mpv` socket support).

## 11. Open questions

- **CLAP for streams:** does `dhunn inspect` produce CLAP embeddings when the model is installed? `:vibe` needs them.
- **Long-run YouTube tolerance:** test 1 was one hour. Run the collector at the tapered pace for a few hours.
- **Takeout:** does it include liked songs? Check with a real export.
- **Takeout parsing:** in Elsewhere (sent with `import`), or Melisma's `dhunn import youtube` with refs? The first keeps YouTube formats out of Melisma.

## 12. Test results (2026-12-18)

110 YouTube Music songs from 8 radio lists, measured over 46 minutes at the planned pace, analyzed with `dhunn inspect` and compared the way Melisma compares songs.

- **Test 1, YouTube tolerance:** 109 of 110 worked. One "Please sign in" check, and the next request worked. Median 1.6 s per measurement.
- **Test 2, samples vs full tracks (28 songs):** same-song similarity 0.75 (different songs 0.09). Finds its own full track: 0–45 s 21/28, 20–65 s 25/28, middle 24/28. Shared top-5 neighbours: 44%, 50%, 61%. Dynamics drifts most.
- **Test 3, estimates:** ordering ρ over all songs: radio-list average 0.47, ±3 neighbours 0.42, artist average 0.39 (covers 42%), random 0.01. Within one radio list: 0.32, 0.18, 0.24, random −0.01.

## 13. How we know it works

Melisma already logs sessions for eval. Add a comparison: alternate sessions (or every other pick) between YouTube's own radio order and Melisma's pick, from the same measured list, and compare:

- early skips (under 30 s) per song
- songs finished per session
- likes per hour

Melisma should beat YouTube's order on early skips within the first few hours of listening. If it doesn't after a week of use, the problem is in candidates or sampling, not the UI, and §10's later steps are where to look.
