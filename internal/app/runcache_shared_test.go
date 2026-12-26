package app

import (
	"maps"
	"os"
	"reflect"
	"slices"
	"sync"
	"testing"

	"github.com/vacuumware/gitomat/internal/runstate"
)

// cachedFixture has three runs, the second of them cancelled, and a cache
// primed by a full Status.
func cachedFixture(t *testing.T) (*runFixture, *RunCache, []string) {
	t.Helper()
	f := newRunFixture(t, workflowWithCmd(`["true"]`))
	runIDs := []string{f.runNew("ticket-001"), f.runNew(f.newTicket("Second")), f.runNew(f.newTicket("Third"))}
	if _, err := f.stop(runIDs[1]); err != nil {
		t.Fatal(err)
	}
	c := NewRunCache()
	statusWith(t, c, f, "")
	return f, c, runIDs
}

// statusWith reports every run of project through c, or from disk if c is nil.
func statusWith(t *testing.T, c *RunCache, f *runFixture, project string) StatusResult {
	t.Helper()
	res, err := Status(WithRunCache(t.Context(), c), f.st, f.getenv, project, true)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func listedRun(t *testing.T, res StatusResult, runID string) RunSummary {
	t.Helper()
	for _, r := range res.Projects[0].Runs {
		if r.RunID == runID {
			return r
		}
	}
	t.Fatalf("run %s not listed in %+v", runID, res.Projects[0].Runs)
	return RunSummary{}
}

func TestRunCacheParityOfReads(t *testing.T) {
	f, c, runIDs := cachedFixture(t)
	cached := WithRunCache(t.Context(), c)

	// The first round may fill the cache; the second is served from it.
	for range 2 {
		for _, all := range []bool{false, true} {
			want, wantErr := Status(t.Context(), f.st, f.getenv, "", all)
			got, err := Status(cached, f.st, f.getenv, "", all)
			if err != nil || wantErr != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("Status(all=%v) cached = %+v, %v\nuncached = %+v, %v", all, got, err, want, wantErr)
			}
		}
		wantHeads, wantErr := ProjectHeads(t.Context(), f.st, f.getenv)
		heads, err := ProjectHeads(cached, f.st, f.getenv)
		if err != nil || wantErr != nil || !reflect.DeepEqual(heads, wantHeads) {
			t.Fatalf("ProjectHeads cached = %+v, %v\nuncached = %+v, %v", heads, err, wantHeads, wantErr)
		}
		wantTickets, wantErr := TicketList(t.Context(), f.st, f.getenv, "demo", nil)
		tickets, err := TicketList(cached, f.st, f.getenv, "demo", nil)
		if err != nil || wantErr != nil || !reflect.DeepEqual(tickets, wantTickets) {
			t.Fatalf("TicketList cached = %+v, %v\nuncached = %+v, %v", tickets, err, wantTickets, wantErr)
		}
		wantBoard := TicketBoardResult{ProjectHeadsResult: wantHeads, Tickets: wantTickets}
		board, err := TicketBoard(cached, f.st, f.getenv, "demo")
		if err != nil || !reflect.DeepEqual(board, wantBoard) {
			t.Fatalf("TicketBoard cached = %+v, %v\nwant %+v", board, err, wantBoard)
		}
		wantShow, wantErr := TicketShow(t.Context(), f.st, f.getenv, "demo/ticket-001")
		show, err := TicketShow(cached, f.st, f.getenv, "demo/ticket-001")
		if err != nil || wantErr != nil || !reflect.DeepEqual(show, wantShow) {
			t.Fatalf("TicketShow cached = %+v, %v\nuncached = %+v, %v", show, err, wantShow, wantErr)
		}
		wantDiff, wantErr := RunDiff(t.Context(), f.st, f.getenv, "demo/"+runIDs[0])
		diff, err := RunDiff(cached, f.st, f.getenv, "demo/"+runIDs[0])
		if err != nil || wantErr != nil || !reflect.DeepEqual(diff, wantDiff) {
			t.Fatalf("RunDiff cached = %+v, %v\nuncached = %+v, %v", diff, err, wantDiff, wantErr)
		}
	}
}

func TestStatusServesUnchangedRunsFromCache(t *testing.T) {
	f, c, runIDs := cachedFixture(t)

	// A log that no longer replays but looks unchanged proves the cache hit.
	corruptKeepingStamp(t, f.st.EventsPath("demo", runIDs[0]))
	if res := statusWith(t, nil, f, ""); len(res.Projects[0].Problems) != 1 {
		t.Fatalf("uncached problems = %v, want the corrupt log", res.Projects[0].Problems)
	}
	if p := statusWith(t, c, f, "").Projects[0]; len(p.Problems) != 0 || len(p.Runs) != 3 {
		t.Fatalf("cached status = %+v, want 3 runs without problems", p)
	}
	if _, err := RunStatus(WithRunCache(t.Context(), c), f.st, f.getenv, "demo/"+runIDs[0]); err != nil {
		t.Fatalf("cached RunStatus: %v", err)
	}
}

func TestStatusRereadsChangedRuns(t *testing.T) {
	f, c, runIDs := cachedFixture(t)

	if _, err := f.stop(runIDs[0]); err != nil {
		t.Fatal(err)
	}
	if r := listedRun(t, statusWith(t, c, f, ""), runIDs[0]); r.State != runstate.Cancelled {
		t.Fatalf("after an appended event: state %s, want cancelled", r.State)
	}

	// Only a changed workflow.md makes the cache read the corrupt log again.
	corruptKeepingStamp(t, f.st.EventsPath("demo", runIDs[2]))
	if res := statusWith(t, c, f, ""); len(res.Projects[0].Problems) != 0 {
		t.Fatalf("problems before the workflow change: %v", res.Projects[0].Problems)
	}
	wfPath := f.st.WorkflowSnapshotPath("demo", runIDs[2])
	wf, err := os.ReadFile(wfPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wfPath, append(wf, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	if res := statusWith(t, c, f, ""); len(res.Projects[0].Problems) != 1 {
		t.Fatalf("problems after the workflow change = %v, want the corrupt log", res.Projects[0].Problems)
	}
}

func TestStatusEvictsRemovedRunsAndProjects(t *testing.T) {
	f, c, runIDs := cachedFixture(t)

	if err := os.RemoveAll(f.st.RunDir("demo", runIDs[0])); err != nil {
		t.Fatal(err)
	}
	// A ticket's listing does not see the runs of other tickets, so it keeps them.
	if _, err := TicketShow(WithRunCache(t.Context(), c), f.st, f.getenv, "demo/ticket-002"); err != nil {
		t.Fatal(err)
	}
	if _, ok := c.entries["demo"][runIDs[0]]; !ok {
		t.Fatal("a ticket's listing evicted a run of another ticket")
	}
	statusWith(t, c, f, "demo")
	if _, ok := c.entries["demo"][runIDs[0]]; ok || len(c.entries["demo"]) != 2 {
		t.Fatalf("cached runs after removal: %v", slices.Collect(maps.Keys(c.entries["demo"])))
	}

	c.mu.Lock()
	c.entries["gone"] = map[string]cachedRun{}
	c.mu.Unlock()
	if _, err := ProjectHeads(WithRunCache(t.Context(), c), f.st, f.getenv); err != nil {
		t.Fatal(err)
	}
	if _, ok := c.entries["gone"]; ok {
		t.Fatal("runs of an unregistered project stay cached")
	}
}

// TestRunCacheConcurrentReadsAndWrites is meant for go test -race.
func TestRunCacheConcurrentReadsAndWrites(t *testing.T) {
	f, c, runIDs := cachedFixture(t)
	ctx := WithRunCache(t.Context(), c)

	var wg sync.WaitGroup
	errs := make(chan error, 128)
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 10 {
				if _, err := Status(ctx, f.st, f.getenv, "", true); err != nil {
					errs <- err
				}
				if _, err := ProjectHeads(ctx, f.st, f.getenv); err != nil {
					errs <- err
				}
				if _, err := RunStatus(ctx, f.st, f.getenv, "demo/"+runIDs[0]); err != nil {
					errs <- err
				}
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for range 10 {
			c.retainProjects([]string{"demo"})
			c.retainRuns("demo", runIDs)
		}
	}()
	if _, err := f.stop(runIDs[2]); err != nil {
		t.Fatal(err)
	}
	f.runNew(f.newTicket("Fourth"))
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}

	// Once the writers are done, the cache agrees with the disk.
	want, err := Status(t.Context(), f.st, f.getenv, "", true)
	if err != nil {
		t.Fatal(err)
	}
	if got := statusWith(t, c, f, ""); !reflect.DeepEqual(got, want) {
		t.Fatalf("cached = %+v\nuncached = %+v", got, want)
	}
}
