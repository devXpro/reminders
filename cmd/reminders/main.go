// Command reminders is the Family Hub module "reminders": `reminders serve` (the default) is the main process,
// `reminders worker` rings (through the hub's outbox). Both read the environment the hub's deployer gives every
// module (docs/README.md).
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata" // the image has no zoneinfo: every IANA zone is compiled in

	"github.com/devXpro/family-hub/pkg/contract"

	"github.com/devXpro/reminders"
	"github.com/devXpro/reminders/internal/core"
	"github.com/devXpro/reminders/internal/server"
	"github.com/devXpro/reminders/internal/store"
	"github.com/devXpro/reminders/internal/vault"
	"github.com/devXpro/reminders/internal/worker"
)

// version is the module's version: set at build time (-ldflags "-X main.version=…"), else version: of the embedded
// hub-module.yaml, the one place a release changes.
var version string

// moduleVersion is version, or the manifest's.
func moduleVersion() string {
	if version != "" {
		return version
	}
	if m, err := contract.Parse(reminders.Manifest); err == nil && m.Version != "" {
		return m.Version
	}
	return "unknown"
}

const listenAddr = ":8080" // http.port in hub-module.yaml

func main() {
	version = moduleVersion()
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	cmd := "serve"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	var err error
	switch cmd {
	case "serve":
		err = run(log, serve)
	case "worker":
		err = run(log, work)
	default:
		err = fmt.Errorf("unknown command %q: serve or worker", cmd)
	}
	if err != nil {
		log.Error("reminders stopped", "cmd", cmd, "err", err)
		os.Exit(1)
	}
}

// env is what both processes share.
type env struct {
	log   *slog.Logger
	store *store.Mongo
	svc   *core.Service
}

func run(log *slog.Logger, body func(ctx context.Context, e env) error) error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	kek, err := vault.LoadKEK(os.Getenv(contract.EnvKEKFile))
	if err != nil {
		return err
	}
	dbURL, err := readSecretFile(os.Getenv(contract.EnvDBURLFile))
	if err != nil {
		return errors.New("the database URL file cannot be read")
	}
	openCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	st, err := store.OpenMongo(openCtx, dbURL, databaseName(dbURL))
	if err != nil {
		return err
	}
	defer func() { _ = st.Close(context.Background()) }()
	svc, err := core.New(core.Config{Store: st, KEK: kek, Log: log})
	if err != nil {
		return err
	}
	return body(ctx, env{log: log, store: st, svc: svc})
}

func readSecretFile(path string) (string, error) {
	if path == "" {
		return "", errors.New("no path")
	}
	raw, err := os.ReadFile(path) //nolint:gosec // G304: the deployer's secret files
	return strings.TrimSpace(string(raw)), err
}

// databaseName is the database the URL names, else store.DefaultDatabase.
func databaseName(raw string) string {
	if u, err := url.Parse(raw); err == nil {
		if name := strings.Trim(u.Path, "/"); name != "" {
			return name
		}
	}
	return store.DefaultDatabase
}

func serve(ctx context.Context, e env) error {
	v, err := contract.NewVerifierFromEnv()
	if err != nil {
		return err
	}
	h := server.New(server.Config{Service: e.svc, Verifier: v, Log: e.log, Version: version})
	// No WriteTimeout: the hub's GET /hub/v1/outbox is held open up to contract.OutboxMaxWait seconds.
	srv := &http.Server{Addr: listenAddr, Handler: h, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second,
		IdleTimeout: 2 * time.Minute}
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	e.log.Info("reminders listening", "addr", listenAddr, "version", version)
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return srv.Shutdown(shutdown)
}

func work(ctx context.Context, e env) error {
	e.log.Info("reminders worker started", "version", version)
	return worker.New(worker.Config{Service: e.svc, Store: e.store, Log: e.log}).Run(ctx)
}
