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
)

// upResult is the readiness payload of `gm up`.
type upResult struct {
	Listen string `json:"listen"`
	PID    int    `json:"pid"`
}

// runUp runs the daemon in the foreground until SIGINT or SIGTERM.
func runUp(inv *invocation) (output, error) {
	ctx, stop := signal.NotifyContext(inv.ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	st, err := openStore(inv)
	if err != nil {
		return output{}, err
	}
	addr, err := listenAddress(inv, st)
	if err != nil {
		return output{}, err
	}
	d, err := app.StartDaemon(ctx, st, inv.getenv, app.DaemonOptions{
		Runners: map[string]runner.Runner{"claude": runner.Claude{}, "codex": runner.Codex{}},
		Log:     inv.stderr,
	})
	if err != nil {
		return output{}, err
	}
	defer d.Close()

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return output{}, app.Errorf(app.CodeIO, "listen on %s: %v", addr, err)
	}
	// The listener serves no pages: every path is a 404.
	srv := &http.Server{
		Handler:           http.NotFoundHandler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	defer srv.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	served := make(chan error, 1)
	go func() {
		served <- srv.Serve(ln)
		cancel()
	}()

	ready := upResult{Listen: ln.Addr().String(), PID: os.Getpid()}
	out := output{data: ready, text: fmt.Sprintf("listening on http://%s (pid %d)\n", ready.Listen, ready.PID)}
	writeOutput(inv.stdout, inv.json, out)
	out.written = true

	d.Run(ctx)
	srv.Close()
	if err := <-served; !errors.Is(err, http.ErrServerClosed) {
		return out, app.Errorf(app.CodeIO, "http server: %v", err)
	}
	return out, nil
}

// listenAddress returns --listen, else GM_LISTEN, else config.listen.
func listenAddress(inv *invocation, st *store.Store) (string, error) {
	if addr, ok := inv.args.value("listen"); ok {
		if err := store.ValidateListen(addr); err != nil {
			return "", app.Errorf(app.CodeValidation, "--listen: %v", err)
		}
		return addr, nil
	}
	_, settings, err := app.LoadSettings(st, inv.getenv)
	return settings.Listen, err
}
