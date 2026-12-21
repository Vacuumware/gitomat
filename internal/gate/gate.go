package gate

import "regexp"

const (
	Merge   = "merge"
	Resume  = "resume"
	Approve = "approve"
	Revise  = "revise"
	Update  = "update"
	Stop    = "stop"
)

var prefix = regexp.MustCompile("^[0-9a-f]{7,40}$")

type Decision struct {
	Code       string
	Idempotent bool
}
