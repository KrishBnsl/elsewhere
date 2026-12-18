"""Read public YouTube Music listings. Only normalized metadata goes to Elsewhere."""
import json
from difflib import SequenceMatcher
import sys
from concurrent.futures import ThreadPoolExecutor
import threading
try:
    from ytmusicapi import YTMusic
except ImportError:
    YTMusic = None

_clients = threading.local()


def music():
    """One YouTube Music client per worker thread, so its HTTPS session stays open."""
    if YTMusic is None:
        raise RuntimeError("ytmusicapi unavailable")
    if getattr(_clients, "yt", None) is None:
        _clients.yt = YTMusic()
    return _clients.yt


def item(row, kind, note=""):
    artists = ", ".join(x["name"] for x in row.get("artists") or [] if x.get("name"))
    duration = row.get("duration_seconds") or 0
    if not duration:
        for part in (row.get("length") or row.get("duration") or "").split(":"):
            if part.isdigit():
                duration = duration * 60 + int(part)
    return dict(kind=kind, id=row.get("videoId") if kind == "song" else row.get("browseId"),
                title=row.get("title") or row.get("artist"),
                channel=str(artists or row.get("author") or row.get("year") or ""),
                duration=duration, note=note)


def curated(yt, query, category):
    sections = yt.get_mood_categories()
    key = "Genres" if category=="genre" else "Moods & moments"
    name = {"gym":"workout", "bollywood":"hindi", "late-night sad":"sad",
            "late-night drives":"commute", "rainy morning":"chill"}.get(query.lower(),query.lower())
    options = sections.get(key, [])
    match = next((x for x in options if name == x["title"].lower()), None)
    if match:
        lists = yt.get_mood_playlists(match["params"])
        playlist = next(x["playlistId"] for x in lists if x.get("playlistId"))
    else:
        playlist = yt.search(query+" music", filter="playlists",limit=4)[0]["browseId"]
    return yt.get_playlist(playlist,limit=24)["tracks"][:24]


def mix(seed):
    try:
        yt = music()
        query = seed["query"]
        source = seed.get("source") or "preference"
        results = optional(curated,yt,query,source) if source in ("genre","mood") else None
        results = results or yt.search(query, filter="songs", limit=16)
        if seed.get("artist"):
            def normalize(text):
                return "".join(c for c in text.casefold() if c.isalnum())

            name = normalize(query)
            def credited(row):
                for credit in row.get("artists") or []:
                    artist = normalize(credit.get("name", ""))
                    if name == artist or (len(name) >= 8 and SequenceMatcher(None, name, artist).ratio() >= 0.9):
                        return True
                return False
            results = [x for x in results if credited(x)]
        if seed.get("learned") and results:
            try:
                results = yt.get_watch_playlist(videoId=results[0]["videoId"], radio=True, limit=20)["tracks"][1:] or results
            except Exception:
                pass
        return [dict(item(x,"song",query),source=source) for x in results if x.get("isAvailable",True)]
    except Exception:
        return []


def listing(req):
    mode, key = req["mode"], req.get("key", "")
    if mode == "enrich":
        return enrich(req["seed"])
    if mode == "home":
        with ThreadPoolExecutor(max_workers=4) as pool:
            groups = list(pool.map(mix, req["seeds"]))
        # A duet may match two artists. Advance to a different track for
        # the second one, keeping the first round free of duplicates.
        seen = set()
        output = []
        while any(groups):
            for group in groups:
                while group:
                    song = group.pop(0)
                    if song["id"] and song["id"] not in seen:
                        seen.add(song["id"])
                        output.append(song)
                        break
        return output
    yt = music()
    if mode == "artist":
        artist = yt.get_artist(key)
        songs = artist.get("songs") or {}
        top = songs.get("results", [])
        if songs.get("browseId"):
            try:
                top = yt.get_playlist(songs["browseId"], limit=50)["tracks"]
            except Exception:
                pass
        rows = [item(x, "song") for x in top[:5]]
        if songs.get("browseId"):
            rows.append(dict(id=songs["browseId"], title="All top songs", kind="playlist"))
        for section in ("albums", "singles"):
            rows.extend(item(x, "album") for x in (artist.get(section) or {}).get("results", []))
        return rows
    if mode in ("playlist", "album"):
        data = yt.get_album(key) if mode == "album" else yt.get_playlist(key, limit=250)
        return [item(x, "song") for x in data["tracks"] if x.get("isAvailable", True)]
    return [item(x, mode[:-1]) for x in yt.search(key, filter=mode, limit=40) if x.get("isAvailable", True)]

