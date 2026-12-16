package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"log"
	"mime"
	"net/http"
	"os"
	"os/user"
	"strconv"
	"sync"
	"time"
)

type server struct {
	mux    *http.ServeMux
	rpc    *RPC
	roots  *Roots
	jobs   *JobStore
	probes *latencyProbes

	authMu    sync.Mutex
	authCache map[[32]byte]time.Time
}

func newServer(rpc *RPC, roots *Roots, jobs *JobStore) http.Handler {
	s := &server{
		mux: http.NewServeMux(), rpc: rpc, roots: roots, jobs: jobs,
		probes:    &latencyProbes{probes: map[string]*latencyProbe{}},
		authCache: map[[32]byte]time.Time{},
	}
	s.mux.HandleFunc("GET "+prefix+"/health", s.health)
	s.mux.HandleFunc("GET "+prefix+"/auth/check", s.auth(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}))
	s.mux.HandleFunc("POST "+prefix+"/probe/fs", s.auth(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, probeFS(s.roots))
	}))
	s.mux.HandleFunc("POST "+prefix+"/probe/latency", s.auth(s.startLatency))
	s.mux.HandleFunc("GET "+prefix+"/probe/latency/{id}", s.auth(func(w http.ResponseWriter, r *http.Request) {
		if p := s.probes.get(r.PathValue("id")); p != nil {
			writeJSON(w, http.StatusOK, p)
			return
		}
		writeError(w, http.StatusNotFound, "no such probe")
	}))
	s.mux.HandleFunc("POST "+prefix+"/jobs", s.auth(s.createJob))
	s.mux.HandleFunc("GET "+prefix+"/jobs", s.auth(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"jobs": s.jobs.List()})
	}))
	s.mux.HandleFunc("GET "+prefix+"/jobs/{id}", s.auth(func(w http.ResponseWriter, r *http.Request) {
		if j := s.jobs.Get(r.PathValue("id")); j != nil {
			writeJSON(w, http.StatusOK, j)
			return
		}
		writeError(w, http.StatusNotFound, "no such job")
	}))
	return s
}

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	start := time.Now()
	s.mux.ServeHTTP(w, r)
	log.Printf("%s %s (%s)", r.Method, r.URL.Path, time.Since(start).Round(time.Millisecond))
}

func (s *server) health(w http.ResponseWriter, _ *http.Request) {
	name := ""
	if u, err := user.Current(); err == nil {
		name = u.Username
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"service": "trhelper", "version": version,
		"uid": os.Getuid(), "gid": os.Getgid(), "user": name,
		"roots": s.roots.list, "time": time.Now(),
	})
}

// auth accepts a request when Transmission accepts the caller's Basic
// credentials. The helper never stores them; only a short-lived hash.
// POSTs must be JSON so a cross-site form cannot trigger them.
func (s *server) auth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
				writeError(w, http.StatusUnsupportedMediaType, "Content-Type must be application/json")
				return
			}
		}
		user, pass, _ := r.BasicAuth()
		key := sha256.Sum256([]byte(user + "\x00" + pass))
		s.authMu.Lock()
		expiry, ok := s.authCache[key]
		s.authMu.Unlock()
		if !ok || time.Now().After(expiry) {
			ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
			err := s.rpc.CheckCredentials(ctx, user, pass)
			cancel()
			if errors.Is(err, errUnauthorized) {
				writeError(w, http.StatusUnauthorized, "Transmission rejected these credentials")
				return
			}
			if err != nil {
				writeError(w, http.StatusBadGateway, "cannot reach Transmission to check credentials: "+err.Error())
				return
			}
			s.authMu.Lock()
			s.authCache[key] = time.Now().Add(60 * time.Second)
			s.authMu.Unlock()
		}
		next(w, r)
	}
}

func (s *server) startLatency(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Seconds int `json:"seconds"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.Seconds < 1 || req.Seconds > 7200 {
		writeError(w, http.StatusBadRequest, "seconds must be 1.."+strconv.Itoa(7200))
		return
	}
	p := s.probes.start(s.rpc, req.Seconds)
	writeJSON(w, http.StatusAccepted, map[string]any{"id": p.ID, "seconds": p.Seconds})
}

func (s *server) createJob(w http.ResponseWriter, r *http.Request) {
	var req createRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	j, err := s.jobs.Create(req)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, j)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"error": msg})
}
