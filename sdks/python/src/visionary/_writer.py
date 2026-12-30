from __future__ import annotations

import logging
import queue
import threading
import time
from typing import Any, Dict, List, NamedTuple, Optional, Tuple

from . import _spans
from ._entry import Entry, clip_login, format_ts
from ._errors import ErrorEvent
from ._profiler import Profile
from ._push import RETRY_FOR, retry_wait
from ._redact import Redactor, error_fields
from ._spans import Span
from ._storage import PURGE_CHUNK, Backend

_STOP = object()

# D1 takes 50 statements a call
D1_BATCH = 50
SQL_BATCH = 500
MAX_SQL_BATCH = 2000
# Batches written at once on PostgreSQL, MySQL and when pushing, SQLite and D1 take one
PARALLEL_FLUSHES = 4


class WriterStats(NamedTuple):
    """Rows queued, written and dropped (queue full or failed writes) since start"""

    queued: int = 0
    written: int = 0
    dropped: int = 0


class Schema:
    """Creates a table on first use and retries on later writes until it works,
    so a database that is down at startup doesn't leave the table missing."""

    def __init__(self, backend: Backend, table: str, logger: logging.Logger) -> None:
        self._backend = backend
        self._table = table
        self._logger = logger
        self.ready = False
        self._reported = False

    def ensure(self) -> None:
        if self.ready:
            return
        try:
            self._backend.create_schema(self._table)
            self.ready = True
        except Exception as e:
            # Once until it works; the failed writes that follow are logged anyway.
            if not self._reported:
                self._reported = True
                self._logger.error("visionary: create %s schema failed (will retry): %s", self._table, e)


class Release:
    """The releases row written once at start."""

    __slots__ = ("created_at", "sdk_version", "runtime")

    def __init__(self, created_at: float, sdk_version: str, runtime: str) -> None:
        self.created_at = created_at
        self.sdk_version = sdk_version
        self.runtime = runtime


class RequestWriter:
    """One background thread that batches api_logs rows and the telemetry
    rows (spans, errors, releases) next to them."""

    _THREAD = "visionary-requests"
    _WHAT = "request"

    def __init__(self, cfg: Any, backend: Backend, logger: logging.Logger, instance: str,
                 runtime: str = "") -> None:
        self._cfg = cfg
        self._backend = backend
        self._logger = logger
        self._instance = instance
        self._service = cfg.service or None
        self._environment = cfg.environment
        self._version = cfg.version or None
        self._runtime = runtime or None
        self._redact = Redactor(cfg.redact_headers, cfg.redact_fields, cfg.redact_request_fields)
        dialect = getattr(backend, "dialect", "")
        if dialect == "d1":
            self._batch_size = cfg.batch_size if 0 < cfg.batch_size <= D1_BATCH else D1_BATCH
        else:
            self._batch_size = cfg.batch_size if 0 < cfg.batch_size <= MAX_SQL_BATCH else SQL_BATCH
        self._pushing = dialect == "push"
        self._flushers = PARALLEL_FLUSHES if dialect in ("postgres", "mysql", "push") else 1
        self._flush_interval = cfg.flush_interval if cfg.flush_interval > 0 else 3.0
        self._queue_size = cfg.queue_size if cfg.queue_size > 0 else 5000
        self._code_field = cfg.error_code_field or "error.code"
        self._key_field = cfg.error_key_field or "error.key"
        self._schemas = [Schema(backend, "telemetry", logger)]
        self._profiles_ready = False
        if cfg.log_requests:
            self._schemas.insert(0, Schema(backend, "requests", logger))
        self._init_state()

    def _init_state(self) -> None:
        self._queue: "queue.Queue[Any]" = queue.Queue(maxsize=self._queue_size)
        self._dropped = 0
        self._dropped_lock = threading.Lock()
        self._written = 0
        self._lost = 0
        self._stop = threading.Event()
        self._thread: Optional[threading.Thread] = None
        self._work: "queue.Queue[Any]" = queue.Queue()
        self._free = threading.Semaphore(self._flushers)
        self._flush_threads: List[threading.Thread] = []

    def start(self) -> None:
        self._thread = threading.Thread(target=self._run, name=self._THREAD, daemon=True)
        self._thread.start()

    def restart_after_fork(self) -> None:
        self._init_state()
        self.start()

    def log(self, e: Any) -> None:
        """Enqueue an Entry, Span, ErrorEvent, Release or Profile without blocking; a
        full queue drops and counts it."""
        try:
            self._queue.put_nowait(e)
        except queue.Full:
            with self._dropped_lock:
                self._dropped += 1
                self._lost += 1

    def stats(self) -> WriterStats:
        with self._dropped_lock:
            return WriterStats(self._queue.qsize(), self._written, self._lost)

    def close(self, timeout: float) -> bool:
        """Stop and flush; False if the thread was still busy at the timeout."""
        self._stop.set()
        try:
            self._queue.put_nowait(_STOP)
        except queue.Full:
            pass  # the loop checks the event between entries
        if self._thread is not None:
            self._thread.join(timeout)
            if self._thread.is_alive():
                self._logger.warning("visionary: %s log flush timed out; %d pending", self._WHAT, self._queue.qsize())
                return False
        return True

    def _ensure_schemas(self) -> None:
        for schema in self._schemas:
            schema.ensure()

    def _run(self) -> None:
        _spans.mark_internal()
        self._ensure_schemas()
        if self._flushers > 1:
            for i in range(self._flushers):
                t = threading.Thread(target=self._flush_loop, name="%s-%d" % (self._THREAD, i), daemon=True)
                t.start()
                self._flush_threads.append(t)
        try:
            self._loop()
        finally:
            for _ in self._flush_threads:
                self._work.put(None)
            for t in self._flush_threads:
                t.join()

    def _flush_loop(self) -> None:
        _spans.mark_internal()
        while True:
            batch = self._work.get()
            if batch is None:
                return
            try:
                self._write(batch)
            finally:
                self._free.release()

    def _flush(self, batch: List[Any]) -> None:
        if not self._flush_threads:
            self._write(batch)
            return
        self._free.acquire()
        self._work.put(batch)

    def _loop(self) -> None:
        batch: List[Any] = []
        next_flush = time.monotonic() + self._flush_interval
        while True:
            if self._stop.is_set():
                self._drain(batch)
                return
            try:
                item = self._queue.get(timeout=max(0.0, next_flush - time.monotonic()))
            except queue.Empty:
                item = None
            if item is not None and item is not _STOP:
                batch.append(item)
                if len(batch) >= self._batch_size:
                    self._flush(batch)
                    batch = []
            if time.monotonic() >= next_flush:
                if batch:
                    self._flush(batch)
                    batch = []
                self._report_drops()
                next_flush = time.monotonic() + self._flush_interval

    def _drain(self, batch: List[Any]) -> None:
        while True:
            try:
                item = self._queue.get_nowait()
            except queue.Empty:
                break
            if item is _STOP:
                continue
            batch.append(item)
            if len(batch) >= self._batch_size:
                self._flush(batch)
                batch = []
        if batch:
            self._flush(batch)
        self._report_drops()

    def _report_drops(self) -> None:
        with self._dropped_lock:
            n, self._dropped = self._dropped, 0
        if n:
            self._logger.warning("visionary: %s queue full; %d entries dropped", self._WHAT, n)

    def _write(self, batch: List[Any]) -> None:
        profiles = [p for p in batch if isinstance(p, Profile)]
        if profiles:
            # On their own: the server creates profiles, and a write that fails
            # there must not take request rows down with it.
            batch = [e for e in batch if not isinstance(e, Profile)]
            self._write_profiles(profiles)
            if not batch:
                return
        try:
            groups = self._rows(batch)
        except Exception:
            self._logger.exception("visionary: building %s rows failed; %d entries dropped", self._WHAT, len(batch))
            self._count(0, len(batch))
            return
        rows = sum(len(r) for _, r in groups)
        err: Optional[Exception] = None
        # Pushing retries for a minute, so a restart of the Visionary server loses nothing
        deadline = time.monotonic() + RETRY_FOR
        attempt = 0
        while True:
            attempt += 1
            self._ensure_schemas()
            try:
                self._backend.insert_many(groups)
                self._count(rows, 0)
                return
            except Exception as e:
                err = e
            if self._pushing:
                wait = retry_wait(err, attempt)
                if wait is None or time.monotonic() + wait > deadline:
                    break
            elif attempt < 3:
                wait = attempt
            else:
                break
            time.sleep(wait)
        self._count(0, rows)
        self._logger.error("visionary: %s batch write failed; %d entries dropped: %s", self._WHAT, len(batch), err)

    def _count(self, written: int, lost: int) -> None:
        with self._dropped_lock:
            self._written += written
            self._lost += lost

    def _write_profiles(self, profiles: List[Profile]) -> None:
        try:
            if not self._profiles_ready:
                self._backend.create_schema("profiles")  # an older table gains environment
            self._backend.insert("profiles", [self._profile_row(p) for p in profiles])
            self._profiles_ready = True
        except Exception as e:
            self._logger.warning("visionary: writing %d CPU profile(s) failed: %s", len(profiles), e)

    def _profile_row(self, p: Profile) -> Tuple[Any, ...]:
        return (format_ts(p.created_at), self._service, self._environment, self._instance, self._version, "python",
                p.duration_ms, p.samples, p.routes, p.folded)

    def _rows(self, batch: List[Any]) -> List[Tuple[str, List[Tuple[Any, ...]]]]:
        entries = [e for e in batch if isinstance(e, Entry)]
        users = self._lookup_users(entries)
        requests, spans, errors, releases = [], [], [], []
        for item in batch:
            if isinstance(item, Entry):
                requests.append(self._row(item, users))
                spans.extend(self._span_row(sp, item.request_id) for sp in item.spans)
            elif isinstance(item, Span):
                spans.append(self._span_row(item, item.request_id))
            elif isinstance(item, ErrorEvent):
                errors.append(self._error_row(item))
            elif isinstance(item, Release):
                releases.append(self._release_row(item))
        return [("requests", requests), ("spans", spans), ("errors", errors), ("releases", releases)]

    def _span_row(self, sp: Span, request_id: Optional[str]) -> Tuple[Any, ...]:
        return (
            format_ts(sp.started_at), request_id or None, self._service, self._instance,
            sp.kind, sp.name, sp.target, sp.detail, sp.offset_ms, sp.duration_ms,
            sp.status, sp.error, sp.row_count,
            self._environment, sp.trace_id or None, sp.span_id or None, sp.parent_span_id or None,
        )

    def _error_row(self, ev: ErrorEvent) -> Tuple[Any, ...]:
        return (
            format_ts(ev.created_at), self._service, self._environment, self._instance, self._version,
            ev.request_id, ev.method, ev.route, ev.path, ev.user_id,
            ev.type, ev.message or None, ev.stack or None, ev.fingerprint, ev.handled, self._runtime,
        )

    def _release_row(self, r: Release) -> Tuple[Any, ...]:
        return (format_ts(r.created_at), self._service, self._environment, self._instance, self._version,
                "python", r.sdk_version, r.runtime or None)

    def _lookup_users(self, batch: List[Entry]) -> Dict[str, Tuple[str, str]]:
        out: Dict[str, Tuple[str, str]] = {}
        lookup = self._cfg.lookup_user
        if lookup is None:
            return out
        for e in batch:
            uid = e.user_id
            if not uid or (e.user_handle and e.user_role) or uid in out:
                continue
            try:
                found = lookup(uid)
            except Exception as ex:
                self._logger.warning("visionary: lookup_user(%r) failed: %s", uid, ex)
                found = None
            if found:
                handle, role = found
                out[uid] = (handle or "", role or "")
            else:
                out[uid] = ("", "")
        return out

    def _row(self, e: Entry, users: Dict[str, Tuple[str, str]]) -> Tuple[Any, ...]:
        handle, role = e.user_handle, e.user_role
        if e.user_id in users:
            found_handle, found_role = users[e.user_id]
            handle = handle or found_handle
            role = role or found_role
        code = key = ""
        if e.status >= 400:
            code, key = error_fields(e.response_body, self._code_field, self._key_field)
        req_body = resp_body = ""
        if self._cfg.capture_bodies:
            req_body = self._redact.request_body(e.request_body, e.request_content_type)
            resp_body = self._redact.response_body(e.response_body)
        return (
            e.request_id,
            format_ts(e.started_at),
            e.method,
            e.path,
            e.route or None,
            e.query or None,
            int(e.status),
            round(e.duration * 1000.0, 3),
            e.ip or None,
            e.user_agent or None,
            e.user_id or None,
            handle or None,
            role or None,
            self._redact.headers(e.headers) or None,
            e.request_content_type or None,
            req_body or None,
            1 if e.request_truncated else 0,
            int(e.request_size),
            e.response_content_type or None,
            resp_body or None,
            1 if e.response_truncated else 0,
            int(e.response_size),
            code or None,
            key or None,
            self._service,
            self._environment,
            self._version,
            e.db_count,
            None if e.db_ms is None else round(e.db_ms, 3),
            e.http_count,
            None if e.http_ms is None else round(e.http_ms, 3),
            clip_login(e.login_account) or None,
            e.trace_id or None,
            e.span_id or None,
            e.parent_span_id or None,
        )


class Retention:
    """Purges expired rows 60 s after start, then every 24 h."""

    def __init__(self, backend: Backend, logger: logging.Logger, tables: Dict[str, int]) -> None:
        self._backend = backend
        self._logger = logger
        self._tables = {t: d for t, d in tables.items() if d > 0}
        self._init_state()

    def _init_state(self) -> None:
        self._stop = threading.Event()
        self._thread: Optional[threading.Thread] = None

    @property
    def needed(self) -> bool:
        return bool(self._tables)

    def start(self) -> None:
        self._thread = threading.Thread(target=self._run, name="visionary-retention", daemon=True)
        self._thread.start()

    def restart_after_fork(self) -> None:
        self._init_state()
        self.start()

    def close(self) -> None:
        self._stop.set()

    def _run(self) -> None:
        _spans.mark_internal()
        wait = 60.0
        while not self._stop.wait(wait):
            for table, days in self._tables.items():
                self.purge(table, days)
            wait = 24 * 3600.0

    def purge(self, table: str, days: int) -> int:
        cutoff = format_ts(time.time() - days * 86400)
        total = 0
        for _ in range(200):
            if self._stop.is_set():
                break
            try:
                n = self._backend.purge(table, cutoff)
            except Exception as e:
                self._logger.error("visionary: retention purge of %s failed after %d rows: %s", table, total, e)
                return total
            total += n
            if n < PURGE_CHUNK:
                break
        if total:
            self._logger.info("visionary: retention purge of %s deleted %d rows older than %s", table, total, cutoff)
        return total
