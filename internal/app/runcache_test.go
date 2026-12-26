package app

import (
	"bytes"
	"os"
	"reflect"
	"testing"

	"github.com/vacuumware/gitomat/internal/runstate"
)

// corruptKeepingStamp rewrites the first event's seq in place, so the log no
// longer replays while its size and modification time stay the same.
func corruptKeepingStamp(t *testing.T, path string) {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	corrupt := bytes.Replace(data, []byte(`"seq":1,`), []byte(`"seq":7,`), 1)
	if bytes.Equal(corrupt, data) {
		t.Fatalf("%s has no seq 1", path)
	}
	if err := os.WriteFile(path, corrupt, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, fi.ModTime(), fi.ModTime()); err != nil {
		t.Fatal(err)
	}
}

func cacheLoad(t *testing.T, c *RunCache, f *runFixture, runID string) *run {
	t.Helper()
	r, err := c.load(f.st, "demo", runID)
	if err != nil {
		t.Fatal(err)
	}
	if r == nil {
		t.Fatalf("run %s has no events", runID)
	}
	return r
}

func TestRunCacheHitWhenFilesUnchanged(t *testing.T) {
	f := newRunFixture(t, workflowWithCmd(`["true"]`))
	runID := f.runNew("ticket-001")
	c := NewRunCache()
	first := cacheLoad(t, c, f, runID)

	corruptKeepingStamp(t, f.st.EventsPath("demo", runID))
	if _, err := loadRun(f.st, "demo", runID); !hasCode(err, CodeCorruptLog) {
		t.Fatalf("uncached load: got %v, want corrupt log", err)
	}
	second := cacheLoad(t, c, f, runID)
	if second.state.Status != first.state.Status || len(second.events) != len(first.events) {
		t.Fatalf("cache hit returned %+v, want %+v", second.state, first.state)
	}
}

func TestRunCacheInvalidatedByAppendedEvent(t *testing.T) {
	f := newRunFixture(t, workflowWithCmd(`["true"]`))
	runID := f.runNew("ticket-001")
	c := NewRunCache()
	if r := cacheLoad(t, c, f, runID); r.state.Status != runstate.Waiting {
		t.Fatalf("status %s, want waiting", r.state.Status)
	}

	if _, err := f.stop(runID); err != nil {
		t.Fatal(err)
	}
	r := cacheLoad(t, c, f, runID)
	if r.state.Status != runstate.Cancelled || r.state.Reason != runstate.Stopped || len(r.events) != 2 {
		t.Fatalf("after stop: status %s (%s) with %d events, want cancelled (stopped) with 2",
			r.state.Status, r.state.Reason, len(r.events))
	}
}

func TestRunCacheInvalidatedByWorkflowChange(t *testing.T) {
	f := newRunFixture(t, workflowWithCmd(`["true"]`))
	runID := f.runNew("ticket-001")
	c := NewRunCache()
	cacheLoad(t, c, f, runID)

	// The unchanged-looking events.jsonl is read again only if the workflow
	// change invalidates the entry, and then it fails to replay.
	corruptKeepingStamp(t, f.st.EventsPath("demo", runID))
	wfPath := f.st.WorkflowSnapshotPath("demo", runID)
	wf, err := os.ReadFile(wfPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wfPath, append(wf, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := c.load(f.st, "demo", runID); !hasCode(err, CodeCorruptLog) {
		t.Fatalf("got %v, want corrupt log", err)
	}
	if _, ok := c.entries["demo"][runID]; ok {
		t.Fatal("a run that failed to load stays cached")
	}
}

func TestRunCacheReturnsIndependentCopies(t *testing.T) {
	f := newRunFixture(t, workflowWithCmd(`["true"]`))
	runID := f.runNew("ticket-001")
	c := NewRunCache()
	a := cacheLoad(t, c, f, runID)
	b := cacheLoad(t, c, f, runID)

	a.events = append(a.events, runstate.Event{Event: runstate.RunStopped, Seq: 2})
	a.state.Status = runstate.Stopped
	if len(b.events) != 1 || b.state.Status != runstate.Waiting {
		t.Fatalf("second copy changed: %d events, status %s", len(b.events), b.state.Status)
	}
	if got := c.entries["demo"][runID].run; len(got.events) != 1 || got.state.Status != runstate.Waiting {
		t.Fatalf("cached run changed: %d events, status %s", len(got.events), got.state.Status)
	}
}

// garbleKeepingStamp overwrites path with bytes that are no workflow, keeping
// its size and modification time.
func garbleKeepingStamp(t *testing.T, path string) {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, bytes.Repeat([]byte("x"), int(fi.Size())), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, fi.ModTime(), fi.ModTime()); err != nil {
		t.Fatal(err)
	}
}

func TestRunCacheKeepsProgressUntilWorkflowChanges(t *testing.T) {
	f := newRunFixture(t, workflowWithCmd(`["true"]`))
	runID := f.runNew("ticket-001")
	c := NewRunCache()
	want := cacheLoad(t, c, f, runID).progress()
	if len(want.Steps) == 0 {
		t.Fatalf("progress = %+v, want the steps of the workflow", want)
	}

	// Without a valid snapshot the steps come from the events alone, of which
	// a waiting run has none, so only the stored progress still has them.
	wfPath := f.st.WorkflowSnapshotPath("demo", runID)
	garbleKeepingStamp(t, wfPath)
	r, err := loadRun(f.st, "demo", runID)
	if err != nil {
		t.Fatal(err)
	}
	if p := r.progress(); len(p.Steps) != 0 {
		t.Fatalf("uncached progress = %+v, want no steps", p)
	}
	got := cacheLoad(t, c, f, runID).progress()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("cached progress = %+v, want %+v", got, want)
	}
	got.Steps[0].Status = runstate.StepFail
	if again := cacheLoad(t, c, f, runID).progress(); !reflect.DeepEqual(again, want) {
		t.Fatalf("a caller's change reached the cache: %+v", again)
	}

	if err := os.WriteFile(wfPath, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if p := cacheLoad(t, c, f, runID).progress(); len(p.Steps) != 0 {
		t.Fatalf("progress after the workflow change = %+v, want no steps", p)
	}
}

func TestRunCacheRecomputesUpdatedAtAfterAppend(t *testing.T) {
	f := newRunFixture(t, workflowWithCmd(`["true"]`))
	runID := f.runNew("ticket-001")
	c := NewRunCache()
	r := cacheLoad(t, c, f, runID)
	queuedAt := r.queued().TS.UTC()
	if got := r.updatedAt(); !got.Equal(queuedAt) {
		t.Fatalf("updatedAt = %v, want the queue time %v", got, queuedAt)
	}

	// The copy shares its derived fields with the cache until it advances.
	shared := c.entries["demo"][runID].run.derived
	if r.derived != shared {
		t.Fatal("a cached copy does not share the derived fields of its entry")
	}
	stop := runstate.Event{Event: runstate.RunStopped, Actor: "test", Reason: runstate.Stopped}
	if err := withRunLock(r, func() error { return r.append(stop) }); err != nil {
		t.Fatal(err)
	}
	stoppedAt := r.events[len(r.events)-1].TS.UTC()
	if r.derived == shared || !r.updatedAt().Equal(stoppedAt) {
		t.Fatalf("after append: updatedAt = %v, want %v from new derived fields", r.updatedAt(), stoppedAt)
	}
	entryRun := c.entries["demo"][runID].run
	if got := entryRun.updatedAt(); !got.Equal(queuedAt) {
		t.Fatalf("append changed the cached updatedAt to %v", got)
	}

	// The appended event changes events.jsonl, so the next load derives anew.
	if got := cacheLoad(t, c, f, runID).updatedAt(); !got.Equal(stoppedAt) {
		t.Fatalf("cached updatedAt after the append = %v, want %v", got, stoppedAt)
	}
}

func TestRunCacheDropsRemovedRunsAndProjects(t *testing.T) {
	f := newRunFixture(t, workflowWithCmd(`["true"]`))
	runID := f.runNew("ticket-001")
	c := NewRunCache()
	runs, problems := reconcile(t.Context(), f.st, f.getenv, "demo", reconcileOptions{
		childAlive: func(string) bool { return false }, cache: c,
	})
	if len(runs) != 1 || len(problems) != 0 {
		t.Fatalf("got %d runs and problems %v, want 1 run", len(runs), problems)
	}
	if _, ok := c.entries["demo"][runID]; !ok {
		t.Fatal("run not cached")
	}

	if err := os.RemoveAll(f.st.RunDir("demo", runID)); err != nil {
		t.Fatal(err)
	}
	runs, problems = reconcile(t.Context(), f.st, f.getenv, "demo", reconcileOptions{
		childAlive: func(string) bool { return false }, cache: c,
	})
	if len(runs) != 0 || len(problems) != 0 {
		t.Fatalf("got %d runs and problems %v after removal, want none", len(runs), problems)
	}
	if _, ok := c.entries["demo"][runID]; ok {
		t.Fatal("removed run stays cached")
	}

	cacheLoad(t, c, f, f.runNew("ticket-001"))
	c.retainProjects(nil)
	if len(c.entries) != 0 {
		t.Fatalf("entries of an unregistered project remain: %v", c.entries)
	}
}
