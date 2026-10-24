// Command firm runs the multi-agent crypto paper-trading firm and its dashboard.
package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"cryptofirm/internal/config"
	"cryptofirm/internal/events"
	"cryptofirm/internal/firm"
	"cryptofirm/internal/server"
	"cryptofirm/web"
)

func main() {
	cfg := config.Load()
	if len(os.Args) > 1 && os.Args[1] == "-healthcheck" {
		os.Exit(healthcheck(cfg.Addr))
	}
	if err := os.MkdirAll(cfg.DataDir, 0o755); err != nil {
		log.Fatal(err)
	}
	st, err := openStore(cfg)
	if err != nil {
		log.Fatal(err)
	}
	defer st.Close()

	bus := events.NewBus()
	f, err := firm.New(cfg, st, bus)
	if err != nil {
		log.Fatal(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	f.Start(ctx)

	static, err := fs.Sub(web.Static, "static")
	if err != nil {
		log.Fatal(err)
	}
	srv := &http.Server{Addr: cfg.Addr, Handler: server.New(f, st, bus, static).Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		shut, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		srv.Shutdown(shut)
	}()
	fmt.Printf("%s · %d agents · AI mode %s (%s, effort %s) · cycle every %s\nDashboard: http://%s\n",
		cfg.FirmName, len(f.Org().Agents), cfg.LLMMode, cfg.ModelDefault, cfg.Effort, cfg.CycleInterval, displayAddr(cfg.Addr))
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
	f.Wait() // the last ledger snapshot reaches the store before it closes
}

// healthcheck is used by the container HEALTHCHECK.
func healthcheck(addr string) int {
	port := addr
	if i := strings.LastIndex(addr, ":"); i >= 0 {
		port = addr[i:]
	}
	c := &http.Client{Timeout: 4 * time.Second}
	resp, err := c.Get("http://127.0.0.1" + port + "/healthz")
	if err != nil || resp.StatusCode != http.StatusOK {
		return 1
	}
	resp.Body.Close()
	return 0
}

func displayAddr(a string) string {
	if len(a) > 0 && a[0] == ':' {
		return "localhost" + a
	}
	return a
}
