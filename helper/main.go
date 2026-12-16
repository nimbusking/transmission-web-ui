// Command trhelper is a PoC sidecar for Transmission on Synology DSM.
// It copies torrent data across volumes outside the Transmission session
// thread, then switches the torrent with set-location move:false.
package main

import (
	"context"
	"encoding/json"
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

const (
	version = "0.0.1-poc.3"
	prefix  = "/transmission/helper/v1"
)

type Config struct {
	Listen  string   `json:"listen"`
	RPCURL  string   `json:"rpc_url"`
	RPCUser string   `json:"rpc_user"`
	RPCPass string   `json:"rpc_pass"`
	Roots   []string `json:"roots"`
	DataDir string   `json:"data_dir"`
}

func loadConfig(path string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	c := &Config{Listen: "127.0.0.1:9095", RPCURL: "http://127.0.0.1:9093/transmission/rpc"}
	if err := json.Unmarshal(raw, c); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	if len(c.Roots) == 0 {
		return nil, errors.New("config: roots must list at least one directory")
	}
	if c.DataDir == "" {
		c.DataDir = filepath.Dir(path)
	}
	return c, nil
}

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
	rpc := newRPC(cfg.RPCURL, cfg.RPCUser, cfg.RPCPass)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()

	jobs, err := newJobStore(filepath.Join(cfg.DataDir, "jobs"), rpc, roots)
	if err != nil {
		log.Fatal(err)
	}
	go jobs.run(ctx)

	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           newServer(rpc, roots, jobs),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()
	log.Printf("trhelper %s listening on %s, uid=%d gid=%d, roots=%v", version, cfg.Listen, os.Getuid(), os.Getgid(), roots.list)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
	jobs.wait()
	log.Print("stopped")
}
