"""Optional public metadata providers. Loaded into the catalog worker."""
import hashlib
import json
import os
import time
import tempfile
import threading
import urllib.parse
import urllib.request
from pathlib import Path
from difflib import SequenceMatcher

AGENT = "Elsewhere/1.0 (https://github.com/KrishBnsl/elsewhere)"
MB = "https://musicbrainz.org/ws/2/"
RB = "https://api.reccobeats.com/v1/"
AB = "https://acousticbrainz.org/api/v1/"
LB = "https://api.listenbrainz.org/1/lb-radio/artist/"
LAST = "https://ws.audioscrobbler.com/2.0/"
CACHE = Path(os.getenv("XDG_CACHE_HOME") or Path.home()/".cache") / "Elsewhere" / "metadata"
lock = threading.Lock()
last = {}


def enabled(name):
    disabled = os.getenv("ELSEWHERE_DISABLE", "").lower().split(",")
    return name not in disabled and ("external" not in disabled or name=="youtube-radio")


def get(endpoint, **params):
    """Cache only public API metadata, never keys, signed stream links or media."""
    url = endpoint + ("?" + urllib.parse.urlencode(params) if params else "")
    cache = CACHE / hashlib.sha256(url.encode()).hexdigest()
    try:
        if endpoint != LAST and time.time() - cache.stat().st_mtime < 7*86400:
            return json.loads(cache.read_bytes())
    except (OSError, ValueError):
        pass
    host = urllib.parse.urlparse(endpoint).hostname
    with lock:
        now = time.monotonic()
        delay = max(0, last.get(host, 0) - now)
        last[host] = now + delay + (1.2 if endpoint.startswith(MB) else .35)
    time.sleep(delay)
    req = urllib.request.Request(url, headers={"User-Agent": AGENT, "Accept": "application/json"})
    with urllib.request.urlopen(req, timeout=6) as response:
        data = json.loads(response.read(2_000_000))
    if endpoint != LAST and data:
        try:
            CACHE.mkdir(mode=0o700, parents=True, exist_ok=True)
            with tempfile.NamedTemporaryFile(dir=CACHE, delete=False) as tmp:
                tmp.write(json.dumps(data).encode())
            os.replace(tmp.name, cache)
        except OSError:
            pass
    return data


def norm(text):
    return "".join(x for x in text.casefold() if x.isalnum())


def close_name(a, b):
    a, b = norm(a), norm(b)
    return bool(a and b) and (a == b or (min(len(a), len(b)) > 5 and SequenceMatcher(None, a, b).ratio() >= .86))


def resolve(artist, title, source, reason, score=0):
    """Don't treat the top search hit as a verified identity."""
    for r in YTMusic().search((artist+" "+title).strip(), filter="songs", limit=8):
        if not r.get("videoId") or not r.get("isAvailable", True):
            continue
        if artist and not any(close_name(artist, a["name"]) for a in r.get("artists") or []):
            continue
        if title and not close_name(title, r["title"]):
            continue
        return dict(item(r, "song", reason), source=source, external=score)


def optional(fn, *args):
    try:
        return fn(*args)
    except Exception:
        return None


def related_mix(seed):
    songs = YTMusic().get_watch_playlist(videoId=seed["id"], radio=True, limit=24)["tracks"]
    return [dict(item(r, "song", seed["title"]), source="youtube-radio") for r in songs
            if r.get("videoId") != seed["id"] and not any(close_name(a["name"], seed["artist"])
            for a in r.get("artists") or [])][:8]


def lastfm(seed):
    key = os.getenv("LASTFM_API_KEY")
    if not key:
        path = Path(os.getenv("XDG_CONFIG_HOME") or Path.home()/".config")/"Elsewhere"/"lastfm.key"
        if not path.is_file() or path.stat().st_mode & 0o077:
            return []
        key = path.read_text().strip()
        if not key:
            return []
    def request(method, **args):
        return get(LAST, method=method, artist=seed["artist"], api_key=key,
                   format="json", autocorrect=1, limit=6, **args)
    tracks = optional(lambda: request("track.getsimilar", track=seed["title"])["similartracks"]["track"]) or []
    artists = optional(lambda: request("artist.getsimilar")["similarartists"]["artist"]) or []
    choices = [(r["artist"]["name"], r["name"]) for r in tracks[:2]] + [(r["name"], "") for r in artists[:2]]
    return [optional(resolve, a, t, "lastfm", "Last.fm · "+seed["artist"]) for a,t in choices
            if not close_name(a, seed["artist"])]


def feature_match(a, b):
    # Compare within ReccoBeats only; tempo can be estimated at half time.
    keys = ("danceability", "energy", "valence", "acousticness", "instrumentalness")
    distances = [abs(a[k]-b[k]) for k in keys if a.get(k) is not None and b.get(k) is not None]
    if a.get("tempo") and b.get("tempo"):
        distances.append(min(1, min(abs(a["tempo"]-f*b["tempo"]) for f in (.5,1,2))/60))
    return 1 - 2*sum(distances)/len(distances) if distances else 0


def reccobeats(seed):
    results = get(RB+"track/search", searchText=seed["title"])["content"]
    ref = next(r for r in results if close_name(seed["title"], r["trackTitle"])
               and any(close_name(a["name"], seed["artist"]) for a in r["artists"]))
    recs = get(RB+"track/recommendation", seeds=ref["id"], size=10)["content"]
    ids = [r["id"] for r in [ref]+recs]
    features = {r["id"]:r for r in get(RB+"audio-features", ids=",".join(ids))["content"]}
    ranked = [(feature_match(features[ref["id"]], features[r["id"]]), r)
              for r in recs if r["id"] in features and r["artists"]]
    return [optional(resolve, r["artists"][0]["name"], r["trackTitle"], "reccobeats",
                     "Sound like "+seed["title"], score)
            for score,r in sorted(ranked, key=lambda x:-x[0])[:3]]


def ab_features(mbid):
    data = get(AB+mbid+"/low-level")
    return [data["rhythm"]["bpm"]/200, data["rhythm"]["danceability"]/3,
            data["lowlevel"]["average_loudness"], data["tonal"]["chords_changes_rate"]]


def brainz(seed):
    artist, title = seed["artist"], seed["title"]
    clean = lambda x: x.replace('"', ' ').replace('\\', ' ')
    query = 'recording:"%s" AND artist:"%s"' % (clean(title), clean(artist))
    rows = get(MB+"recording", query=query, fmt="json", limit=6)["recordings"]
    ref = next(r for r in rows if close_name(r["title"], title)
               and any(close_name(artist, a["name"]) for a in r["artist-credit"]))
    aid = next(a["artist"]["id"] for a in ref["artist-credit"] if close_name(artist,a["name"]))
    output = []
    if enabled("musicbrainz"):
        detail = optional(lambda: get(MB+"recording/"+ref["id"], fmt="json", inc="artist-rels+work-rels+work-level-rels+artists")) or {}
        relations = detail.get("relations", [])
        credits = relations + [x for r in relations for x in r.get("work", {}).get("relations", [])]
        names = {}
        for role in ("composer", "producer", "lyricist", "writer", "vocal"):
            for r in credits:
                if r["type"] == role and r.get("artist") and not close_name(r["artist"]["name"], artist):
                    names.setdefault(r["artist"]["name"], role)
        for name, role in list(names.items())[:2]:
            output.append(optional(resolve, name, "", "musicbrainz", role+" of "+title))
    if enabled("listenbrainz"):
        radio = optional(lambda:get(LB+aid, max_similar_artists=6, max_recordings_per_artist=3,
                                    mode="easy", pop_begin=0, pop_end=100)) or {}
        neighbors = [max(rr,key=lambda r:r["total_listen_count"]) for k,rr in radio.items() if k!=aid and rr]
        base = optional(ab_features,ref["id"]) if enabled("acousticbrainz") else None
        for r in neighbors[:3]:
            name, rid = r["similar_artist_name"], r["recording_mbid"]
            song = optional(lambda: get(MB+"recording/"+rid,fmt="json")["title"])
            other = optional(ab_features,rid) if base and song else None
            sim = max(-1,1-sum(abs(a-b) for a,b in zip(base,other))/2) if other else 0
            output.append(optional(resolve,name,song or "", "listenbrainz",
                                   ("ListenBrainz + AcousticBrainz" if other else "ListenBrainz")+" · "+artist,sim))
    return output


def enrich(seed):
    jobs = [("youtube-radio",related_mix),("lastfm",lastfm),("reccobeats",reccobeats)]
    if enabled("musicbrainz") or enabled("listenbrainz"):
        jobs.append(("brainz",brainz))
    with ThreadPoolExecutor(max_workers=4) as pool:
        tasks = [pool.submit(optional,fn,seed) for name,fn in jobs if enabled(name)]
    return [r for t in tasks for r in t.result() or [] if r and r["id"] != seed["id"]]
