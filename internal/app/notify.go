package app

import (
	"errors"
	"fmt"
	"slices"

	"github.com/vacuumware/gitomat/internal/notify"
	"github.com/vacuumware/gitomat/internal/runstate"
	"github.com/vacuumware/gitomat/internal/store"
)

// notify runs notify.command if it is configured for the state the run just
// entered with event e. It is best-effort: a failure is only logged. It waits
// for the command, because a notification still in flight would be lost when a
// short-lived CLI process exits.
func (r *run) notify(e runstate.Event) {
	if !slices.Contains(store.NotifyStates, r.state.Status) {
		return
	}
	if err := r.sendNotification(e); err != nil {
		fmt.Fprintf(r.st.Log, "gm: notify %s %s: %v\n", r.handle(), r.state.Status, err)
	}
}

func (r *run) sendNotification(e runstate.Event) error {
	cfg, err := r.st.LoadConfig()
	if errors.Is(err, store.ErrNoConfig) {
		return nil
	}
	if err != nil {
		return err
	}
	if !cfg.Notify.Enabled(r.state.Status) {
		return nil
	}
	// An unreadable ticket snapshot costs the title, not the notification.
	ticket, _ := r.frozenTicket()
	return notify.Send(cfg.Notify.Command, cfg.Notify.EffectiveTimeout(), notify.Event{
		SchemaVersion: 1,
		TS:            e.TS.UTC(),
		Project:       r.project,
		TicketID:      r.ticketID(),
		RunID:         r.id,
		Handle:        r.handle(),
		Title:         ticket.Title,
		Workflow:      detailString(r.queued(), "workflow"),
		State:         r.state.Status,
		Reason:        r.state.Reason,
		BaseSHA:       r.state.BaseSHA,
		HeadSHA:       r.state.HeadSHA,
	})
}
