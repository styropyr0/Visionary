package visionary

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

var jobColumns = []string{
	"created_at", "ended_at", "service", "environment", "instance", "version", "name", "queue", "run_id", "attempt", "status",
	"duration_ms", "wait_ms", "error", "error_type", "request_id", "trace_id", "parent_request_id", "args",
}

const (
	maxJobArgs  = 2 << 10
	maxJobError = 2000
)

// Job run statuses, as stored in job_runs.status.
const (
	JobOK       = "ok"
	JobFailed   = "failed"
	JobRetrying = "retrying"
	JobDead     = "dead"
	JobTimeout  = "timeout"
)

// ErrNoWork, returned by a job's function, says the run found nothing to do:
// Job returns nil and records nothing, so a poller checking every few seconds
// stores only the runs that did something.
var ErrNoWork = errors.New("visionary: no work")

type jobRecord struct {
	start, end      time.Time
	name, queue     string
	runID           string
	attempt         int
	status          string
	wait            *time.Duration
	err, errType    string
	requestID       string
	traceID         string
	parentRequestID string
	args            string
	spans           []*spanRecord
}

// JobOption describes a run: what the job framework knows about it.
type JobOption func(*jobOptions)

type jobOptions struct {
	queue, runID, parent string
	attempt, maxAttempts int
	enqueued             time.Time
	args                 any
	retry                *bool
}

// JobQueue names the queue the job came from.
func JobQueue(name string) JobOption { return func(o *jobOptions) { o.queue = name } }

// JobRunID is the framework's id for the job (asynq's task id, a message id).
func JobRunID(id string) JobOption { return func(o *jobOptions) { o.runID = id } }

// JobAttempt is the try this run is, from 1, out of maxAttempts (0 when
// unknown). A failure with attempts left is stored as retrying, on the last
// attempt as dead.
func JobAttempt(attempt, maxAttempts int) JobOption {
	return func(o *jobOptions) { o.attempt, o.maxAttempts = attempt, maxAttempts }
}

// JobWillRetry says whether the framework retries this run if it fails, when
// it knows better than attempt counts.
func JobWillRetry(retry bool) JobOption { return func(o *jobOptions) { o.retry = &retry } }

// JobEnqueuedAt is when the job was queued, for the time it waited.
func JobEnqueuedAt(t time.Time) JobOption { return func(o *jobOptions) { o.enqueued = t } }

// JobParent is the request that queued the job: pass the request id along
// with the job (RequestID gives it) so the run links back to it.
func JobParent(requestID string) JobOption { return func(o *jobOptions) { o.parent = requestID } }

// JobArgs are the job's arguments, stored only with VISIONARY_JOB_ARGS=true,
// as JSON redacted like request bodies.
func JobArgs(v any) JobOption { return func(o *jobOptions) { o.args = v } }

// Job runs fn as one run of the background job name and records it in
// job_runs: when it started, how long it ran, how long it waited, and whether
// it succeeded, failed and will be retried, or gave up. fn's queries and
// calls are the run's spans, its log lines and errors carry the run's id, and
// a failure is also captured as an error. Job returns fn's error; a panic is
// recorded and then re-panics.
//
//	err := agent.Job(ctx, "SendInvoice", func(ctx context.Context) error {
//		return sendInvoice(ctx, id)
//	}, visionary.JobQueue("mail"), visionary.JobAttempt(attempt, 5))
//
// A nil Agent just runs fn.
func (a *Agent) Job(ctx context.Context, name string, fn func(ctx context.Context) error, opts ...JobOption) error {
	if a == nil || a.writer == nil {
		return fn(ctx)
	}
	var o jobOptions
	for _, opt := range opts {
		opt(&o)
	}
	start := time.Now()
	name = truncateRunes(strings.TrimSpace(name), 255)
	if name == "" {
		name = "job"
	}
	if o.parent == "" {
		if ann, _ := fromContext(ctx); ann != nil {
			o.parent = ann.requestID
		}
	}
	ann := &annotations{agent: a, requestID: newRequestID(), route: "job:" + name}
	ann.span = spanContext{traceID: newTraceID(), spanID: newSpanID(), flags: "01"}
	if a.spansOn() {
		ann.trace = &trace{requestID: ann.requestID, start: start, max: a.cfg.SpanMax}
	}
	jctx := withSpan(context.WithValue(ctx, ctxKey{}, ann), ann.span)

	var err error
	completed := false
	defer func() {
		if completed {
			return
		}
		v := recover()
		a.capturePanic(ann, v)
		a.finishJob(ann, name, start, &o, fmt.Errorf("panic: %v", v))
		panic(v)
	}()
	err = fn(jctx)
	completed = true
	if errors.Is(err, ErrNoWork) {
		ann.mu.Lock()
		ann.done = true
		ann.mu.Unlock()
		return nil
	}
	if err != nil && a.errorsOn() {
		if rec := a.newError(rootType(err), err.Error(), false); rec != nil {
			a.addError(ann, rec)
		}
	}
	a.finishJob(ann, name, start, &o, err)
	return err
}

// Job is Agent.Job on the started Agent; with none it just runs fn.
func Job(ctx context.Context, name string, fn func(ctx context.Context) error, opts ...JobOption) error {
	return active.Load().Job(ctx, name, fn, opts...)
}

// RequestID is the id of the request (or job run) ctx belongs to, to pass
// with work it queues; empty outside one.
func RequestID(ctx context.Context) string {
	if ann, _ := fromContext(ctx); ann != nil {
		return ann.requestID
	}
	return ""
}

func (a *Agent) finishJob(ann *annotations, name string, start time.Time, o *jobOptions, err error) {
	end := time.Now()
	ann.mu.Lock()
	ann.done = true
	errs := ann.errs
	ann.errs = nil
	ann.mu.Unlock()
	rec := &jobRecord{start: start, end: end, name: name, queue: truncateRunes(o.queue, 255), runID: truncateRunes(o.runID, 255),
		attempt: o.attempt, status: jobStatus(err, o), requestID: ann.requestID, traceID: ann.span.traceID, parentRequestID: truncate(o.parent, 128)}
	if !o.enqueued.IsZero() {
		w := max(start.Sub(o.enqueued), 0)
		rec.wait = &w
	}
	if err != nil {
		rec.err, rec.errType = truncateRunes(err.Error(), maxJobError), rootType(err)
	}
	if o.args != nil && a.cfg.JobArgs {
		if b, jerr := json.Marshal(o.args); jerr == nil {
			rec.args = truncate(a.writer.redact.requestBody(b, "application/json"), maxJobArgs)
		}
	}
	if ann.trace != nil {
		_, rec.spans = ann.trace.finish()
	}
	a.ensureJobsTable()
	a.writer.enqueue(rec)
	for _, e := range errs {
		a.enqueueError(e, ann, ann.route)
	}
	if a.logs != nil {
		a.logs.finish(ann, ann.route, err != nil, end.Sub(start))
	}
}

func jobStatus(err error, o *jobOptions) string {
	switch {
	case err == nil:
		return JobOK
	case errors.Is(err, context.DeadlineExceeded):
		return JobTimeout
	case o.retry != nil && *o.retry:
		return JobRetrying
	case o.retry != nil:
		return JobDead
	case o.maxAttempts > 0 && o.attempt > 0 && o.attempt < o.maxAttempts:
		return JobRetrying
	case o.maxAttempts > 0 && o.attempt >= o.maxAttempts:
		return JobDead
	}
	return JobFailed
}

// ensureJobsTable creates job_runs the first time a run is recorded, so apps
// without jobs never get the table.
func (a *Agent) ensureJobsTable() {
	a.jobsTable.Do(func() {
		ctx, cancel := context.WithTimeout(quiet(context.Background()), 20*time.Second)
		defer cancel()
		if err := a.db.execScript(ctx, a.db.dialect().JobsSchema()); err != nil {
			a.cfg.Logger.Error("visionary: create job_runs failed", "err", err)
		}
		if err := migrateAdded(ctx, a.db, "job_runs"); err != nil {
			a.cfg.Logger.Error("visionary: add job_runs columns failed", "err", err)
		}
	})
}

// jobParams returns the row in jobColumns order.
func (w *writer) jobParams(j *jobRecord) []any {
	var attempt, wait any
	if j.attempt > 0 {
		attempt = j.attempt
	}
	if j.wait != nil {
		wait = millis(*j.wait)
	}
	return []any{
		j.start.UTC().Format(tsLayout),
		j.end.UTC().Format(tsLayout),
		nullable(w.ident.service),
		nullable(w.ident.environment),
		w.ident.instance,
		nullable(w.ident.version),
		j.name,
		nullable(j.queue),
		nullable(j.runID),
		attempt,
		j.status,
		millis(j.end.Sub(j.start)),
		wait,
		nullable(j.err),
		nullable(j.errType),
		j.requestID,
		nullable(j.traceID),
		nullable(j.parentRequestID),
		nullable(j.args),
	}
}
