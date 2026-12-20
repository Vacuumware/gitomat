// Package ids validates Gitomat identifiers and parses qualified
// <project>/<id> references (spec §2.2).
package ids

import (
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
)

func ValidProject(s string) bool  { return projectRe.MatchString(s) }
func ValidWorkflow(s string) bool { return workflowRe.MatchString(s) }
func ValidTicket(s string) bool   { return ticketRe.MatchString(s) }
func ValidRun(s string) bool      { return runRe.MatchString(s) }
func ValidStep(s string) bool     { return stepRe.MatchString(s) }
func ValidActor(s string) bool    { return actorRe.MatchString(s) }

// Ref is a qualified <project>/<id> reference to a ticket or run.
type Ref struct {
	Project string
	ID      string
}

func (r Ref) String() string { return r.Project + "/" + r.ID }

// ParseTicketRef parses "<project>/ticket-NNN".
func ParseTicketRef(s string) (Ref, error) {
	return parseRef(s, "ticket", ValidTicket)
}

// ParseRunRef parses "<project>/ticket-NNN-run-MMM".
func ParseRunRef(s string) (Ref, error) {
	return parseRef(s, "run", ValidRun)
}

func parseRef(s, kind string, valid func(string) bool) (Ref, error) {
	project, id, ok := strings.Cut(s, "/")
	if !ok {
		return Ref{}, fmt.Errorf("%s reference %q must be qualified as <project>/<%s-id>", kind, s, kind)
	}
	if !ValidProject(project) {
		return Ref{}, fmt.Errorf("invalid project name %q in %s reference %q", project, kind, s)
	}
	if !valid(id) {
		return Ref{}, fmt.Errorf("invalid %s id %q in reference %q", kind, id, s)
	}
	return Ref{Project: project, ID: id}, nil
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
