package store

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/vacuumware/gitomat/internal/ids"
)

// ErrTicketNotFound is returned when a ticket file does not exist.
var ErrTicketNotFound = errors.New("ticket not found")

// TicketError reports a ticket file whose content violates the schema (§2.5).
type TicketError struct {
	Path string
	Msg  string
}

func (e *TicketError) Error() string { return fmt.Sprintf("invalid ticket %s: %s", e.Path, e.Msg) }

// Ticket is a ticket file: strict YAML frontmatter plus a free-form Markdown
// body. Milestone is written only when set and Deleted only when true.
type Ticket struct {
	ID        string    `yaml:"id"`
	Title     string    `yaml:"title"`
	Workflow  string    `yaml:"workflow"`
	CreatedAt time.Time `yaml:"created_at"`
	CreatedBy string    `yaml:"created_by"`
	Milestone string    `yaml:"milestone,omitempty"`
	Deleted   bool      `yaml:"deleted,omitempty"`
	Body      string    `yaml:"-"`
}

// Validate checks the frontmatter rules shared by reads and writes.
func (t Ticket) Validate() error {
	switch {
	case !ids.ValidTicket(t.ID):
		return fmt.Errorf("id %q must match ^ticket-[0-9]{3,}$", t.ID)
	case strings.TrimSpace(t.Title) == "":
		return errors.New("title must not be empty")
	case !ids.ValidWorkflow(t.Workflow):
		return fmt.Errorf("workflow %q must match ^[a-z0-9][a-z0-9-]{0,63}$", t.Workflow)
	case t.CreatedAt.IsZero():
		return errors.New("created_at is required")
	case !ids.ValidActor(t.CreatedBy):
		return fmt.Errorf("created_by %q must match ^[A-Za-z0-9._-]{1,64}$", t.CreatedBy)
	}
	if t.Milestone != "" {
		return CheckMilestone(t.Milestone)
	}
	return nil
}

const frontmatterDelim = "---"

// EncodeTicket renders a ticket as YAML frontmatter followed by a blank line
// and the body. A title-only ticket ends right after the closing delimiter.
func EncodeTicket(t Ticket) ([]byte, error) {
	if err := t.Validate(); err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	buf.WriteString(frontmatterDelim + "\n")
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	t.CreatedAt = t.CreatedAt.UTC()
	if err := enc.Encode(t); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	buf.WriteString(frontmatterDelim + "\n")
	if t.Body != "" {
		buf.WriteString("\n" + t.Body)
	}
	return buf.Bytes(), nil
}

// DecodeTicket strictly parses a ticket file. path is used in error messages
// and its base name must equal the frontmatter id.
func DecodeTicket(path string, data []byte) (Ticket, error) {
	fail := func(format string, args ...any) (Ticket, error) {
		return Ticket{}, &TicketError{Path: path, Msg: fmt.Sprintf(format, args...)}
	}
	front, body, err := splitFrontmatter(string(data))
	if err != nil {
		return fail("%v", err)
	}
	dec := yaml.NewDecoder(strings.NewReader(front))
	dec.KnownFields(true)
	var t Ticket
	if err := dec.Decode(&t); err != nil {
		if errors.Is(err, io.EOF) {
			return fail("frontmatter is empty")
		}
		return fail("%v", err)
	}
	var extra yaml.Node
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return fail("frontmatter must contain exactly one YAML document")
	}
	if err := checkMilestoneScalar(front); err != nil {
		return fail("%v", err)
	}
	if err := t.Validate(); err != nil {
		return fail("%v", err)
	}
	if want := strings.TrimSuffix(filepath.Base(path), ".md"); t.ID != want {
		return fail("id %q does not match file name %s.md", t.ID, want)
	}
	t.Body = body
	return t, nil
}

// checkMilestoneScalar requires a milestone key, when present, to hold a
// non-empty string, because an empty or null value decodes the same as an
// omitted key and numbers would silently become strings.
func checkMilestoneScalar(front string) error {
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(front), &doc); err != nil || len(doc.Content) != 1 {
		return err
	}
	n := mappingValue(doc.Content[0], "milestone")
	if n != nil && (n.Kind != yaml.ScalarNode || n.ShortTag() != "!!str" || n.Value == "") {
		return fmt.Errorf("line %d: milestone must be a non-empty string when set; omit the key for a ticket without one", n.Line)
	}
	return nil
}

// splitFrontmatter separates "---\n<yaml>---\n[\n]<body>". The single blank
// line EncodeTicket writes between the delimiter and the body is not part of
// the body.
func splitFrontmatter(s string) (front, body string, err error) {
	rest, ok := strings.CutPrefix(s, frontmatterDelim+"\n")
	if !ok {
		return "", "", errors.New("file must start with a --- frontmatter line")
	}
	for offset := 0; offset <= len(rest); {
		line, after, found := strings.Cut(rest[offset:], "\n")
		if line == frontmatterDelim {
			body := ""
			if found {
				body = strings.TrimPrefix(after, "\n")
			}
			return rest[:offset], body, nil
		}
		if !found {
			break
		}
		offset += len(line) + 1
	}
	return "", "", errors.New("frontmatter is not closed by a --- line")
}

func (s *Store) TicketPath(project, id string) string {
	return filepath.Join(s.TicketsDir(project), id+".md")
}

// LockProject acquires the project's project.lock, which serializes ticket ID
// allocation, ticket updates, and run creation.
func (s *Store) LockProject(project string) (*Lock, error) {
	return AcquireLock(s.ProjectLockPath(project))
}

// ReadTicket reads and validates one ticket, returning ErrTicketNotFound if
// its file does not exist.
func (s *Store) ReadTicket(project, id string) (Ticket, error) {
	path := s.TicketPath(project, id)
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return Ticket{}, fmt.Errorf("%s: %w", ids.Ref{Project: project, ID: id}.Handle(), ErrTicketNotFound)
	}
	if err != nil {
		return Ticket{}, err
	}
	return DecodeTicket(path, data)
}

// ListTicketIDs returns the ID of every ticket file of a project, including
// deleted and invalid ones, in ascending numeric order. A project without a
// tickets/ directory has none.
func (s *Store) ListTicketIDs(project string) ([]string, error) {
	entries, err := os.ReadDir(s.TicketsDir(project))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var ticketIDs []string
	for _, e := range entries {
		id, ok := strings.CutSuffix(e.Name(), ".md")
		if ok && ids.ValidTicket(id) && e.Type().IsRegular() {
			ticketIDs = append(ticketIDs, id)
		}
	}
	slices.SortFunc(ticketIDs, ids.CompareTickets)
	return ticketIDs, nil
}

// CreateTicket allocates the next ticket ID (max existing + 1) under
// project.lock and publishes the ticket file atomically and exclusively, so
// unlocked readers never see a partially written ticket. The ID field of t is
// ignored and set on the returned ticket. Soft-deleted ticket files stay on
// disk, so IDs are never reused.
func (s *Store) CreateTicket(project string, t Ticket) (Ticket, error) {
	if err := os.MkdirAll(s.TicketsDir(project), 0o755); err != nil {
		return Ticket{}, err
	}
	l, err := s.LockProject(project)
	if err != nil {
		return Ticket{}, err
	}
	defer l.Release()

	existing, err := s.ListTicketIDs(project)
	if err != nil {
		return Ticket{}, err
	}
	next := uint64(1)
	if len(existing) > 0 {
		last := existing[len(existing)-1]
		n, err := strconv.ParseUint(strings.TrimPrefix(last, "ticket-"), 10, 64)
		if err != nil {
			return Ticket{}, fmt.Errorf("ticket number out of range: %s.md", last)
		}
		next = n + 1
	}
	t.ID = fmt.Sprintf("ticket-%03d", next)
	data, err := EncodeTicket(t)
	if err != nil {
		return Ticket{}, err
	}
	if err := WriteFileExclusive(s.TicketPath(project, t.ID), data, 0o644); err != nil {
		return Ticket{}, err
	}
	return t, nil
}

// WriteTicket atomically replaces an existing ticket file. Callers must hold
// project.lock.
func (s *Store) WriteTicket(project string, t Ticket) error {
	data, err := EncodeTicket(t)
	if err != nil {
		return err
	}
	return WriteFileAtomic(s.TicketPath(project, t.ID), data, 0o644)
}
