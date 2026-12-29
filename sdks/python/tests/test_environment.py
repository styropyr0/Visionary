"""Tests for the environment (SPEC "The environment")

Run from sdks/python:  python -m unittest discover -s tests -v
"""

from __future__ import annotations

import logging
import os
import sqlite3
import sys
import tempfile
import threading
import unittest
from contextlib import closing
from types import SimpleNamespace

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "src"))

from visionary import _agent as A  # noqa: E402
from visionary import _errors, _logs, _metrics, _packages, _ratelimit, _system  # noqa: E402
from visionary._agent import Agent  # noqa: E402
from visionary._config import Config, from_env, normalize_environment  # noqa: E402
from visionary._entry import Entry  # noqa: E402
from visionary._profiler import Profile  # noqa: E402
from visionary._spans import Span  # noqa: E402
from visionary._storage import (  # noqa: E402
    PROFILE_COLUMNS, RATE_LIMIT_COLUMNS, TABLES, SQLBackend, missing_column_statements, schema_statements,
)
from visionary._writer import Release, RequestWriter  # noqa: E402

quiet = logging.getLogger("visionary.test")
quiet.addHandler(logging.NullHandler())
quiet.propagate = False

GROUPS = ("requests", "system", "telemetry", "logs", "metrics")
SDK_TABLES = ("api_logs", "system_metrics", "spans", "errors", "releases", "app_packages", "app_logs", "metrics")
SERVER_TABLES = {"profiles": PROFILE_COLUMNS, "rate_limit_events": RATE_LIMIT_COLUMNS}


def columns(conn, table):
    return [r[1] for r in conn.execute("PRAGMA table_info(%s)" % table)]


def server_ddl(table, cols):
    return "CREATE TABLE %s (id INTEGER PRIMARY KEY, %s)" % (table, ", ".join("%s TEXT" % c for c in cols))


class NormalizeTest(unittest.TestCase):
    def test_normalize(self):
        for raw, want in [
            ("production", "production"), (" Production ", "production"), ("STAGE", "stage"),
            ("pr-12.eu_1", "pr-12.eu_1"), ("9", "9"), ("a" * 63, "a" * 63),
            ("", ""), (None, ""), ("   ", ""), ("pre prod", ""), ("-x", ""), (".x", ""), ("_x", ""),
            ("a" * 64, ""), ("prod/eu", ""), ("prod\n", "prod"), ("pröd", ""),
        ]:
            self.assertEqual(normalize_environment(raw), want, repr(raw))

    def test_from_env(self):
        self.assertEqual(from_env({"VISIONARY_ENVIRONMENT": " Stage "}).environment, "Stage")
        self.assertEqual(from_env({"ENV": "production", "ENVIRONMENT": "production"}).environment, "")
        self.assertEqual(Config().environment, "")


class MissingTest(unittest.TestCase):
    def agent(self, path, **kw):
        cfg = Config(database_url="sqlite:///" + path.replace("\\", "/"), **kw)
        with self.assertLogs("visionary", logging.WARNING) as logs:
            agent = Agent(cfg)
        return agent, logs.output

    def test_collection_is_off(self):
        for environment in ("", "pre prod", "-x", "a" * 64):
            with tempfile.TemporaryDirectory() as d:
                path = os.path.join(d, "v.db")
                agent, warnings = self.agent(path, environment=environment, version="v1")
                self.assertEqual(warnings, [
                    "WARNING:visionary:visionary: no environment set (set VISIONARY_ENVIRONMENT or "
                    "Config.environment, for example production or stage: lowercase letters, digits, dots, dashes "
                    "and underscores, 63 characters at most); collection is off"])
                threads = threading.active_count()
                self.assertFalse(agent.enabled)
                self.assertIs(agent.start(), agent)
                self.assertEqual(threading.active_count(), threads)
                self.assertFalse(agent.should_log("/api/x"))
                agent.record(Entry())
                agent.capture_error(ValueError("x"), True)
                self.assertIsNone(agent.new_trace("r", 0.0))
                self.assertIsNone(agent.rate_limits)
                self.assertIsNone(agent.logs)
                self.assertEqual(tuple(agent.writer_stats()), (0, 0, 0))
                agent.close()
                self.assertFalse(os.path.exists(path))

    def test_database_is_checked_first(self):
        with self.assertLogs("visionary", logging.WARNING) as logs:
            agent = Agent(Config())
        self.assertEqual(len(logs.output), 1)
        self.assertIn("no database configured", logs.output[0])
        self.assertNotIn("VISIONARY_ENVIRONMENT", logs.output[0])
        self.assertFalse(agent.enabled)

    def test_value_is_normalized(self):
        with tempfile.TemporaryDirectory() as d:
            cfg = Config(database_url="sqlite:///" + os.path.join(d, "v.db").replace("\\", "/"),
                         environment=" Production ", system_metrics=False)
            agent = Agent(cfg)
            self.assertTrue(agent.enabled)
            self.assertEqual(agent.config.environment, "production")
            self.assertEqual(agent._requests._environment, "production")
            agent.close()

    def test_init_never_raises(self):
        self.addCleanup(setattr, A, "_default", A._default)
        A._default = None
        with tempfile.TemporaryDirectory() as d:
            cfg = Config(database_url="sqlite:///" + os.path.join(d, "v.db").replace("\\", "/"))
            with self.assertLogs("visionary", logging.WARNING) as logs:
                agent = A.init(cfg)
            self.assertEqual(len(logs.output), 1)
            self.assertFalse(agent.enabled)


class RowsTest(unittest.TestCase):
    def rows(self, backend):
        """One row for every table the SDK writes, from its own builder."""
        cfg = Config(service="api", environment="stage", version="v1")
        w = RequestWriter(cfg, backend, quiet, "i-1", "CPython 3")
        entry = Entry()
        entry.request_id, entry.method, entry.path = "r1", "GET", "/x"
        entry.spans = [Span(None, None, "db", "SELECT 1", "postgresql/shop", None)]
        groups = dict(w._rows([entry, Span(None, None, "http", "GET", None, None),
                               _errors.build(ValueError("boom"), True), Release(0.0, "1.0", "CPython 3")]))
        groups["profiles"] = [w._profile_row(Profile(0.0, 1.0, 2, "{}", "main 2\n"))]
        groups["logs"] = [_logs.LogWriter(cfg, backend, quiet, "i-1").row(_logs.LogLine(0.0, _logs.INFO, "hi"))]
        series = SimpleNamespace(name="orders", kind="counter", unit="", labels="{}", id="abc")
        metrics = _metrics.MetricsWriter(cfg, backend, quiet, "i-1")
        groups["metrics"] = [metrics.row(_metrics.MetricRow(0.0, series, 1.0))]
        groups["packages"] = _packages.package_rows([("Flask", "3.0.3")], "t", "api", "stage", "i-1", "v1")
        event = _ratelimit.Event(created_at=0.0, rule_id="b", rule_name="b", outcome="blocked")
        groups["ratelimit"] = _ratelimit.RateLimits(backend, quiet, "api", "stage", "i-1", []).rows([event])
        recorder = _system.Recorder(cfg, "i-1", backend, _system.HttpCounters(), quiet)
        recorder._prime()
        groups["system"] = [recorder.sample()]
        return groups

    def test_every_row_carries_it(self):
        with tempfile.TemporaryDirectory() as d:
            path = os.path.join(d, "v.db")
            backend = SQLBackend("sqlite", lambda: sqlite3.connect(path))
            groups = self.rows(backend)
            self.assertEqual(set(groups), set(TABLES))
            self.assertEqual(len(groups["spans"]), 2)
            for key, rows in groups.items():
                cols = TABLES[key][1]
                self.assertEqual(cols.index("environment"), cols.index("service") + 1 if key != "spans" else 13, key)
                for row in rows:
                    self.assertEqual(len(row), len(cols), key)
                    self.assertEqual(row[cols.index("environment")], "stage", key)
            for group in GROUPS:
                backend.create_schema(group)
            with closing(sqlite3.connect(path)) as conn, conn:
                for table, cols in SERVER_TABLES.items():
                    conn.execute(server_ddl(table, cols))
            backend.insert_many(list(groups.items()))
            backend.close()
            with closing(sqlite3.connect(path)) as conn:
                for table, _ in TABLES.values():
                    got = conn.execute("SELECT DISTINCT environment FROM %s" % table).fetchall()
                    self.assertEqual(got, [("stage",)], table)
                    # right after service, as in the schema files
                    if table not in ("api_logs", "system_metrics") and table not in SERVER_TABLES:
                        cols = columns(conn, table)
                        self.assertEqual(cols.index("environment"), cols.index("service") + 1, table)


class MigrationTest(unittest.TestCase):
    def old_database(self, path):
        """The SDK's tables as they were before environments."""
        with closing(sqlite3.connect(path)) as conn, conn:
            for group in GROUPS:
                for stmt in schema_statements("sqlite", group):
                    conn.execute("\n".join(ln for ln in stmt.splitlines() if "environment" not in ln))
            for table in SDK_TABLES:
                self.assertNotIn("environment", columns(conn, table))

    def test_old_tables_gain_the_column(self):
        with tempfile.TemporaryDirectory() as d:
            path = os.path.join(d, "v.db")
            self.old_database(path)
            with closing(sqlite3.connect(path)) as conn, conn:
                conn.execute("INSERT INTO releases (created_at, service, instance, version) "
                             "VALUES ('t', 'api', 'i', 'v0')")
            backend = SQLBackend("sqlite", lambda: sqlite3.connect(path))
            for _ in range(2):  # the second run finds nothing to add
                for group in GROUPS + ("profiles", "ratelimit"):
                    backend.create_schema(group)
            backend.insert("releases", [("t", "api", "stage", "i", "v1", "python", "1.0", None)])
            backend.close()
            with closing(sqlite3.connect(path)) as conn:
                for table in SDK_TABLES:
                    self.assertEqual(columns(conn, table).count("environment"), 1, table)
                # the server's tables are never created here
                made = {r[0] for r in conn.execute("SELECT name FROM sqlite_master WHERE type = 'table'")}
                self.assertFalse(made & set(SERVER_TABLES))
                rows = conn.execute("SELECT version, environment FROM releases ORDER BY id").fetchall()
                self.assertEqual(rows, [("v0", None), ("v1", "stage")])

    def test_server_tables_gain_it_once_they_exist(self):
        with tempfile.TemporaryDirectory() as d:
            path = os.path.join(d, "v.db")
            with closing(sqlite3.connect(path)) as conn, conn:
                for table, cols in SERVER_TABLES.items():
                    conn.execute(server_ddl(table, [c for c in cols if c != "environment"]))
            backend = SQLBackend("sqlite", lambda: sqlite3.connect(path))
            backend.create_schema("profiles")
            backend.create_schema("ratelimit")
            backend.close()
            with closing(sqlite3.connect(path)) as conn:
                for table in SERVER_TABLES:
                    self.assertIn("environment", columns(conn, table))

    def test_column_type(self):
        added = [("environment", "text")]
        self.assertEqual(missing_column_statements("mysql", "errors", added, ["id", "service"]),
                         ["ALTER TABLE errors ADD COLUMN environment VARCHAR(64)"])
        for dialect in ("sqlite", "d1", "postgres"):
            self.assertEqual(missing_column_statements(dialect, "errors", added, ["id", "service"]),
                             ["ALTER TABLE errors ADD COLUMN environment TEXT"])
        self.assertEqual(missing_column_statements("mysql", "errors", added, ["id", "Environment"]), [])

    def test_schema_files_have_the_column(self):
        for dialect, kind in (("sqlite", "TEXT"), ("postgres", "TEXT"), ("mysql", "VARCHAR(64)")):
            for group in GROUPS:
                tables = [s for s in schema_statements(dialect, group) if s.startswith("CREATE TABLE")]
                self.assertTrue(tables)
                for stmt in tables:
                    lines = [ln.split() for ln in stmt.splitlines()]
                    at = [i for i, ln in enumerate(lines) if ln[:1] == ["service"]]
                    self.assertEqual(len(at), 1, (dialect, stmt[:40]))
                    self.assertEqual(lines[at[0] + 1], ["environment", kind + ","], (dialect, stmt[:40]))


if __name__ == "__main__":
    unittest.main()
