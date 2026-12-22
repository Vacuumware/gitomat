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

// runUp runs the daemon in the foreground until SIGINT or SIGTERM.
func runUp(inv *invocation) (output, error) {
	ctx, stop := signal.NotifyContext(inv.ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	st, err := openStore(inv)
	if err != nil {
		return output{}, err
	}
	settings, err := upSettings(inv, st)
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
