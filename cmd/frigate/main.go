package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"frigate/internal/frigate"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}
func run() error {
	ctx, halt := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer halt()
	addr := os.Getenv("FRIGATE_ADDR")
	if addr == "" {
		addr = "127.0.0.1:8080"
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	password := os.Getenv("FRIGATE_PASSWORD")
	if password == "" && host != "localhost" && !net.ParseIP(host).IsLoopback() {
		return errors.New("FRIGATE_PASSWORD is required when listening beyond loopback")
	}
	var store frigate.Store
	if dsn := os.Getenv("FRIGATE_DATABASE_URL"); dsn != "" {
		start, cancel := context.WithTimeout(ctx, 10*time.Second)
		pg, err := frigate.OpenPostgres(start, dsn)
		cancel()
		if err != nil {
			// Driver parse errors may quote the full connection string.
			return errors.New("PostgreSQL initialization failed: check FRIGATE_DATABASE_URL, connectivity and schema permissions")
		}
		defer pg.Close()
		acquire, cancel := context.WithTimeout(ctx, 10*time.Second)
		unlock, err := pg.LockScheduler(acquire)
		cancel()
		if err != nil {
			return errors.New("could not acquire PostgreSQL scheduler lock: check connectivity and stop other Frigate schedulers for this database")
		}
		defer unlock()
		store = pg
	} else if os.Getenv("FRIGATE_MEMORY") == "1" && (host == "localhost" || net.ParseIP(host).IsLoopback()) {
		store = frigate.NewMemoryStore()
	} else {
		return errors.New("set FRIGATE_DATABASE_URL, or FRIGATE_MEMORY=1 for an ephemeral local demo")
	}
	server := &frigate.Server{Store: store, Password: password}
	if file := os.Getenv("FRIGATE_RESOURCES"); file != "" {
		b, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		if err = json.Unmarshal(b, &server.Resources); err != nil {
			return err
		}
	}
	if err := server.ConfigureSettings(); err != nil {
		return err
	}
	if err := server.InitializeAccess(ctx, host == "localhost" || net.ParseIP(host).IsLoopback()); err != nil {
		return err
	}
	defer server.CloseAccess()
	if len(os.Args) > 1 {
		if len(os.Args) == 3 && os.Args[1] == "recover-admin" {
			return server.RecoverAdmin(ctx, os.Args[2], os.Stdout)
		}
		return errors.New("usage: frigate [recover-admin USERNAME]")
	}
	static := os.Getenv("FRIGATE_WEB_ROOT")
	if static == "" {
		static = "web/out"
	}
	if _, err := os.Stat(static + "/index.html"); err == nil {
		server.Static = http.FileServer(http.Dir(static))
	}
	adapter := frigate.CommandExecutor{Command: os.Getenv("FRIGATE_DSH_LAUNCHER")}
	if args := os.Getenv("FRIGATE_DSH_ARGS"); args != "" {
		if err := json.Unmarshal([]byte(args), &adapter.Args); err != nil {
			return err
		}
	}
	capacity := 4
	if value := os.Getenv("FRIGATE_CONCURRENCY"); value != "" {
		capacity, err = strconv.Atoi(value)
		if err != nil || capacity < 1 || capacity > 100 {
			return errors.New("FRIGATE_CONCURRENCY must be between 1 and 100")
		}
	}
	scheduler := &frigate.Scheduler{Store: store, Executor: adapter, Capacity: capacity, Changed: server.Notify}
	if err := scheduler.ConfigureRuntime(server); err != nil {
		return err
	}
	if err := scheduler.Recover(ctx); err != nil {
		return err
	}
	finished := make(chan struct{})
	go func() { defer close(finished); scheduler.Loop(ctx) }()
	srv := &http.Server{Addr: addr, Handler: server, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 20 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 90 * time.Second}
	stopped := make(chan error, 1)
	go func() { log.Printf("Frigate listening on %s", addr); stopped <- srv.ListenAndServe() }()
	select {
	case err := <-stopped:
		halt()
		<-finished
		return err
	case <-ctx.Done():
		shutdown, done := context.WithTimeout(context.Background(), 15*time.Second)
		defer done()
		err := srv.Shutdown(shutdown)
		<-finished
		return err
	}
}
