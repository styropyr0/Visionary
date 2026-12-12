package main

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func write(t *testing.T, p, s string, appendTo bool) {
	t.Helper()
	flag := os.O_CREATE | os.O_WRONLY | os.O_TRUNC
	if appendTo {
		flag = os.O_CREATE | os.O_WRONLY | os.O_APPEND
	}
	f, err := os.OpenFile(p, flag, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(s); err != nil {
		t.Fatal(err)
	}
}

func TestErrLogPostgres(t *testing.T) {
	p := filepath.Join(t.TempDir(), "postgresql.log")
	write(t, p, "2026-12-12 10:00:00.000 UTC [1] ERROR:  old error from before the agent started\n", false)
	tail := &errLogTail{path: p, engine: "postgres"}
	now := time.Date(2026, 12, 12, 10, 5, 0, 0, time.UTC)
	if got := tail.read(now); len(got) != 0 {
		t.Fatalf("history is not replayed: %+v", got)
	}
	write(t, p, strings.Join([]string{
		`2026-12-12 10:01:02.345 UTC [4242] user=app,db=shop ERROR:  relation "orders" does not exist at character 15`,
		`2026-12-12 10:01:02.345 UTC [4242] user=app,db=shop STATEMENT:  SELECT * FROM orders WHERE email = 'a@b.c'`,
		`2026-12-12 10:01:03.000 UTC [4243] user=app,db=shop LOG:  duration: 3.2 ms`,
		`2026-12-12 10:01:04.000 UTC [4244] user=app,db=shop ERROR:  invalid input syntax for type integer: "abc"`,
		`2026-12-12 10:01:04.000 UTC [4244] user=app,db=shop CONTEXT:  unnamed portal parameter $1 = 'abc'`,
		`2026-12-12 10:01:04.000 UTC [4244] user=app,db=shop STATEMENT:  INSERT INTO t (n)`,
		`	VALUES (7)`,
		`2026-12-12 10:01:05.000 UTC [4245] user=app,db=shop ERROR:  duplicate key value violates unique constraint "users_email_key"`,
		`2026-12-12 10:01:05.000 UTC [4245] user=app,db=shop DETAIL:  Key (email)=(a@b.c) already exists.`,
		``,
	}, "\n"), true)
	got := tail.read(now)
	// The last entry waits for a possible STATEMENT until the next read.
	if len(got) != 2 {
		t.Fatalf("want 2 finished entries, got %+v", got)
	}
	if got[0].Database != "shop" || got[0].User != "app" || !strings.Contains(got[0].Statement, "FROM orders") || got[0].At != "2026-12-12T10:01:02.345Z" {
		t.Fatalf("first: %+v", got[0])
	}
	if got[1].Message != "invalid input syntax for type integer: ?" || !strings.Contains(got[1].Statement, "VALUES (7)") {
		t.Fatalf("values are dropped and statements continue over lines: %+v", got[1])
	}
	again := tail.read(now)
	if len(again) != 1 || !strings.Contains(again[0].Message, "duplicate key") {
		t.Fatalf("the waiting entry is sent once nothing more arrives: %+v", again)
	}
	// A rotated (smaller) file is read from its start.
	write(t, p, "2026-12-12 10:09:00.000 UTC [9] FATAL:  terminating connection due to administrator command\n", false)
	got = tail.read(now)
	got = append(got, tail.read(now)...)
	if len(got) != 1 || got[0].Level != "FATAL" {
		t.Fatalf("rotation: %+v", got)
	}
}

func TestErrLogMySQL(t *testing.T) {
	p := filepath.Join(t.TempDir(), "error.log")
	write(t, p, "", false)
	tail := &errLogTail{path: p, engine: "mysql"}
	now := time.Now()
	tail.read(now)
	write(t, p, strings.Join([]string{
		`2026-12-12T10:01:02.123456Z 12 [ERROR] [MY-010584] [Repl] Replica SQL for channel '': Error 'Duplicate entry '5' for key 't.PRIMARY'' on query.`,
		`2026-12-12T10:01:03.000000Z 0 [Warning] [MY-010068] [Server] CA certificate ca.pem is self signed.`,
		`2026-12-12T10:01:04.000000Z 0 [Note] [MY-010931] [Server] ready for connections.`,
		`2026-12-12T10:01:05.000000Z 13 [ERROR] [MY-013183] [InnoDB] Table 'shop.orders' doesn't exist`,
		``,
	}, "\n"), true)
	got := tail.read(now)
	got = append(got, tail.read(now)...)
	if len(got) != 2 || got[0].Code != "MY-010584" || strings.Contains(got[0].Message, "'5'") || !strings.Contains(got[1].Message, "doesn't exist") {
		t.Fatalf("%+v", got)
	}
}

func TestDBCollectorSync(t *testing.T) {
	c := &dbCollector{a: &agent{log: slog.New(slog.NewTextHandler(io.Discard, nil))}, every: time.Hour, stmtEvery: time.Hour, mons: map[string]*dbRunning{}}
	t1, err := parseDBURL("postgres://m:p@127.0.0.1:1/app?name=one&errorlog=/var/log/pg.log")
	if err != nil || t1.name != "one" || t1.errorLog != "/var/log/pg.log" {
		t.Fatalf("%+v %v", t1, err)
	}
	c.sync([]dbTarget{t1}) // before run: nothing starts
	if len(c.mons) != 0 {
		t.Fatal("sync before run")
	}
	c.ctx = t.Context()
	// Monitors connect in a goroutine; with the context cancelled at test end they stop.
	t2, _ := parseDBURL("mysql://m:p@127.0.0.1:1/shop?name=two")
	c.sync([]dbTarget{t1, t2})
	if len(c.mons) != 2 {
		t.Fatalf("both start: %d", len(c.mons))
	}
	first := c.mons["one"]
	c.sync([]dbTarget{t1})
	if len(c.mons) != 1 || c.mons["one"] != first {
		t.Fatal("an unchanged database keeps its monitor and a removed one stops")
	}
	t1.errorLog = "/other.log"
	c.sync([]dbTarget{t1})
	if c.mons["one"] == first {
		t.Fatal("a changed database restarts")
	}
	env := t2
	env.errorLog = "/env.log"
	c.env = []dbTarget{env}
	c.sync([]dbTarget{t2})
	if c.mons["two"].sig != env.sig() {
		t.Fatal("a name from the environment wins")
	}
}
