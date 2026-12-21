package cli

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/vacuumware/gitomat/internal/app"
	"github.com/vacuumware/gitomat/internal/store"
)

func openStore(inv *invocation) (*store.Store, error) {
	st, err := store.Open(inv.getenv)
	if err != nil {
		return nil, app.Errorf(app.CodeIO, "resolve state directory: %v", err)
	}
	return st, nil
}

// resolveActor returns --actor if given, else GM_ACTOR. An explicitly given
// --actor wins even when empty, so "--actor=" is rejected instead of silently
// falling back to the environment.
func resolveActor(inv *invocation) (string, error) {
	actor, ok := inv.args.value("actor")
	if !ok {
		actor = inv.getenv("GM_ACTOR")
	}
	if actor == "" {
		return "", app.Errorf(app.CodeActorRequired, "an actor is required: pass --actor <name> or set GM_ACTOR")
	}
	return actor, nil
}

// readTextFlag implements the explicit stdin rule shared by --body and
// --comment: "-" reads stdin until EOF; any other value is used verbatim and
// stdin is never touched.
func readTextFlag(inv *invocation, name string) (string, error) {
	v, ok := inv.args.value(name)
	if !ok || v != "-" {
		return v, nil
	}
	data, err := io.ReadAll(inv.stdin)
	if err != nil {
		return "", app.Errorf(app.CodeIO, "read --%s from stdin: %v", name, err)
	}
	return string(data), nil
}

func runTicketNew(inv *invocation) (output, error) {
	title, ok := inv.args.value("title")
	if !ok {
		return output{}, usageErrorf("gm ticket new: --title is required")
	}
	workflow, ok := inv.args.value("workflow")
	if ok && workflow == "" {
		return output{}, usageErrorf("gm ticket new: --workflow must not be empty")
	}
	// The actor is resolved before stdin is read so a missing actor fails fast
	// instead of first waiting for input.
	actor, err := resolveActor(inv)
	if err != nil {
		return output{}, err
	}
	st, err := openStore(inv)
	if err != nil {
		return output{}, err
	}
	body, err := readTextFlag(inv, "body")
	if err != nil {
		return output{}, err
	}
	t, err := app.TicketNew(inv.ctx, st, inv.getenv, app.TicketNewRequest{
		Project:  inv.args.positional[0],
		Title:    title,
		Body:     body,
		Workflow: workflow,
		Actor:    actor,
	})
	if err != nil {
		return output{}, err
	}
	return output{data: t, text: fmt.Sprintf("created %s/%s\n", t.Project, t.TicketID)}, nil
}

func runTicketList(inv *invocation) (output, error) {
	st, err := openStore(inv)
	if err != nil {
		return output{}, err
	}
	project := ""
	if len(inv.args.positional) == 1 {
		project = inv.args.positional[0]
	}
	res, err := app.TicketList(st, project)
	if err != nil {
		return output{}, err
	}
	return output{data: res, text: ticketTable(res.Tickets)}, nil
}

func ticketTable(tickets []app.Ticket) string {
	if len(tickets) == 0 {
		return "(no tickets)\n"
	}
	var b strings.Builder
	w := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "TICKET\tWORKFLOW\tCREATED_BY\tTITLE")
	for _, t := range tickets {
		fmt.Fprintf(w, "%s/%s\t%s\t%s\t%s\n", t.Project, t.TicketID, t.Workflow, t.CreatedBy, t.Title)
	}
	w.Flush()
	return b.String()
}

func runTicketShow(inv *invocation) (output, error) {
	st, err := openStore(inv)
	if err != nil {
		return output{}, err
	}
	t, err := app.TicketShow(st, inv.args.positional[0])
	if err != nil {
		return output{}, err
	}
	return output{data: t, text: ticketText(t)}, nil
}

func ticketText(t app.Ticket) string {
	var b strings.Builder
	marker := ""
	if t.Deleted {
		marker = " [deleted]"
	}
	fmt.Fprintf(&b, "ticket      %s/%s%s\n", t.Project, t.TicketID, marker)
	fmt.Fprintf(&b, "title       %s\n", t.Title)
	fmt.Fprintf(&b, "workflow    %s\n", t.Workflow)
	fmt.Fprintf(&b, "created_at  %s\n", t.CreatedAt.Format(time.RFC3339))
	fmt.Fprintf(&b, "created_by  %s\n", t.CreatedBy)
	if t.Body != "" {
		b.WriteString("\n" + t.Body)
		if !strings.HasSuffix(t.Body, "\n") {
			b.WriteString("\n")
		}
	}
	return b.String()
}

func runTicketDelete(inv *invocation) (output, error) {
	st, err := openStore(inv)
	if err != nil {
		return output{}, err
	}
	res, err := app.TicketDelete(inv.ctx, st, inv.getenv, inv.args.positional[0])
	if err != nil {
		return output{}, err
	}
	text := fmt.Sprintf("deleted %s/%s\n", res.Project, res.TicketID)
	if res.Idempotent {
		text = fmt.Sprintf("deleted %s/%s (already deleted)\n", res.Project, res.TicketID)
	}
	return output{data: res, text: text}, nil
}
