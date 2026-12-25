package cli

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/vacuumware/gitomat/internal/app"
	"github.com/vacuumware/gitomat/internal/runner"
	"github.com/vacuumware/gitomat/internal/store"
	"github.com/vacuumware/gitomat/internal/web"
)

// upResult is the readiness payload of `gm up`.
type upResult struct {
	Listen string `json:"listen"`
	PID    int    `json:"pid"`
}

// runUp runs the daemon in the foreground until SIGINT or SIGTERM, or until
// it has drained after SIGUSR1.
func runUp(inv *invocation) (output, error) {
	// All three signals are registered before StartDaemon. A SIGUSR1 during
	// startup reconciliation waits in drain until the daemon exists.
	stopped, stop := signal.NotifyContext(inv.ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	drain := make(chan os.Signal, 1)
	signal.Notify(drain, syscall.SIGUSR1)
	// Ignored rather than unregistered, because the default action of a late
	// SIGUSR1 would kill the process on its way out.
	defer signal.Ignore(syscall.SIGUSR1)
	st, err := openStore(inv)
	if err != nil {
		return output{}, err
	}
	settings, err := upSettings(inv, st)
	if err != nil {
		return output{}, err
	}
	d, err := app.StartDaemon(stopped, st, inv.getenv, app.DaemonOptions{
		Runners: map[string]runner.Runner{"claude": runner.Claude{}, "codex": runner.Codex{}},
		Log:     inv.stderr,
	})
	if err != nil {
		return output{}, err
	}
	defer d.Close()

	ln, err := net.Listen("tcp", settings.Listen)
	if err != nil {
		return output{}, app.Errorf(app.CodeIO, "listen on %s: %v", settings.Listen, err)
	}
	srv := &http.Server{
		Handler: web.Handler(st, inv.getenv, web.Options{
			// The bound address differs from the configured one for port 0 and
			// for "localhost"; a browser may use either.
			Listen:         []string{settings.Listen, ln.Addr().String()},
			AllowedOrigin:  settings.AllowedOrigin,
			GmarkScriptURL: settings.GmarkScriptURL,
			Wake:           d.Wake,
			Log:            inv.stderr,
		}),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	defer srv.Close()
	// A failing server stops the daemon, but only a signal stops a drain.
	ctx, cancel := context.WithCancel(stopped)
	defer cancel()
	served := make(chan error, 1)
	go func() {
		served <- srv.Serve(ln)
		cancel()
	}()
	forwardDrain(ctx, drain, d.Drain)

	ready := upResult{Listen: ln.Addr().String(), PID: os.Getpid()}
	out := output{data: ready, text: fmt.Sprintf("listening on http://%s (pid %d)\n", ready.Listen, ready.PID)}
	writeOutput(inv.stdout, inv.json, out)
	out.written = true

	drained := d.Run(ctx) && finishDrain(stopped, d, srv)
	srv.Close()
	if err := <-served; !errors.Is(err, http.ErrServerClosed) {
		return out, app.Errorf(app.CodeIO, "http server: %v", err)
	}
	if err := d.Close(); err != nil {
		return out, err
	}
	if drained {
		fmt.Fprintln(inv.stderr, "drained; exiting")
	}
	return out, nil
}

// forwardDrain calls drain for the first signal on sig until ctx ends. A
// signal already pending, such as one that arrived during startup, is handled
// before forwardDrain returns, so that Run's first schedule claims nothing.
func forwardDrain(ctx context.Context, sig <-chan os.Signal, drain func()) {
	select {
	case <-sig:
		drain()
		return
	default:
	}
	go func() {
		select {
		case <-sig:
			drain()
		case <-ctx.Done():
		}
	}()
}

// finishDrain lets the web requests in flight return, such as a merge that is
// landing, and then runs the daemon's final pass until it succeeds. It has
// no deadline: only SIGINT or SIGTERM (stopped) cuts it short, in which case
// it reports false.
func finishDrain(stopped context.Context, d *app.Daemon, srv *http.Server) bool {
	if err := srv.Shutdown(stopped); err != nil {
		return false
	}
	for {
		err := d.FinalPass(stopped)
		if err == nil {
			return true
		}
		select {
		case <-stopped.Done():
			return false
		case <-time.After(d.PollInterval()):
		}
	}
}

// upSettings returns the effective settings. The listen address is --listen,
// else GM_LISTEN, else config.listen.
func upSettings(inv *invocation, st *store.Store) (store.Settings, error) {
	addr, override := inv.args.value("listen")
	if override {
		if err := store.ValidateListen(addr); err != nil {
			return store.Settings{}, app.Errorf(app.CodeValidation, "--listen: %v", err)
		}
	}
	_, settings, err := app.LoadSettings(st, inv.getenv)
	if err != nil {
		return store.Settings{}, err
	}
	if override {
		settings.Listen = addr
	}
	return settings, nil
}
