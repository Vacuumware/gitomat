package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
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

// runUp runs the daemon in the foreground. The first SIGINT or SIGTERM
// drains it; the second force-stops it.
func runUp(inv *invocation) (output, error) {
	// The signals are registered before StartDaemon, so that one arriving
	// during startup reconciliation never kills the process, and stay
	// registered until runUp returns, so that a late one never kills it
	// mid-cleanup.
	sig := make(chan os.Signal, 2)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sig)
	forced, force := context.WithCancel(inv.ctx)
	defer force()
	drainRequested := make(chan struct{})
	go countSignals(forced, sig, inv.stderr, drainRequested, force)

	st, err := openStore(inv)
	if err != nil {
		return output{}, err
	}
	settings, err := upSettings(inv, st)
	if err != nil {
		return output{}, err
	}
	runs := app.NewRunCache()
	d, err := app.StartDaemon(forced, st, inv.getenv, app.DaemonOptions{
		Runners:  map[string]runner.Runner{"claude": runner.Claude{}, "codex": runner.Codex{}},
		Log:      inv.stderr,
		RunCache: runs,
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
			RunCache:       runs,
		}),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	defer srv.Close()
	// A failing server stops the daemon, but only a force-stop stops a drain.
	ctx, cancel := context.WithCancel(forced)
	defer cancel()
	served := make(chan error, 1)
	go func() {
		served <- srv.Serve(ln)
		cancel()
	}()
	forwardDrain(ctx, drainRequested, d.Drain)

	ready := upResult{Listen: ln.Addr().String(), PID: os.Getpid()}
	out := output{data: ready, text: fmt.Sprintf("listening on http://%s (pid %d)\n", ready.Listen, ready.PID)}
	writeOutput(inv.stdout, inv.json, out)
	out.written = true

	drained := d.Run(ctx) && finishDrain(forced, d, srv)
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

// countSignals closes drainRequested on the first signal and calls force on
// the second, with no time window between them. Later signals change
// nothing. It returns when ctx ends.
func countSignals(ctx context.Context, sig <-chan os.Signal, log io.Writer, drainRequested chan<- struct{}, force context.CancelFunc) {
	select {
	case <-sig:
	case <-ctx.Done():
		return
	}
	fmt.Fprintln(log, "drain requested; press Ctrl-C or send SIGTERM again to force-stop")
	close(drainRequested)
	select {
	case <-sig:
	case <-ctx.Done():
		return
	}
	fmt.Fprintln(log, "force-stop requested")
	force()
}

// forwardDrain calls drain once drainRequested is closed, unless ctx ends
// first. A drain already requested, such as during startup, is applied before
// forwardDrain returns, so that Run's first schedule claims nothing.
func forwardDrain(ctx context.Context, drainRequested <-chan struct{}, drain func()) {
	select {
	case <-drainRequested:
		drain()
		return
	default:
	}
	go func() {
		select {
		case <-drainRequested:
			drain()
		case <-ctx.Done():
		}
	}()
}

// finishDrain lets the web requests in flight return, such as a merge that is
// landing, and then runs the daemon's final pass until it succeeds. It has
// no deadline: only a force-stop (forced) cuts it short, in which case it
// reports false.
func finishDrain(forced context.Context, d *app.Daemon, srv *http.Server) bool {
	if err := srv.Shutdown(forced); err != nil {
		return false
	}
	for {
		err := d.FinalPass(forced)
		if err == nil {
			return true
		}
		select {
		case <-forced.Done():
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
