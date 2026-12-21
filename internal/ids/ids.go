// Package ids validates Gitomat identifiers, parses qualified <project>/<id>
// references, and converts stored IDs to their short display handles.
package ids

import (
	"cmp"
	"fmt"
	"regexp"
	"strings"
)

var (
	projectRe  = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	workflowRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
	ticketRe   = regexp.MustCompile(`^ticket-[0-9]{3,}$`)
	runRe      = regexp.MustCompile(`^ticket-[0-9]{3,}-run-[0-9]{3,}$`)
	stepRe     = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)
	actorRe    = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

	shortTicketRe = regexp.MustCompile(`^[0-9]{3,}$`)
	shortRunRe    = regexp.MustCompile(`^([0-9]{3,})-([0-9]{3,})$`)
)

func ValidProject(s string) bool  { return projectRe.MatchString(s) }
func ValidWorkflow(s string) bool { return workflowRe.MatchString(s) }
func ValidTicket(s string) bool   { return ticketRe.MatchString(s) }
func ValidRun(s string) bool      { return runRe.MatchString(s) }
func ValidStep(s string) bool     { return stepRe.MatchString(s) }
func ValidActor(s string) bool    { return actorRe.MatchString(s) }

// Ref is a qualified <project>/<id> reference to a ticket or run. ID is always
// a stored ID, never its short form.
type Ref struct {
	Project string
	ID      string
}

func (r Ref) String() string { return r.Project + "/" + r.ID }

// Handle returns the short display form: <project>/NNN for a ticket and
// <project>/NNN-MMM for a run. Digits are kept exactly, so handles are as
// unique as the IDs they stand for.
func (r Ref) Handle() string {
	return r.Project + "/" + strings.Replace(strings.TrimPrefix(r.ID, "ticket-"), "-run-", "-", 1)
}

// RunNumber returns the digits after "-run-", which name a run where its
// ticket is already known.
func RunNumber(runID string) string {
	_, number, _ := strings.Cut(runID, "-run-")
	return number
}

// TicketNumber returns the digits of a ticket ID, which name a ticket where its
// project is already known.
func TicketNumber(ticketID string) string { return strings.TrimPrefix(ticketID, "ticket-") }

// CompareTickets orders ticket IDs by number, however large. IDs with the same
// number, such as ticket-001 and ticket-0001, are ordered as text.
func CompareTickets(a, b string) int {
	return cmp.Or(compareNumbers(TicketNumber(a), TicketNumber(b)), strings.Compare(a, b))
}

// CompareRuns orders the run IDs of one ticket like CompareTickets orders
// ticket IDs.
func CompareRuns(a, b string) int {
	return cmp.Or(compareNumbers(RunNumber(a), RunNumber(b)), strings.Compare(a, b))
}

func compareNumbers(a, b string) int {
	a, b = strings.TrimLeft(a, "0"), strings.TrimLeft(b, "0")
	return cmp.Or(cmp.Compare(len(a), len(b)), strings.Compare(a, b))
}

// ParseTicketRef parses "<project>/ticket-NNN" or its handle "<project>/NNN".
func ParseTicketRef(s string) (Ref, error) {
	return parseRef(s, "ticket", storedTicket)
}

// ParseRunRef parses "<project>/ticket-NNN-run-MMM" or its handle
// "<project>/NNN-MMM".
func ParseRunRef(s string) (Ref, error) {
	return parseRef(s, "run", storedRun)
}

// storedTicket returns the stored form of a long or short ticket ID and
// whether it is valid.
func storedTicket(id string) (string, bool) {
	if shortTicketRe.MatchString(id) {
		id = "ticket-" + id
	}
	return id, ValidTicket(id)
}

// storedRun returns the stored form of a long or short run ID and whether it
// is valid.
func storedRun(id string) (string, bool) {
	if m := shortRunRe.FindStringSubmatch(id); m != nil {
		id = "ticket-" + m[1] + "-run-" + m[2]
	}
	return id, ValidRun(id)
}

func parseRef(s, kind string, stored func(string) (string, bool)) (Ref, error) {
	project, id, ok := strings.Cut(s, "/")
	if !ok {
		return Ref{}, fmt.Errorf("%s reference %q must be qualified as <project>/<%s-id>", kind, s, kind)
	}
	if !ValidProject(project) {
		return Ref{}, fmt.Errorf("invalid project name %q in %s reference %q", project, kind, s)
	}
	storedID, ok := stored(id)
	if !ok {
		return Ref{}, fmt.Errorf("invalid %s id %q in reference %q", kind, id, s)
	}
	return Ref{Project: project, ID: storedID}, nil
}

// ValidBranch reports whether name is a valid Git branch name, following the
// rules of git check-ref-format for refs/heads/<name> without invoking Git.
func ValidBranch(name string) bool {
	if name == "" || name == "@" || name == "HEAD" || strings.HasPrefix(name, "-") {
		return false
	}
	if strings.HasPrefix(name, "/") || strings.HasSuffix(name, "/") || strings.HasSuffix(name, ".") {
		return false
	}
	if strings.Contains(name, "..") || strings.Contains(name, "//") || strings.Contains(name, "@{") {
		return false
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f || strings.ContainsRune(" ~^:?*[\\", r) {
			return false
		}
	}
	for _, part := range strings.Split(name, "/") {
		if strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".lock") {
			return false
		}
	}
	return true
}
