"""Pushing over HTTP: a visionary:// URL sends rows to the Visionary server
instead of a database (SPEC "Pushing over HTTP")."""

from __future__ import annotations

import gzip
import http.client
import ipaddress
import json
import logging
import math
import re
import socket
import threading
import urllib.error
import urllib.request
from typing import Any, Dict, List, Optional, Tuple
from urllib.parse import parse_qs, quote, unquote, urlencode, urlsplit

from ._config import normalize_environment
from ._storage import TABLES, Backend, StorageError

logger = logging.getLogger("visionary")

PATH = "/api/ingest/push"
# Splits a batch into requests; the server takes 16 MB
MAX_JSON = 4 << 20
TIMEOUT = 30.0
RETRY_FOR = 60.0
_MAX_REPLY = 4 << 20

_BAD_URL = ("visionary: the visionary:// URL is not valid; copy it again from Settings -> API keys "
            "(visionary://KEY@host?environment=production)")


class PushError(Exception):
    """The server's answer when it is not 200, or status 0 when there was none."""

    def __init__(self, status: int, message: str, retry_after: float = 0.0) -> None:
        super().__init__("visionary push: status %d: %s" % (status, message) if status
                         else "visionary push: %s" % message)
        self.status = status
        self.retry_after = retry_after


def is_push_url(url: str) -> bool:
    return url.strip().lower().startswith("visionary://")


def parse_url(raw: str) -> Tuple[str, str, str, bool]:
    """(base URL, key, environment or "", whether the host is this machine).
    Errors never repeat the URL, which holds the key."""
    raw = raw.strip()
    try:
        u = urlsplit(raw)
        u.port  # raises when it is not a number
        host, key = u.hostname or "", unquote(u.username or "")
    except ValueError:
        raise StorageError(_BAD_URL) from None
    if not host or not re.fullmatch(r"[!-~]+", key) or re.search(r"[\x00-\x20\x7f]", raw):
        raise StorageError(_BAD_URL)
    query = parse_qs(u.query)
    local = _loopback(host)
    scheme = "http" if local else "https"
    tls = query.get("tls", [""])[0].lower()
    if tls in ("off", "false", "0"):
        scheme = "http"
    elif tls in ("on", "true", "1"):
        scheme = "https"
    elif tls:
        raise StorageError("visionary: tls in the visionary:// URL must be on or off")
    environment = query.get("environment", [""])[0]
    if environment:
        environment = normalize_environment(environment)
        if not environment:
            raise StorageError("visionary: the environment in the visionary:// URL is not a valid name")
    path = quote(u.path.rstrip("/"), safe="/%!$&'()*+,;=:@~")
    return "%s://%s%s%s" % (scheme, u.netloc.rpartition("@")[2], path, PATH), key, environment, local


def _loopback(host: str) -> bool:
    if host == "localhost" or host.endswith(".localhost"):
        return True
    try:
        return ipaddress.ip_address(host).is_loopback
    except ValueError:
        return False


def retry_wait(err: Optional[Exception], attempt: int) -> Optional[float]:
    """Seconds to wait before sending again, None when that would not help."""
    wait = float(min(1 << min(attempt - 1, 4), 10))
    if isinstance(err, PushError) and err.status:
        if err.status not in (408, 429) and err.status < 500:
            return None
        wait = max(wait, min(err.retry_after, 30.0))
    return wait


class _NoRedirect(urllib.request.HTTPRedirectHandler):
    """A redirect would turn the POST into a GET, or take the key elsewhere."""

    def http_error_302(self, req: Any, fp: Any, code: int, msg: str, headers: Any) -> None:
        return None

    http_error_301 = http_error_303 = http_error_307 = http_error_308 = http_error_302


class _LocalConnection(http.client.HTTPConnection):
    """Tries IPv4 first: on Windows a refused ::1 costs 2 s, on every request."""

    def connect(self) -> None:
        try:
            self.sock = socket.create_connection(("127.0.0.1", self.port), self.timeout)
        except OSError:
            self.sock = socket.create_connection((self.host, self.port), self.timeout)
        self.sock.setsockopt(socket.IPPROTO_TCP, socket.TCP_NODELAY, 1)


class _LocalHandler(urllib.request.HTTPHandler):
    def http_open(self, req: Any) -> Any:
        name = urlsplit("//" + req.host).hostname or ""
        return self.do_open(_LocalConnection if name.endswith("localhost") else http.client.HTTPConnection, req)


class PushBackend(Backend):
    """The server creates and migrates the tables and deletes old rows itself."""

    dialect = "push"

    def __init__(self, url: str) -> None:
        self._base, self._key, self.environment, local = parse_url(url)
        handlers: List[Any] = [_NoRedirect()]
        if local:
            handlers += [urllib.request.ProxyHandler({}), _LocalHandler()]
        # Its own opener: the app may have installed a default one
        self._opener = urllib.request.build_opener(*handlers)
        self.after_fork()
        self._warned = False

    def after_fork(self) -> None:
        self._lock = threading.Lock()

    def create_schema(self, table: str) -> None:
        pass

    def purge(self, table: str, cutoff: str) -> int:
        return 0

    def insert_many(self, groups: List[Tuple[str, List[Tuple[Any, ...]]]]) -> None:
        tables: List[Tuple[str, List[str]]] = []
        size = 0
        for table, rows in groups:
            name, cols = TABLES[table]
            head = '{"table":%s,"columns":%s,"rows":[' % (_json(name), _json(cols))
            out: Optional[List[str]] = None
            for row in rows:
                text = _json([_value(v) for v in row])
                if size and size + len(text) > MAX_JSON:
                    self._send(tables)
                    tables, size, out = [], 0, None
                if out is None:
                    out = []
                    tables.append((head, out))
                out.append(text)
                size += len(text) + 1
        if tables:
            self._send(tables)

    def _send(self, tables: List[Tuple[str, List[str]]]) -> None:
        body = '{"tables":[%s]}' % ",".join(head + ",".join(rows) + "]}" for head, rows in tables)
        rejected = self._call("/rows", body).get("rejected")
        if not isinstance(rejected, int) or rejected <= 0:
            return
        with self._lock:
            warned, self._warned = self._warned, True
        if not warned:
            logger.warning("visionary: the server did not take every row; it may be older than this SDK "
                           "(rejected=%d)", rejected)

    def read_settings(self, prefix: str = "profile") -> List[Tuple[str, str]]:
        return self._settings(prefix=prefix + ".")

    def read_setting(self, name: str) -> Optional[str]:
        rows = self._settings(name=name)
        return rows[0][1] if rows else None

    def _settings(self, **by: str) -> List[Tuple[str, str]]:
        rows = self._call("/settings?" + urlencode(by)).get("settings") or []
        return [(str(r[0]), "" if r[1] is None else str(r[1])) for r in rows if len(r) >= 2]

    def _call(self, path: str, body: Optional[str] = None) -> Dict[str, Any]:
        headers = {"Authorization": "Bearer " + self._key, "User-Agent": "visionary-sdk-python"}
        data = None
        if body is not None:
            data = gzip.compress(body.encode("utf-8"), 1)
            headers["Content-Type"] = "application/json"
            headers["Content-Encoding"] = "gzip"
        req = urllib.request.Request(self._base + path, data=data, headers=headers,
                                     method="GET" if data is None else "POST")
        try:
            try:
                resp = self._opener.open(req, timeout=TIMEOUT)
            except urllib.error.HTTPError as e:
                resp = e
            with resp:
                status, retry_after = resp.code, resp.headers.get("Retry-After") or ""
                raw = resp.read(_MAX_REPLY)
        except (OSError, http.client.HTTPException, ValueError) as e:
            raise PushError(0, str(getattr(e, "reason", "") or e or type(e).__name__)) from None
        try:
            answer = json.loads(raw)
        except ValueError:
            answer = None
        if status == 200:
            if isinstance(answer, dict):
                return answer
            raise PushError(404, "the answer is not from a Visionary server with data push; check the host in the "
                                 "URL and the server's version")
        message = answer.get("error") if isinstance(answer, dict) else None
        if 300 <= status < 400:
            message = "the server redirects; use the address it redirects to in the visionary:// URL"
        raise PushError(status, str(message or http.client.responses.get(status, "")),
                        float(retry_after) if re.fullmatch(r"[0-9]{1,9}", retry_after) else 0.0)


def _json(v: Any) -> str:
    return json.dumps(v, separators=(",", ":"), default=str)


def _value(v: Any) -> Any:
    """JSON has no form for NaN and infinities."""
    return None if isinstance(v, float) and not math.isfinite(v) else v
