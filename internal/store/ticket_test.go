package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

var created = time.Date(2026, 12, 20, 16, 0, 0, 0, time.UTC)

func sampleTicket(body string) Ticket {
	return Ticket{ID: "ticket-001", Title: "Add gm version flag", Workflow: "default", CreatedAt: created, CreatedBy: "assistant", Body: body}
}

func TestTicketEncodeDecodeRoundTrip(t *testing.T) {
	for _, body := range []string{"", "Free-form *Markdown*.\n", "\nleading blank line\n", "no trailing newline", "---\nnot frontmatter\n---\n"} {
		in := sampleTicket(body)
		data, err := EncodeTicket(in)
		if err != nil {
			t.Fatal(err)
		}
		out, err := DecodeTicket("/x/ticket-001.md", data)
		if err != nil {
			t.Fatalf("body %q: %v\n%s", body, err, data)
		}
		if out != in {
			t.Fatalf("round trip:\n got %+v\nwant %+v", out, in)
		}
	}
}

func TestTicketEncodeFormat(t *testing.T) {
	data, err := EncodeTicket(sampleTicket("Body.\n"))
	if err != nil {
		t.Fatal(err)
	}
	want := "---\nid: ticket-001\ntitle: Add gm version flag\nworkflow: default\n" +
		"created_at: 2026-12-20T16:00:00Z\ncreated_by: assistant\n---\n\nBody.\n"
	if string(data) != want {
		t.Fatalf("encoded:\n%s\nwant:\n%s", data, want)
	}

	del := sampleTicket("")
	del.Deleted = true
	data, err = EncodeTicket(del)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(string(data), "created_by: assistant\ndeleted: true\n---\n") {
		t.Fatalf("deleted ticket:\n%s", data)
	}
}

func TestDecodeTicketRejectsInvalid(t *testing.T) {
	const ok = "id: ticket-001\ntitle: T\nworkflow: default\ncreated_at: 2026-12-20T16:00:00Z\ncreated_by: me\n"
	cases := map[string]string{
		"no frontmatter":    "id: ticket-001\n",
		"unclosed":          "---\n" + ok,
		"unknown field":     "---\n" + ok + "labels: [a]\n---\n",
		"id mismatch":       "---\n" + strings.Replace(ok, "ticket-001", "ticket-002", 1) + "---\n",
		"empty title":       "---\n" + strings.Replace(ok, "title: T", "title: \"  \"", 1) + "---\n",
		"missing title":     "---\n" + strings.Replace(ok, "title: T\n", "", 1) + "---\n",
		"bad workflow":      "---\n" + strings.Replace(ok, "workflow: default", "workflow: Bad_Name", 1) + "---\n",
		"missing created":   "---\n" + strings.Replace(ok, "created_at: 2026-12-20T16:00:00Z\n", "", 1) + "---\n",
		"bad actor":         "---\n" + strings.Replace(ok, "created_by: me", "created_by: \"a b\"", 1) + "---\n",
		"wrong type":        "---\n" + ok + "deleted: yes please\n---\n",
		"duplicate key":     "---\n" + ok + "title: again\n---\n",
		"two documents":     "---\n" + ok + "--- \nid: x\n---\n",
		"empty":             "",
		"empty frontmatter": "---\n---\n",
	}
	for name, content := range cases {
		_, err := DecodeTicket("/x/ticket-001.md", []byte(content))
		var tErr *TicketError
		if !errors.As(err, &tErr) {
			t.Errorf("%s: err = %v, want TicketError", name, err)
		}
	}
	if _, err := DecodeTicket("/x/ticket-001.md", []byte("---\n"+ok+"---\n")); err != nil {
		t.Fatalf("valid ticket rejected: %v", err)
	}
}

func TestCreateTicketAllocatesSequentialIDs(t *testing.T) {
	s := New(t.TempDir(), func(string) string { return "" })
	for i := 1; i <= 3; i++ {
		got, err := s.CreateTicket("demo", sampleTicket(""))
		if err != nil {
			t.Fatal(err)
		}
		if want := fmt.Sprintf("ticket-%03d", i); got.ID != want {
			t.Fatalf("id = %s, want %s", got.ID, want)
		}
	}

	// Deleted tickets keep their file, so numbering continues past them.
	t2, err := s.ReadTicket("demo", "ticket-003")
	if err != nil {
		t.Fatal(err)
	}
	t2.Deleted = true
	if err := s.WriteTicket("demo", t2); err != nil {
		t.Fatal(err)
	}
	got, err := s.CreateTicket("demo", sampleTicket(""))
	if err != nil || got.ID != "ticket-004" {
		t.Fatalf("after delete: %+v, %v", got, err)
	}

	// Gaps and numbers beyond three digits use max + 1; unrelated files are ignored.
	dir := s.TicketsDir("demo")
	writeTicketFile(t, s, "ticket-999")
	for _, name := range []string{"notes.md", "ticket-1.md", ".ticket-005.md.tmp-1", "ticket-2000.txt"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("junk"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err = s.CreateTicket("demo", sampleTicket(""))
	if err != nil || got.ID != "ticket-1000" {
		t.Fatalf("after ticket-999: %+v, %v", got, err)
	}
	got, err = s.CreateTicket("demo", sampleTicket(""))
	if err != nil || got.ID != "ticket-1001" {
		t.Fatalf("after ticket-1000: %+v, %v", got, err)
	}

	listed, err := s.ListTicketIDs("demo")
	if err != nil {
		t.Fatal(err)
	}
	want := "ticket-001,ticket-002,ticket-003,ticket-004,ticket-999,ticket-1000,ticket-1001"
	if strings.Join(listed, ",") != want {
		t.Fatalf("list = %v, want %s", listed, want)
	}
}

func writeTicketFile(t *testing.T, s *Store, id string) {
	t.Helper()
	tk := sampleTicket("")
	tk.ID = id
	if err := s.WriteTicket("demo", tk); err != nil {
		t.Fatal(err)
	}
}

func TestCreateTicketConcurrentUniqueIDs(t *testing.T) {
	s := New(t.TempDir(), func(string) string { return "" })
	const n = 12
	var wg sync.WaitGroup
	ids := make(chan string, n)
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tk, err := s.CreateTicket("demo", sampleTicket(""))
			if err != nil {
				errs <- err
				return
			}
			ids <- tk.ID
		}()
	}
	wg.Wait()
	close(ids)
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for id := range ids {
		if seen[id] {
			t.Fatalf("duplicate id %s", id)
		}
		seen[id] = true
	}
	for i := 1; i <= n; i++ {
		if id := fmt.Sprintf("ticket-%03d", i); !seen[id] {
			t.Fatalf("missing %s in %v", id, seen)
		}
	}
}

// Readers do not take project.lock, so CreateTicket must never expose an empty
// or partially written ticket file.
func TestCreateTicketConcurrentReadersNeverSeePartialFile(t *testing.T) {
	s := New(t.TempDir(), func(string) string { return "" })
	body := strings.Repeat("long body line\n", 4096)
	stop := make(chan struct{})
	readerErr := make(chan error, 1)
	go func() {
		defer close(readerErr)
		for {
			select {
			case <-stop:
				return
			default:
			}
			listed, err := s.ListTicketIDs("demo")
			for _, id := range listed {
				if err == nil {
					_, err = s.ReadTicket("demo", id)
				}
			}
			if err != nil {
				readerErr <- err
				return
			}
		}
	}()
	for i := 0; i < 50; i++ {
		if _, err := s.CreateTicket("demo", sampleTicket(body)); err != nil {
			close(stop)
			t.Fatal(err)
		}
	}
	close(stop)
	if err := <-readerErr; err != nil {
		t.Fatalf("reader saw invalid ticket: %v", err)
	}
	assertNoTempFiles(t, s.TicketsDir("demo"))
	listed, err := s.ListTicketIDs("demo")
	if err != nil || len(listed) != 50 {
		t.Fatalf("list = %d tickets, %v", len(listed), err)
	}
	if last, err := s.ReadTicket("demo", listed[49]); err != nil || last.Body != body {
		t.Fatalf("last ticket = %s, %v", last.ID, err)
	}
}

func TestCreateTicketRefusesExistingFile(t *testing.T) {
	s := New(t.TempDir(), func(string) string { return "" })
	if _, err := s.CreateTicket("demo", sampleTicket("first")); err != nil {
		t.Fatal(err)
	}
	// A crash leftover temp file is ignored by listing and allocation.
	leftover := filepath.Join(s.TicketsDir("demo"), ".ticket-002.md.tmp-123")
	if err := os.WriteFile(leftover, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := s.CreateTicket("demo", sampleTicket("second"))
	if err != nil || got.ID != "ticket-002" {
		t.Fatalf("got %+v, %v", got, err)
	}
	all, err := s.ListTicketIDs("demo")
	if err != nil || len(all) != 2 {
		t.Fatalf("list = %v, %v", all, err)
	}
	// Exclusive publish never overwrites an existing ticket file.
	p := s.TicketPath("demo", "ticket-001")
	if err := WriteFileExclusive(p, []byte("clobber"), 0o644); !errors.Is(err, os.ErrExist) {
		t.Fatalf("err = %v, want ErrExist", err)
	}
	tk, err := s.ReadTicket("demo", "ticket-001")
	if err != nil || tk.Body != "first" {
		t.Fatalf("ticket-001 = %+v, %v", tk, err)
	}
}

func TestReadTicketNotFoundAndEmptyProject(t *testing.T) {
	s := New(t.TempDir(), func(string) string { return "" })
	if _, err := s.ReadTicket("demo", "ticket-001"); !errors.Is(err, ErrTicketNotFound) {
		t.Fatalf("err = %v", err)
	}
	tickets, err := s.ListTicketIDs("demo")
	if err != nil || len(tickets) != 0 {
		t.Fatalf("list = %v, %v", tickets, err)
	}
}

func TestCreateTicketRejectsInvalid(t *testing.T) {
	s := New(t.TempDir(), func(string) string { return "" })
	bad := sampleTicket("")
	bad.Title = " "
	if _, err := s.CreateTicket("demo", bad); err == nil {
		t.Fatal("empty title accepted")
	}
	if _, err := os.Stat(s.TicketPath("demo", "ticket-001")); !os.IsNotExist(err) {
		t.Fatal("invalid ticket was written")
	}
}
