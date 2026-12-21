package app

import (
	"sync"

	"github.com/vacuumware/gitomat/internal/notify"
	"github.com/vacuumware/gitomat/internal/runstate"
	"github.com/vacuumware/gitomat/internal/store"
)

// notifier runs notify.command for the status changes the daemon observes in
// run logs, so no command, request, or step ever waits for the hook. Its state
// is in memory: the runs that exist when a project is first scanned completely
// are history and are never notified, and events written while no daemon runs
// are never notified. It is used by one goroutine at a time.
type notifier struct {
	logf    func(format string, args ...any)
	sending sync.WaitGroup
	// scanned holds the projects whose runs have been listed successfully.
	scanned map[string]bool
	// cursors holds, per run, the seq of the last event observed.
	cursors map[string]int
	// history holds the runs that existed before their project was scanned
	// but could not be read yet; they are history when first read.
	history map[string]bool
}

func newNotifier(logf func(format string, args ...any)) *notifier {
	return &notifier{logf: logf, scanned: map[string]bool{}, cursors: map[string]int{}, history: map[string]bool{}}
}

// observe sends one notification, in the background, for every event since
// the last observation of a run that changed its status into a state cfg
// notifies about. runs are the readable runs of project and failed its
// problems by run ID, "" meaning its runs could not be listed. A trailing
// partial line of a log is not an event yet, so it is observed once it is
// complete.
func (n *notifier) observe(project string, runs []*run, failed map[string]error, cfg store.Notify) {
	scanned := n.scanned[project]
	for _, r := range runs {
		key := project + "/" + r.id
		after, seen := n.cursors[key]
		n.cursors[key] = r.events[len(r.events)-1].Seq
		history := !seen && (!scanned || n.history[key])
		delete(n.history, key)
		if history || len(cfg.Command) == 0 {
			continue
		}
		for _, c := range statusChanges(r.events, after) {
			if cfg.Enabled(c.state.Status) {
				n.send(r, c, cfg)
			}
		}
	}
	if scanned || failed[""] != nil {
		return
	}
	for id := range failed {
		if _, seen := n.cursors[project+"/"+id]; !seen {
			n.history[project+"/"+id] = true
		}
	}
	n.scanned[project] = true
}

// wait waits for the notifications in flight.
func (n *notifier) wait() { n.sending.Wait() }

func (n *notifier) send(r *run, c statusChange, cfg store.Notify) {
	n.sending.Add(1)
	go func() {
		defer n.sending.Done()
		// An unreadable ticket snapshot costs the title, not the notification.
		ticket, _ := r.frozenTicket()
		err := notify.Send(cfg.Command, cfg.EffectiveTimeout(), notify.Event{
			SchemaVersion: 1,
			TS:            c.event.TS.UTC(),
			Project:       r.project,
			TicketID:      r.ticketID(),
			RunID:         r.id,
			Handle:        r.handle(),
			Title:         ticket.Title,
			Workflow:      detailString(r.queued(), "workflow"),
			State:         c.state.Status,
			Reason:        c.state.Reason,
			BaseSHA:       c.state.BaseSHA,
			HeadSHA:       c.state.HeadSHA,
		})
		if err != nil {
			n.logf("gm: notify %s %s: %v\n", r.handle(), c.state.Status, err)
		}
	}()
}

// statusChange is an event that changed a run's status, and the state after it.
type statusChange struct {
	event runstate.Event
	state runstate.State
}

// statusChanges replays events and returns those after seq that changed the
// status. Events a final run ignores change nothing.
func statusChanges(events []runstate.Event, after int) []statusChange {
	var s runstate.State
	var changes []statusChange
	for _, e := range events {
		prev := s.Status
		if err := s.Apply(e); err != nil {
			break
		}
		if e.Seq > after && s.Status != prev {
			changes = append(changes, statusChange{e, s})
		}
	}
	return changes
}
