package cli

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/vacuumware/gitomat/internal/app"
	"github.com/vacuumware/gitomat/internal/ids"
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
	milestone, _ := inv.args.value("milestone")
	t, err := app.TicketNew(inv.ctx, st, inv.getenv, app.TicketNewRequest{
		Project:   inv.args.positional[0],
		Title:     title,
		Body:      body,
		Workflow:  workflow,
		Milestone: milestone,
		Actor:     actor,
	})
	if err != nil {
		return output{}, err
	}
	return output{data: t, text: "created " + t.Handle() + "\n"}, nil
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
	// A given --milestone filters even when empty, which selects the tickets
	// without a milestone.
	var milestone *string
	if m, ok := inv.args.value("milestone"); ok {
		milestone = &m
	}
	res, err := app.TicketList(inv.ctx, st, inv.getenv, project, milestone)
	if err != nil {
		return output{}, err
	}
	return output{data: res, text: ticketListText(res)}, nil
}

func ticketListText(res app.TicketListResult) string {
	var b strings.Builder
	if len(res.Tickets) == 0 {
		b.WriteString("(no tickets)\n")
	} else {
		w := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "TICKET\tPHASE\tMILESTONE\tWORKFLOW\tCREATED_BY\tTITLE")
		for _, t := range res.Tickets {
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", t.Handle(), t.Phase, t.Milestone, orNone(t.Workflow), orNone(t.CreatedBy), t.Title)
		}
		w.Flush()
	}
	for _, p := range res.Projects {
		writeProblems(&b, p.Problems)
	}
	for _, t := range res.Tickets {
		writeProblems(&b, t.Problems)
	}
	return b.String()
}

func writeProblems(b *strings.Builder, problems []string) {
	for _, problem := range problems {
		fmt.Fprintf(b, "problem     %s\n", oneLine(problem))
	}
}

func runTicketShow(inv *invocation) (output, error) {
	st, err := openStore(inv)
	if err != nil {
		return output{}, err
	}
	t, err := app.TicketShow(inv.ctx, st, inv.getenv, inv.args.positional[0])
	if err != nil {
		return output{}, err
	}
	return output{data: t, text: ticketText(t)}, nil
}

func ticketText(t app.TicketDetail) string {
	var b strings.Builder
	marker, createdAt := "", ""
	if t.Deleted {
		marker = " [deleted]"
	}
	if !t.CreatedAt.IsZero() {
		createdAt = t.CreatedAt.Format(time.RFC3339)
	}
	fmt.Fprintf(&b, "ticket      %s%s\n", t.Handle(), marker)
	fmt.Fprintf(&b, "title       %s\n", t.Title)
	fmt.Fprintf(&b, "phase       %s\n", t.Phase)
	if t.Milestone != "" {
		fmt.Fprintf(&b, "milestone   %s\n", t.Milestone)
	}
	if p := t.Progress; p != nil {
		steps := make([]string, len(p.Steps))
		for i, s := range p.Steps {
			steps[i] = s.Step + " " + s.Status
		}
		fmt.Fprintf(&b, "steps       %s: %s\n", ids.RunNumber(p.RunID), strings.Join(steps, ", "))
	}
	fmt.Fprintf(&b, "workflow    %s\n", orNone(t.Workflow))
	fmt.Fprintf(&b, "created_at  %s\n", orNone(createdAt))
	fmt.Fprintf(&b, "created_by  %s\n", orNone(t.CreatedBy))
	writeProblems(&b, t.Problems)
	b.WriteString("\n")
	if len(t.Runs) == 0 {
		b.WriteString("(no runs)\n")
	} else {
		// The ticket is named above, so the run number is enough.
		b.WriteString(runTable(t.Runs, func(r app.RunSummary) string { return ids.RunNumber(r.RunID) }))
	}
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
	text := "deleted " + handle(res.Project, res.TicketID)
	if res.Idempotent {
		text += " (already deleted)"
	}
	return output{data: res, text: text + "\n"}, nil
}

func runTicketEdit(inv *invocation) (output, error) {
	milestone, ok := inv.args.value("milestone")
	if !ok {
		return output{}, usageErrorf("gm ticket edit: --milestone is required (--milestone \"\" clears it)")
	}
	actor, err := resolveActor(inv)
	if err != nil {
		return output{}, err
	}
	st, err := openStore(inv)
	if err != nil {
		return output{}, err
	}
	res, err := app.TicketEdit(inv.ctx, st, inv.getenv, inv.args.positional[0], milestone, actor)
	if err != nil {
		return output{}, err
	}
	shown := res.Milestone
	if shown == "" {
		shown = "cleared"
	}
	return output{data: res, text: "milestone " + handle(res.Project, res.TicketID) + " " + shown + "\n"}, nil
}
