package app

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/vacuumware/gitomat/internal/gittest"
	"github.com/vacuumware/gitomat/internal/store"
)

// newProject registers a checkout as "demo" with default.md and feature.md
// committed on main, plus an uncommitted draft.md.
func newProject(t *testing.T) (*store.Store, func(string) string, string) {
	t.Helper()
	st, getenv := newStore(t)
	repo := gittest.NewRepo(t, "demo", "main")
	if _, err := Init(context.Background(), st, getenv, InitRequest{Path: repo}); err != nil {
		t.Fatal(err)
	}
	gittest.WriteFile(t, repo, ".gitomat/workflows/feature.md", store.StarterWorkflow)
	gittest.Git(t, repo, "add", ".gitomat")
	gittest.Git(t, repo, "commit", "--quiet", "-m", "Add gitomat workflows")
	gittest.WriteFile(t, repo, ".gitomat/workflows/draft.md", store.StarterWorkflow)
	return st, getenv, repo
}

func TestTicketNew(t *testing.T) {
	st, getenv, _ := newProject(t)
	ctx := context.Background()
	before := time.Now().UTC().Truncate(time.Second)

	tk, err := TicketNew(ctx, st, getenv, TicketNewRequest{Project: "demo", Title: "  First  ", Body: "Do it.\n", Actor: "assistant"})
	if err != nil {
		t.Fatal(err)
	}
	if tk.Project != "demo" || tk.TicketID != "ticket-001" || tk.Title != "First" || tk.Workflow != "default" ||
		tk.CreatedBy != "assistant" || tk.Body != "Do it.\n" || tk.Deleted || tk.CreatedAt.Before(before) {
		t.Fatalf("ticket = %+v", tk)
	}
	stored, err := st.ReadTicket("demo", "ticket-001")
	if err != nil || stored.CreatedBy != "assistant" || stored.Body != "Do it.\n" || stored.Workflow != "default" {
		t.Fatalf("stored = %+v, %v", stored, err)
	}

	tk, err = TicketNew(ctx, st, getenv, TicketNewRequest{Project: "demo", Title: "Second", Workflow: "feature", Actor: "op"})
	if err != nil || tk.TicketID != "ticket-002" || tk.Workflow != "feature" || tk.Body != "" {
		t.Fatalf("ticket = %+v, %v", tk, err)
	}
}

func TestTicketNewUsesProjectDefaultWorkflow(t *testing.T) {
	st, getenv, _ := newProject(t)
	err := st.UpdateConfig(func(c *store.Config) error {
		p := c.Projects["demo"]
		p.DefaultWorkflow = "feature"
		c.Projects["demo"] = p
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	tk, err := TicketNew(context.Background(), st, getenv, TicketNewRequest{Project: "demo", Title: "T", Actor: "op"})
	if err != nil || tk.Workflow != "feature" {
		t.Fatalf("ticket = %+v, %v", tk, err)
	}
}

func TestTicketNewFailures(t *testing.T) {
	st, getenv, _ := newProject(t)
	ctx := context.Background()
	cases := []struct {
		name string
		req  TicketNewRequest
		code string
	}{
		{"no actor", TicketNewRequest{Project: "demo", Title: "T"}, CodeActorRequired},
		{"invalid actor", TicketNewRequest{Project: "demo", Title: "T", Actor: "a b"}, CodeActorRequired},
		{"blank title", TicketNewRequest{Project: "demo", Title: " \t", Actor: "op"}, CodeValidation},
		{"multi-line title", TicketNewRequest{Project: "demo", Title: "a\nb", Actor: "op"}, CodeValidation},
		{"unknown project", TicketNewRequest{Project: "nope", Title: "T", Actor: "op"}, CodeNotFound},
		{"invalid project", TicketNewRequest{Project: "Bad/x", Title: "T", Actor: "op"}, CodeUsage},
		{"invalid workflow name", TicketNewRequest{Project: "demo", Title: "T", Workflow: "Bad_Name", Actor: "op"}, CodeValidation},
		{"uncommitted workflow", TicketNewRequest{Project: "demo", Title: "T", Workflow: "draft", Actor: "op"}, CodeNotFound},
	}
	for _, c := range cases {
		_, err := TicketNew(ctx, st, getenv, c.req)
		if err == nil {
			t.Errorf("%s: no error", c.name)
			continue
		}
		wantCode(t, err, c.code)
	}
	if tickets, _ := st.ListTickets("demo"); len(tickets) != 0 {
		t.Fatalf("failed requests wrote tickets: %+v", tickets)
	}
}

func TestTicketNewUnknownWorkflowListsValidNames(t *testing.T) {
	st, getenv, _ := newProject(t)
	_, err := TicketNew(context.Background(), st, getenv, TicketNewRequest{Project: "demo", Title: "T", Workflow: "missing", Actor: "op"})
	wantCode(t, err, CodeNotFound)
	appErr := err.(*Error)
	if !strings.Contains(appErr.Message, "default, feature") || strings.Contains(appErr.Message, "draft") {
		t.Fatalf("message = %q", appErr.Message)
	}
	names, _ := appErr.Detail["workflows"].([]string)
	if strings.Join(names, ",") != "default,feature" {
		t.Fatalf("detail = %v", appErr.Detail)
	}
}

func TestTicketNewNoProjectsRegistered(t *testing.T) {
	st, getenv := newStore(t)
	_, err := TicketNew(context.Background(), st, getenv, TicketNewRequest{Project: "demo", Title: "T", Actor: "op"})
	wantCode(t, err, CodeNotFound)
}

func TestTicketListShowDelete(t *testing.T) {
	st, getenv, _ := newProject(t)
	ctx := context.Background()
	for _, title := range []string{"one", "two", "three"} {
		if _, err := TicketNew(ctx, st, getenv, TicketNewRequest{Project: "demo", Title: title, Actor: "op"}); err != nil {
			t.Fatal(err)
		}
	}

	res, err := TicketDelete(context.Background(), st, getenv, "demo/ticket-002")
	if err != nil || res != (TicketDeleteResult{Project: "demo", TicketID: "ticket-002", Deleted: true}) {
		t.Fatalf("delete = %+v, %v", res, err)
	}
	res, err = TicketDelete(context.Background(), st, getenv, "demo/ticket-002")
	if err != nil || !res.Idempotent || !res.Deleted {
		t.Fatalf("repeat delete = %+v, %v", res, err)
	}

	list, err := TicketList(st, "demo")
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Tickets) != 2 || list.Tickets[0].TicketID != "ticket-001" || list.Tickets[1].TicketID != "ticket-003" {
		t.Fatalf("list = %+v", list)
	}
	all, err := TicketList(st, "")
	if err != nil || len(all.Tickets) != 2 {
		t.Fatalf("list all = %+v, %v", all, err)
	}

	shown, err := TicketShow(st, "demo/ticket-002")
	if err != nil || !shown.Deleted || shown.Title != "two" {
		t.Fatalf("show = %+v, %v", shown, err)
	}

	next, err := TicketNew(ctx, st, getenv, TicketNewRequest{Project: "demo", Title: "four", Actor: "op"})
	if err != nil || next.TicketID != "ticket-004" {
		t.Fatalf("next = %+v, %v", next, err)
	}
	// Deleting the highest ticket must not let its number be reused.
	if _, err := TicketDelete(context.Background(), st, getenv, "demo/ticket-004"); err != nil {
		t.Fatal(err)
	}
	next, err = TicketNew(ctx, st, getenv, TicketNewRequest{Project: "demo", Title: "five", Actor: "op"})
	if err != nil || next.TicketID != "ticket-005" {
		t.Fatalf("next = %+v, %v", next, err)
	}
}

func TestTicketDeleteKeepsBodyAndFields(t *testing.T) {
	st, getenv, _ := newProject(t)
	orig, err := TicketNew(context.Background(), st, getenv, TicketNewRequest{Project: "demo", Title: "T", Body: "line 1\n\nline 2\n", Workflow: "feature", Actor: "op"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := TicketDelete(context.Background(), st, getenv, "demo/ticket-001"); err != nil {
		t.Fatal(err)
	}
	after, err := TicketShow(st, "demo/ticket-001")
	if err != nil {
		t.Fatal(err)
	}
	orig.Deleted = true
	if after != orig {
		t.Fatalf("after delete:\n got %+v\nwant %+v", after, orig)
	}
	data, err := os.ReadFile(st.TicketPath("demo", "ticket-001"))
	if err != nil || !strings.Contains(string(data), "\ndeleted: true\n---\n\nline 1\n\nline 2\n") {
		t.Fatalf("file = %q, %v", data, err)
	}
}

func TestTicketRefErrors(t *testing.T) {
	st, getenv, _ := newProject(t)
	if _, err := TicketNew(context.Background(), st, getenv, TicketNewRequest{Project: "demo", Title: "T", Actor: "op"}); err != nil {
		t.Fatal(err)
	}
	for ref, code := range map[string]string{
		"ticket-001":                  CodeUsage,
		"demo/ticket-1":               CodeUsage,
		"demo/ticket-001-run-001":     CodeUsage,
		"Demo/ticket-001":             CodeUsage,
		"demo/":                       CodeUsage,
		"nope/ticket-001":             CodeNotFound,
		"demo/ticket-002":             CodeNotFound,
		"demo/ticket-001/../x":        CodeUsage,
		"../../etc/passwd/ticket-001": CodeUsage,
	} {
		_, err := TicketShow(st, ref)
		wantCode(t, err, code)
		_, err = TicketDelete(context.Background(), st, getenv, ref)
		wantCode(t, err, code)
	}
	_, err := TicketList(st, "nope")
	wantCode(t, err, CodeNotFound)
	_, err = TicketList(st, "Bad!")
	wantCode(t, err, CodeUsage)
}

func TestTicketListEmpty(t *testing.T) {
	st, _ := newStore(t)
	res, err := TicketList(st, "")
	if err != nil || res.Tickets == nil || len(res.Tickets) != 0 {
		t.Fatalf("list = %+v, %v", res, err)
	}
}

func TestTicketListCorruptFile(t *testing.T) {
	st, _, _ := newProject(t)
	if err := os.WriteFile(st.TicketPath("demo", "ticket-001"), []byte("not a ticket"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := TicketList(st, "demo")
	wantCode(t, err, CodeValidation)
}
