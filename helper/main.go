// Command twui-helper is a loopback sidecar for Transmission on Synology DSM.
// It copies torrent data across volumes outside the Transmission session
// thread, verifies SHA-256 readback, then switches the torrent via
// torrent-set-location move:false.
package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
)

func main() {
	configPath := flag.String("config", "config.json", "path to config.json")
	flag.Parse()
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)

	cfg, err := loadConfig(*configPath)
	if err != nil {
		log.Fatal(err)
	}
	roots, err := newRoots(cfg.Roots)
	if err != nil {
		log.Fatal(err)
	}
	settings, err := newSettingsStore(filepath.Join(cfg.DataDir, "settings.json"))
	if err != nil {
		log.Fatal(err)
	}
	rpc := newRPC(cfg.RPCURL, cfg.RPCUser, cfg.RPCPass)
	auth := newAuthenticator(rpc)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()

	jobs, err := newJobStore(filepath.Join(cfg.DataDir, "jobs"), rpc, roots, settings)
	if err != nil {
		log.Fatal(err)
	}
	jobs.start(ctx)

	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           newAPIServer(auth, roots, settings, jobs),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()

	log.Printf("%s %s (api v%d) listening on %s, uid=%d gid=%d, roots=%v",
		serviceName, version, apiVersion, cfg.Listen, os.Getuid(), os.Getgid(), roots.list)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
	jobs.wait()
	log.Print("stopped")
}
