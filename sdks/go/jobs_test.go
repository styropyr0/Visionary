package visionary

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func jobAgent(st *fakeStore) *Agent {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	ident := identity{service: "api", instance: "w1"}
	return &Agent{
		cfg:    Config{Spans: true, Errors: true, SpanMax: 10, SpanThreshold: time.Hour, JobArgs: true, Logger: logger},
		db:     st,
		ident:  ident,
		writer: newWriter(RequestsConfig{QueueSize: 100}, false, ident, st, logger),
	}
}

func drain(a *Agent) []any {
	var out []any
	for {
		select {
		case r := <-a.writer.queue:
			out = append(out, r)
		default:
			return out
		}
	}
}

func TestJobRecordsRunSpansAndError(t *testing.T) {
	st := &fakeStore{}
	a := jobAgent(st)
	queued := time.Now().Add(-2 * time.Second)
	parent := "req-123"
	var inside string
	boom := errors.New("smtp: connection closed")
	err := a.Job(context.Background(), "SendInvoice", func(ctx context.Context) error {
		inside = RequestID(ctx)
		end := StartSpan(ctx, KindDB, "SELECT invoices")
		end(nil)
		return boom
	}, JobQueue("mail"), JobAttempt(2, 5), JobEnqueuedAt(queued), JobParent(parent), JobArgs(map[string]any{"id": 7, "password": "hunter2"}))
	if !errors.Is(err, boom) {
		t.Fatal("Job must return fn's error", err)
	}
	var job *jobRecord
	var errRec *errorRecord
	for _, r := range drain(a) {
		switch v := r.(type) {
		case *jobRecord:
			job = v
		case *errorRecord:
			errRec = v
		}
	}
	if job == nil || errRec == nil {
		t.Fatal("want a job row and an error")
	}
	if job.status != JobRetrying || job.queue != "mail" || job.attempt != 2 || job.parentRequestID != parent || job.requestID != inside {
		t.Fatalf("job %+v", job)
	}
	if job.wait == nil || *job.wait < 2*time.Second {
		t.Fatal("wait", job.wait)
	}
	if len(job.spans) != 1 || job.spans[0].requestID != job.requestID {
		t.Fatalf("spans %+v", job.spans)
	}
	if strings.Contains(job.args, "hunter2") || !strings.Contains(job.args, `"id":7`) {
		t.Fatal("args", job.args)
	}
	if errRec.route != "job:SendInvoice" || errRec.requestID != job.requestID {
		t.Fatalf("error %+v", errRec)
	}

	a.writer.write([]any{job})
	if st.scripts != 1 {
		t.Fatal("job_runs should be created once", st.scripts)
	}
	var sqls []string
	for _, s := range st.written {
		sqls = append(sqls, s.sql)
		if len(s.args) != s.rows*len(columnsOf(s.sql)) {
			t.Fatalf("%d args for %s", len(s.args), s.sql)
		}
	}
	all := strings.Join(sqls, "\n")
	if len(st.written) != 2 || !strings.Contains(all, "INSERT INTO spans") || !strings.Contains(all, "INSERT INTO job_runs") {
		t.Fatalf("statements %v", sqls)
	}
}

func TestJobStatus(t *testing.T) {
	yes, no := true, false
	fail := errors.New("x")
	for _, c := range []struct {
		err  error
		o    jobOptions
		want string
	}{
		{nil, jobOptions{}, JobOK},
		{fail, jobOptions{}, JobFailed},
		{fail, jobOptions{attempt: 5, maxAttempts: 5}, JobDead},
		{fail, jobOptions{attempt: 1, maxAttempts: 5}, JobRetrying},
		{fail, jobOptions{retry: &yes}, JobRetrying},
		{fail, jobOptions{retry: &no, attempt: 1, maxAttempts: 5}, JobDead},
		{context.DeadlineExceeded, jobOptions{}, JobTimeout},
	} {
		if got := jobStatus(c.err, &c.o); got != c.want {
			t.Errorf("%v %+v: %s, want %s", c.err, c.o, got, c.want)
		}
	}
}

func TestJobPanicIsRecordedAndRepanics(t *testing.T) {
	a := jobAgent(&fakeStore{})
	defer func() {
		if recover() == nil {
			t.Fatal("the panic must continue")
		}
		var job *jobRecord
		for _, r := range drain(a) {
			if j, ok := r.(*jobRecord); ok {
				job = j
			}
		}
		if job == nil || job.status != JobFailed || !strings.HasPrefix(job.err, "panic: ") {
			t.Fatalf("job %+v", job)
		}
	}()
	_ = a.Job(context.Background(), "Explode", func(context.Context) error { panic("oops") })
}

func TestJobNilAgentRuns(t *testing.T) {
	var a *Agent
	ran := false
	if err := a.Job(context.Background(), "x", func(context.Context) error { ran = true; return nil }); err != nil || !ran {
		t.Fatal("a nil agent must still run the job")
	}
}

func TestJobNoWorkRecordsNothing(t *testing.T) {
	a := jobAgent(&fakeStore{})
	err := a.Job(context.Background(), "poll outbox", func(ctx context.Context) error {
		StartSpan(ctx, KindDB, "SELECT outbox")(nil)
		return fmt.Errorf("outbox empty: %w", ErrNoWork)
	})
	if err != nil {
		t.Fatal("an idle run is not a failure", err)
	}
	if recs := drain(a); len(recs) != 0 {
		t.Fatalf("recorded %d rows for an idle run", len(recs))
	}
}
