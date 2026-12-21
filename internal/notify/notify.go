// Package notify runs the operator's notify.command with one JSON event on
// stdin.
package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"syscall"
	"time"
)

// waitDelay bounds how long Send waits for a stdin that is still held open
// after the command exited or was killed.
const waitDelay = time.Second

// Event is the JSON payload of a notification: a run entered State.
type Event struct {
	SchemaVersion int       `json:"schema_version"`
	TS            time.Time `json:"ts"`
	Project       string    `json:"project"`
	TicketID      string    `json:"ticket_id"`
	RunID         string    `json:"run_id"`
	Handle        string    `json:"handle"`
	Title         string    `json:"title"`
	Workflow      string    `json:"workflow"`
	State         string    `json:"state"`
	Reason        string    `json:"reason"`
	BaseSHA       string    `json:"base_sha"`
	HeadSHA       string    `json:"head_sha"`
}

// Send runs argv directly, never via a shell, writes e as one JSON line to its
// stdin, and waits for it to exit. On timeout the command's whole process group
// is killed, so that a script does not leave a hanging child behind.
func Send(argv []string, timeout time.Duration, e Event) error {
	payload, err := json.Marshal(e)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Stdin = bytes.NewReader(append(payload, '\n'))
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = waitDelay
	err = cmd.Run()
	if err != nil && ctx.Err() != nil {
		return fmt.Errorf("timed out after %s", timeout)
	}
	return err
}
