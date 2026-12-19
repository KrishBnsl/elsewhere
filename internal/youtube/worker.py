"""Elsewhere's long-lived YouTube worker. Appended after providers.py and catalog.py.

It reads one JSON request per line on stdin and answers with one JSON line on stdout,
tagged with the request's id. Requests run on a small thread pool so a slow catalog
page never holds up the next song. A few warm YouTube clients are shared between threads:
the player JavaScript, its solved challenges and open HTTPS connections are reused
instead of being rebuilt for every song. The worker exits when stdin closes.

This file shares one namespace with providers.py and catalog.py: don't reuse their names.
"""
import importlib.metadata
import queue
import shutil
import threading
from contextlib import contextmanager
from concurrent.futures import ThreadPoolExecutor

try:
    import yt_dlp
except ImportError:
    yt_dlp = None

out_lock = threading.Lock()
STREAM_FORMAT = "ba[ext=m4a][protocol=https]/ba[protocol=https]"


def ydl_options(**extra):
    options = {"quiet": True, "no_warnings": True, "noprogress": True, "socket_timeout": 12,
               "retries": 1, "extractor_retries": 1, "ignoreconfig": True}
    options.update(extra)
    if shutil.which("node"):
        options["js_runtimes"] = {"node": {}}
    return options


class Pool:
    """A few warm YoutubeDL clients shared by every thread, each used by one request at a time."""

    def __init__(self, size, make):
        self.idle, self.make, self.left, self.lock = queue.LifoQueue(), make, size, threading.Lock()

    @contextmanager
    def client(self):
        with self.lock:
            fresh = self.idle.empty() and self.left > 0
            if fresh:
                self.left -= 1
        ydl = self.make() if fresh else self.idle.get()
        try:
            yield ydl
        finally:
            self.idle.put(ydl)


resolvers = Pool(2, lambda: yt_dlp.YoutubeDL(ydl_options(format=STREAM_FORMAT, noplaylist=True)))
listers = Pool(2, lambda: yt_dlp.YoutubeDL(ydl_options(extract_flat="in_playlist")))


def stream_link(video):
    with resolvers.client() as ydl:
        info = ydl.extract_info("https://music.youtube.com/watch?v=" + video, download=False)
    chosen = info if info.get("url") else next(
        (f for f in info.get("requested_formats") or [] if f.get("url")), None)
    if not chosen:
        raise RuntimeError("no playable audio")
    # Fresh links answer 403 for a few seconds; available_at says when they work.
    return dict(url=chosen["url"], headers=chosen.get("http_headers") or info.get("http_headers") or {},
                duration=info.get("duration") or 0, size=chosen.get("filesize") or 0,
                available_at=chosen.get("available_at") or info.get("available_at") or 0)


def flat_listing(url, limit):
    with listers.client() as ydl:
        ydl.params["playlistend"] = max(1, int(limit))
        info = ydl.extract_info(url, download=False)
    rows = []
    for entry in (info.get("entries") or [])[:limit]:
        if entry:
            rows.append(dict(id=entry.get("id") or "", title=entry.get("title") or "",
                             channel=entry.get("channel") or entry.get("uploader") or "",
                             duration=entry.get("duration") or 0))
    return rows


def handle(request):
    op = request.get("op")
    if op in ("resolve", "lookup") and yt_dlp is None:
        raise RuntimeError("yt_dlp unavailable")
    if op == "resolve":
        return stream_link(request["video"])
    if op == "lookup":
        return flat_listing(request["url"], request.get("limit", 20))
    if op == "catalog":
        return listing(request["req"])
    raise RuntimeError("unknown op " + str(op))


def reply(message):
    line = json.dumps(message)
    with out_lock:
        sys.stdout.write(line + "\n")
        sys.stdout.flush()


def serve(request):
    try:
        reply(dict(id=request.get("id"), ok=True, result=handle(request)))
    except Exception as error:  # Report every failure; the player decides what to retry.
        reply(dict(id=request.get("id"), ok=False, error=str(error)[:300] or type(error).__name__))


def main():
    try:
        import ytmusicapi  # noqa: F401
        catalog = True
    except ImportError:
        catalog = False
    versions = {}
    for name in ("yt-dlp", "ytmusicapi"):
        try:
            versions[name] = importlib.metadata.version(name)
        except Exception:
            pass
    reply(dict(hello=True, ytdlp=yt_dlp is not None, catalog=catalog, versions=versions))
    with ThreadPoolExecutor(max_workers=6) as pool:
        for line in sys.stdin:
            try:
                request = json.loads(line)
            except ValueError:
                continue
            pool.submit(serve, request)


main()
