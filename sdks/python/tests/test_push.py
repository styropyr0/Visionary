"""Pushing rows to the Visionary server (visionary:// URLs)."""

from __future__ import annotations

import gzip
import json
import logging
import os
import sys
import threading
import time
import unittest
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from unittest import mock

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "src"))

from visionary import Agent, Config, from_env  # noqa: E402
from visionary import _logs as L  # noqa: E402
from visionary import _push  # noqa: E402
from visionary._push import PushBackend, PushError, parse_url, retry_wait  # noqa: E402
from visionary._storage import TABLES, StorageError, open_backend  # noqa: E402
from visionary._writer import WriterStats  # noqa: E402
from visionary.integrations.asgi import VisionaryASGIMiddleware  # noqa: E402

quiet = logging.getLogger("visionary.test.push")
quiet.addHandler(logging.NullHandler())
quiet.propagate = False


class PushServer(ThreadingHTTPServer):
    daemon_threads = True

    def __init__(self):
        super().__init__(("127.0.0.1", 0), Handler)
        self.lock = threading.Lock()
        self.requests, self.bodies, self.fail = [], [], []
        self.headers, self.answers = {}, {}
        self.delay = 0.0
        self.busy = self.most = 0
        threading.Thread(target=self.serve_forever, kwargs={"poll_interval": 0.02}, daemon=True).start()

    def url(self, extra=""):
        return "visionary://vis_secret@127.0.0.1:%d%s" % (self.server_port, extra)

    def tables(self):
        """Rows per table as dicts, over all requests."""
        out = {}
        for body in self.bodies:
            for t in json.loads(body)["tables"]:
                out.setdefault(t["table"], []).extend(dict(zip(t["columns"], r)) for r in t["rows"])
        return out


class Handler(BaseHTTPRequestHandler):
    def _serve(self):
        s = self.server
        raw = self.rfile.read(int(self.headers.get("Content-Length") or 0))
        path = self.path.replace(_push.PATH, "", 1)
        with s.lock:
            s.busy += 1
            s.most = max(s.most, s.busy)
            s.headers = self.headers
            s.requests.append(self.command + " " + path)
            if raw:
                s.bodies.append(gzip.decompress(raw).decode())
            status, extra = 200, {}
            if s.fail and path == "/rows":
                status, extra = s.fail.pop(0)
        time.sleep(s.delay)
        answer = {"error": "No"}
        if status == 200:
            answer = s.answers.get(path.split("?")[0], {"written": 1, "rejected": 0})
        data = answer if isinstance(answer, bytes) else json.dumps(answer).encode()
        with s.lock:
            s.busy -= 1
        self.send_response(status)
        for k, v in extra.items():
            self.send_header(k, v)
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    do_GET = do_POST = _serve

    def log_message(self, *args):
        pass


class PushURLTest(unittest.TestCase):
    def test_valid(self):
        for raw, want in {
            "visionary://vis_k@vis.example.com": "https://vis.example.com",
            "visionary://vis_k@vis.example.com:8443/base/": "https://vis.example.com:8443/base",
            "visionary://vis_k@localhost:8090?environment=stage": "http://localhost:8090",
            "visionary://vis_k@app.localhost:8090": "http://app.localhost:8090",
            "visionary://vis_k@127.0.0.1:8090": "http://127.0.0.1:8090",
            "visionary://vis_k@[::1]:8090": "http://[::1]:8090",
            "visionary://vis_k@visionary:8090?tls=off": "http://visionary:8090",
            "visionary://vis_k@localhost:8090?tls=on": "https://localhost:8090",
            "VISIONARY://vis_k@localhost.example.com?environment=eu&unknown=yes": "https://localhost.example.com",
        }.items():
            base, key, _, _ = parse_url(raw)
            self.assertEqual((base, key), (want + "/api/ingest/push", "vis_k"), raw)
        self.assertEqual(parse_url("visionary://k@h?environment=Stage")[2], "stage")
        self.assertIsInstance(open_backend(Config(database_url=" VISIONARY://k@h ")), PushBackend)

    def test_invalid_never_shows_the_key(self):
        for raw in ("visionary://", "visionary://host", "visionary://vis_secret@", "visionary://vis_secret@h:port",
                    "visionary://vis_secret@h?tls=maybe", "visionary://vis_secret@h?environment=pre%20prod",
                    "visionary://vis_secret%0a@h", "visionary://vis_secret@h h", "visionary://vis_secret@[::1"):
            with self.assertRaises(StorageError, msg=raw) as cm:
                open_backend(Config(database_url=raw))
            self.assertNotIn("vis_secret", str(cm.exception))
            with self.assertLogs("visionary", "WARNING") as logs:
                self.assertFalse(Agent(Config(database_url=raw, environment="production")).enabled)
            self.assertNotIn("vis_secret", "".join(logs.output))


class RetryTest(unittest.TestCase):
    def test_which_failures(self):
        for status, again in {400: False, 401: False, 413: False, 301: False, 404: False,
                              408: True, 429: True, 502: True, 503: True}.items():
            self.assertEqual(retry_wait(PushError(status, ""), 1) is not None, again, status)

    def test_waits(self):
        down = PushError(0, "connection refused")
        self.assertEqual([retry_wait(down, n) for n in range(1, 7)], [1, 2, 4, 8, 10, 10])
        self.assertEqual(retry_wait(PushError(429, "", 5), 1), 5)
        self.assertEqual(retry_wait(PushError(503, "", 500), 1), 30)


class PushTest(unittest.TestCase):
    def setUp(self):
        self.server = PushServer()
        self.backend = PushBackend(self.server.url())

    def tearDown(self):
        self.server.shutdown()
        self.server.server_close()

    def test_body(self):
        with mock.patch.dict(TABLES, {"spans": ("spans", ["a", "b"]), "errors": ("errors", ["a"])}):
            self.backend.insert_many([("spans", [("x", 1), (None, 2.5), (float("nan"), float("inf"))]),
                                      ("logs", []), ("errors", [("e\u00e9",)])])
        self.assertEqual(len(self.server.bodies), 1)
        self.assertEqual(json.loads(self.server.bodies[0]), {"tables": [
            {"table": "spans", "columns": ["a", "b"], "rows": [["x", 1], [None, 2.5], [None, None]]},
            {"table": "errors", "columns": ["a"], "rows": [["e\u00e9"]]}]})
        self.assertEqual(self.server.headers["Authorization"], "Bearer vis_secret")
        self.assertEqual(self.server.headers["Content-Type"], "application/json")

    def test_splits_large_batches(self):
        big = "a" * (1500 << 10)
        with mock.patch.dict(TABLES, {"logs": ("app_logs", ["m"])}):
            self.backend.insert("logs", [(big,)] * 5)
            self.assertEqual(len(self.server.bodies), 3)
            self.assertTrue(all(len(b) <= _push.MAX_JSON + 1000 for b in self.server.bodies))
            self.assertEqual(len(self.server.tables()["app_logs"]), 5)
            self.server.bodies.clear()
            self.backend.insert("logs", [("x",), ("a" * (5 << 20),), ("y",)])
            self.assertEqual(len(self.server.bodies), 3)

    def test_settings(self):
        self.server.answers["/settings"] = {"settings": [["requests.skip", "[]"]]}
        self.assertEqual(self.backend.read_settings("requests"), [("requests.skip", "[]")])
        self.assertEqual(self.backend.read_setting("ratelimit.version"), "[]")
        self.server.answers["/settings"] = {"settings": []}
        self.assertIsNone(self.backend.read_setting("ratelimit.version"))
        self.assertEqual(self.server.requests[:2],
                         ["GET /settings?prefix=requests.", "GET /settings?name=ratelimit.version"])

    def test_localhost_is_quick(self):
        began = time.monotonic()
        PushBackend(self.server.url().replace("127.0.0.1", "localhost")).read_settings()
        self.assertLess(time.monotonic() - began, 1.5)

    def test_schema_and_purge_do_nothing(self):
        self.backend.create_schema("requests")
        self.assertEqual(self.backend.purge("spans", "x"), 0)
        self.assertEqual(self.server.requests, [])
        agent = Agent(Config(database_url=self.server.url("?environment=stage"), log_retention_days=3))
        self.assertFalse(agent._retention.needed)

    def test_failures(self):
        def fails(status, headers=None):
            self.server.fail = [(status, headers or {})]
            with self.assertRaises(PushError) as cm:
                self.backend.insert("releases", [("t",) * 8])
            self.assertNotIn("vis_secret", str(cm.exception))
            return cm.exception

        self.assertEqual(str(fails(401)), "visionary push: status 401: No")
        self.assertEqual(fails(429, {"Retry-After": "7"}).retry_after, 7)
        before = len(self.server.requests)
        for status in (301, 302, 303, 307, 308):
            e = fails(status, {"Location": "http://127.0.0.1:%d/elsewhere" % self.server.server_port})
            self.assertEqual(e.status, status)
            self.assertIn("redirects", str(e))
        self.assertEqual(len(self.server.requests), before + 5)
        self.server.answers["/rows"] = b"<html>"
        self.assertEqual(fails(200).status, 404)

    def test_no_server(self):
        port = self.server.server_port
        self.server.shutdown()
        self.server.server_close()
        with mock.patch.object(_push, "TIMEOUT", 0.3), self.assertRaises(PushError) as cm:
            PushBackend("visionary://vis_secret@127.0.0.1:%d" % port).read_settings()
        self.assertEqual(cm.exception.status, 0)
        self.assertNotIn("vis_secret", str(cm.exception))

    def test_warns_once_about_rejected_rows(self):
        self.server.answers["/rows"] = {"written": 0, "rejected": 2}
        with self.assertLogs("visionary", "WARNING") as logs:
            for _ in range(3):
                self.backend.insert("releases", [("t",) * 8])
        self.assertEqual(len(logs.output), 1)

    def test_writer_flushes_in_parallel(self):
        self.server.delay = 0.05
        w = L.LogWriter(Config(batch_size=10, environment="stage"), self.backend, quiet, "i-1", queue_size=10000)
        self.assertEqual(w._flushers, 4)
        self.assertEqual(L.LogWriter(Config(), self.backend, quiet, "i")._batch_size, 500)
        w.start()
        for i in range(200):
            w.log(L.LogLine(time.time(), L.INFO, "line %d" % i))
        self.assertTrue(w.close(10))
        self.assertEqual(w.stats(), WriterStats(0, 200, 0))
        self.assertEqual(len({r["message"] for r in self.server.tables()["app_logs"]}), 200)
        self.assertGreater(self.server.most, 1)
        self.assertLessEqual(self.server.most, 4)

    def write(self, fail):
        """Write one line against a clock that only sleep() moves."""
        self.server.fail = fail
        clock, slept = [1000.0], []

        def sleep(s):
            slept.append(s)
            clock[0] += s

        w = L.LogWriter(Config(environment="stage"), self.backend, quiet, "i-1")
        with mock.patch("visionary._writer.time") as t:
            t.sleep, t.monotonic = sleep, lambda: clock[0]
            w._write([L.LogLine(time.time(), L.INFO, "hello")])
        return w.stats(), slept

    def test_writer_retries(self):
        self.assertEqual(self.write([(503, {}), (429, {"Retry-After": "5"}), (502, {}), (500, {})]),
                         (WriterStats(0, 1, 0), [1, 5, 4, 8]))
        self.assertEqual(len(set(self.server.bodies)), 1, "a retry sends the same bytes")
        self.assertEqual(len(self.server.bodies), 5)

        stats, slept = self.write([(503, {})] * 50)
        self.assertEqual((stats, slept), (WriterStats(0, 0, 1), [1, 2, 4, 8, 10, 10, 10, 10]))
        self.assertEqual(self.write([(401, {})]), (WriterStats(0, 0, 1), []))

    def test_agent(self):
        env = {"VISIONARY_ENVIRONMENT": "production", "VISIONARY_DATABASE_URL": self.server.url("?environment=stage"),
               "VISIONARY_SYSTEM_METRICS": "false", "VISIONARY_PROFILE": "false", "VISIONARY_PACKAGES": "false",
               "VISIONARY_INSTRUMENT_HTTP": "true"}
        self.server.answers["/settings"] = {"settings": []}
        self.server.fail = [(503, {})]
        agent = Agent(from_env(env)).start()
        self.assertEqual(agent.config.environment, "stage")

        async def app(scope, receive, send):
            await send({"type": "http.response.start", "status": 201, "headers": []})
            await send({"type": "http.response.body", "body": b"ok"})

        async def receive():
            return {"type": "http.request", "body": b""}

        async def send(message):
            pass

        import asyncio

        scope = {"type": "http", "method": "GET", "path": "/things", "query_string": b"", "headers": [],
                 "client": ("127.0.0.1", 1)}
        asyncio.run(VisionaryASGIMiddleware(app, agent=agent)(scope, receive, send))
        agent.close(15)
        self.assertEqual(agent.writer_stats(), WriterStats(0, 1, 0))
        tables = self.server.tables()
        self.assertEqual({(r["path"], r["environment"]) for r in tables["api_logs"]}, {("/things", "stage")})
        self.assertNotIn("spans", tables, "the SDK's own calls are not recorded")


if __name__ == "__main__":
    unittest.main()
