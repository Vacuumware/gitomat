// Package app holds the orchestrator use-cases shared by the CLI and web
// adapters. Adapters parse input, call these functions, and render results.
package app

import "fmt"

// Machine-readable error codes (spec §6.2). The CLI maps them to exit codes.
const (
	CodeUsage           = "usage_error"
	CodeNotFound        = "not_found"
	CodeValidation      = "validation_error"
	CodeInvalidConfig   = "invalid_config"
	CodeProjectExists   = "project_exists"
	CodeBranchRequired  = "branch_required"
	CodeIO              = "io_error"
	CodeWorkerForbidden = "worker_forbidden"
	CodeActorRequired   = "actor_required"

	CodeStaleBranch       = "stale_branch"
	CodeRepoDirty         = "repo_dirty"
	CodeLandPending       = "land_pending"
	CodeAncestryViolation = "ancestry_violation"
	CodeProtectedPath     = "protected_path"

	CodeTicketBusy         = "ticket_busy"
	CodeTicketDeleted      = "ticket_deleted"
	CodeTicketHasActiveRun = "ticket_has_active_run"
	CodeInvalidState       = "invalid_state"
	CodeSuperseded         = "superseded"
	CodeStopped            = "stopped"
	CodeGateDecided        = "gate_decided"
	CodeStaleSHA           = "stale_sha"
	CodeRefMismatch        = "ref_mismatch"
	CodeCommentRequired    = "comment_required"
	CodeNotStale           = "not_stale"
	CodeWorkflowChanged    = "workflow_changed"
	CodeMergeConflict      = "merge_conflict"
	CodeCorruptLog         = "corrupt_log"
	CodeDaemonRunning      = "daemon_running"
)

// Error is a use-case failure with a stable code, a human message, and
// optional structured detail.
type Error struct {
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Detail  map[string]any `json:"detail,omitempty"`
}

func (e *Error) Error() string { return e.Message }

// Errorf returns an *Error with the given code and formatted message.
func Errorf(code, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}
