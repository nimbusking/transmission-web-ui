// Command twui-helper is a loopback sidecar for Transmission on Synology DSM.
// It copies torrent data across volumes outside the Transmission session
// thread, verifies SHA-256 readback, then switches the torrent via
// torrent-set-location move:false.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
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
	initConfigPath := flag.String("init-config", "", "initialize config.json from wizard environment variables if absent")
	upgradeConfigPath := flag.String("upgrade-config", "", "update config.json from non-empty wizard environment variables")
	logFilePath := flag.String("log-file", "", "path to log file with automatic size-based rotation")
	logMaxBytes := flag.Int64("log-max-bytes", defaultLogMaxBytes, "maximum log file size in bytes before rotation")
	flag.Parse()

	if *initConfigPath != "" && *upgradeConfigPath != "" {
		fmt.Fprintln(os.Stderr, "不能同时指定 -init-config 和 -upgrade-config")
		os.Exit(1)
	}
	if *initConfigPath != "" {
		if err := initConfigFromEnv(*initConfigPath, readWizardEnv(os.Getenv)); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if *upgradeConfigPath != "" {
		if err := upgradeConfigFromEnv(*upgradeConfigPath, readWizardEnv(os.Getenv)); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}

	if *logMaxBytes <= 0 {
		fmt.Fprintf(os.Stderr, "invalid -log-max-bytes %d: must be positive\n", *logMaxBytes)
		os.Exit(1)
	}

	log.SetFlags(log.LstdFlags | log.Lmicroseconds)
	if *logFilePath != "" {
		rf, err := newRotatingFileWithOptions(*logFilePath, *logMaxBytes, defaultLogMaxBackups, 0o644)
		if err != nil {
			fmt.Fprintf(os.Stderr, "open log file %s: %v\n", *logFilePath, err)
			os.Exit(1)
		}
		defer rf.Close()
		log.SetOutput(rf)
	}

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

	policy := newPolicyController(cfg.DataDir, rpc)
	policy.Start(ctx)

	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           newAPIServer(auth, roots, settings, jobs, policy),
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
	policy.Shutdown()
	jobs.wait()
	log.Print("stopped")
}
