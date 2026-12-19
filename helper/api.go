package main

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const maxRequestBodyBytes int64 = 64 << 10 // 64 KiB

type apiServer struct {
	mux      *http.ServeMux
	auth     *Authenticator
	roots    *Roots
	settings *SettingsStore
	jobs     *JobStore
	policy   *PolicyController
}

func newAPIServer(auth *Authenticator, roots *Roots, settings *SettingsStore, jobs *JobStore, policy *PolicyController) http.Handler {
	s := &apiServer{
		mux:      http.NewServeMux(),
		auth:     auth,
		roots:    roots,
		settings: settings,
		jobs:     jobs,
		policy:   policy,
	}

	s.mux.HandleFunc("GET "+apiPrefix+"/health", s.handleHealth)
	s.mux.HandleFunc("GET "+apiPrefix+"/status", s.requireAuth(s.handleStatus))
	s.mux.HandleFunc("PUT "+apiPrefix+"/settings", s.requireAuth(s.handleUpdateSettings))
	s.mux.HandleFunc("GET "+apiPrefix+"/upload-policy", s.requireAuth(s.handleGetUploadPolicy))
	s.mux.HandleFunc("PUT "+apiPrefix+"/upload-policy", s.requireAuth(s.handlePutUploadPolicy))
	s.mux.HandleFunc("GET "+apiPrefix+"/upload-policy/history", s.requireAuth(s.handleGetUploadPolicyHistory))
	s.mux.HandleFunc("GET "+apiPrefix+"/upload-policy/audit/report", s.requireAuth(s.handleGetUploadPolicyAuditReport))
	s.mux.HandleFunc("GET "+apiPrefix+"/upload-policy/audit", s.requireAuth(s.handleGetUploadPolicyAudit))
	s.mux.HandleFunc("POST "+apiPrefix+"/relocations/preflight", s.requireAuth(s.handlePreflight))
	s.mux.HandleFunc("POST "+apiPrefix+"/relocations", s.requireAuth(s.handleSubmitBatch))
	s.mux.HandleFunc("GET "+apiPrefix+"/relocations", s.requireAuth(s.handleListJobs))
	s.mux.HandleFunc("GET "+apiPrefix+"/relocations/batches", s.requireAuth(s.handleListBatches))
	s.mux.HandleFunc("POST "+apiPrefix+"/relocations/clear", s.requireAuth(s.handleClearFinished))
	s.mux.HandleFunc("GET "+apiPrefix+"/relocations/{id}", s.requireAuth(s.handleGetJob))
	s.mux.HandleFunc("POST "+apiPrefix+"/relocations/{id}/cancel", s.requireAuth(s.handleCancelJob))
	s.mux.HandleFunc("POST "+apiPrefix+"/relocations/{id}/ack", s.requireAuth(s.handleAckJob))
	s.mux.HandleFunc("POST "+apiPrefix+"/diagnostics/roots", s.requireAuth(s.handleDiagnoseRoots))
	s.mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		writeAPIError(w, http.StatusNotFound, "not_found", "endpoint not found")
	})
	return s
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (sr *statusRecorder) WriteHeader(code int) {
	sr.status = code
	sr.ResponseWriter.WriteHeader(code)
}

func (s *apiServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
	start := time.Now()
	s.mux.ServeHTTP(rec, r)
	// Never log headers, credentials, or request bodies.
	if !shouldSuppressAccessLog(r.Method, r.URL.Path, rec.status) {
		log.Printf("%s %s %d (%s)", r.Method, r.URL.Path, rec.status, time.Since(start).Round(time.Millisecond))
	}
}

func shouldSuppressAccessLog(method, path string, status int) bool {
	if method != http.MethodGet || status != http.StatusOK {
		return false
	}
	switch path {
	case apiPrefix + "/upload-policy",
		apiPrefix + "/upload-policy/audit",
		apiPrefix + "/upload-policy/audit/report":
		return true
	default:
		return false
	}
}

func (s *apiServer) handleHealth(w http.ResponseWriter, _ *http.Request) {
	// Minimal unauthenticated response per D4/D6: only service, version, api.
	writeJSON(w, http.StatusOK, map[string]any{
		"service": serviceName,
		"version": version,
		"api":     apiVersion,
	})
}

func (s *apiServer) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost || r.Method == http.MethodPut {
			mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if err != nil || mt != "application/json" {
				writeAPIError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "Content-Type must be application/json")
				return
			}
			if r.ContentLength > maxRequestBodyBytes {
				writeAPIError(w, http.StatusRequestEntityTooLarge, "body_too_large", "request body exceeds 64 KiB limit")
				return
			}
		}

		user, pass, hasBasic := r.BasicAuth()
		if err := s.auth.Verify(r.Context(), user, pass, hasBasic); err != nil {
			if errors.Is(err, errUnauthorized) {
				writeAPIError(w, http.StatusUnauthorized, "unauthorized", "Transmission rejected these credentials")
				return
			}
			writeAPIError(w, http.StatusBadGateway, "upstream_unavailable", "cannot reach Transmission to verify credentials")
			return
		}

		if r.Method == http.MethodPost || r.Method == http.MethodPut {
			r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)
		}
		next(w, r)
	}
}

func (s *apiServer) handleStatus(w http.ResponseWriter, _ *http.Request) {
	st := s.settings.Get()
	active, attention := s.jobs.JobCounts()
	writeJSON(w, http.StatusOK, map[string]any{
		"service":               serviceName,
		"version":               version,
		"api":                   apiVersion,
		"capabilities":          []string{"relocation", "upload-policy"},
		"enabled":               st.Enabled,
		"limit_mbps":            st.LimitMBps,
		"delete_source_default": st.DeleteSourceDefault,
		"roots":                 s.roots.Statuses(),
		"active_jobs":           active,
		"attention_jobs":        attention,
	})
}

func (s *apiServer) handleUpdateSettings(w http.ResponseWriter, r *http.Request) {
	var patch SettingsPatch
	if !decodeJSONBody(w, r, &patch) {
		return
	}
	updated, err := s.settings.Update(patch)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_settings", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *apiServer) handlePreflight(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Hashes []string `json:"hashes"`
		Target string   `json:"target"`
	}
	if !decodeJSONBody(w, r, &req) {
		return
	}
	res, err := s.jobs.Preflight(r.Context(), req.Hashes, req.Target)
	if err != nil {
		switch {
		case errors.Is(err, errBatchTooLarge):
			writeAPIError(w, http.StatusBadRequest, "batch_too_large", err.Error())
		case errors.Is(err, errInvalidRequest):
			writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		default:
			writeAPIError(w, http.StatusBadGateway, "rpc_error", err.Error())
		}
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *apiServer) handleSubmitBatch(w http.ResponseWriter, r *http.Request) {
	var req BatchRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	resp, err := s.jobs.SubmitBatch(r.Context(), req)
	if err != nil {
		var se *submitError
		if errors.As(err, &se) {
			writeAPIError(w, se.Status, se.Code, se.Message)
			return
		}
		switch {
		case errors.Is(err, errBatchTooLarge):
			writeAPIError(w, http.StatusBadRequest, "batch_too_large", err.Error())
		case errors.Is(err, errInvalidRequest):
			writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		default:
			writeAPIError(w, http.StatusBadGateway, "rpc_error", err.Error())
		}
		return
	}
	writeJSON(w, http.StatusAccepted, resp)
}

func (s *apiServer) handleListJobs(w http.ResponseWriter, r *http.Request) {
	state := r.URL.Query().Get("state")
	list, err := s.jobs.List(state)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"jobs": list})
}

func (s *apiServer) handleListBatches(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit := defaultBatchPageLimit
	if rawLimit := strings.TrimSpace(q.Get("limit")); rawLimit != "" {
		n, err := strconv.Atoi(rawLimit)
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, "invalid_request", "limit must be an integer")
			return
		}
		limit = n
	}
	before := strings.TrimSpace(q.Get("before"))
	resp, err := s.jobs.ListBatches(limit, before)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *apiServer) handleAckJob(w http.ResponseWriter, r *http.Request) {
	if !checkOptionalJSONBody(w, r) {
		return
	}
	summary, err := s.jobs.Ack(r.PathValue("id"))
	if err != nil {
		switch {
		case errors.Is(err, errJobNotFound):
			writeAPIError(w, http.StatusNotFound, "not_found", err.Error())
		case errors.Is(err, errCannotAck):
			writeAPIError(w, http.StatusConflict, "cannot_ack", err.Error())
		default:
			writeAPIError(w, http.StatusInternalServerError, "internal_error", err.Error())
		}
		return
	}
	writeJSON(w, http.StatusOK, summary)
}

func (s *apiServer) handleClearFinished(w http.ResponseWriter, r *http.Request) {
	if !checkOptionalJSONBody(w, r) {
		return
	}
	removed := s.jobs.ClearFinished()
	writeJSON(w, http.StatusOK, map[string]any{"removed": removed})
}

func (s *apiServer) handleGetJob(w http.ResponseWriter, r *http.Request) {
	j := s.jobs.Get(r.PathValue("id"))
	if j == nil {
		writeAPIError(w, http.StatusNotFound, "not_found", "no such job")
		return
	}
	writeJSON(w, http.StatusOK, j)
}

func (s *apiServer) handleCancelJob(w http.ResponseWriter, r *http.Request) {
	if !checkOptionalJSONBody(w, r) {
		return
	}
	j, err := s.jobs.Cancel(r.PathValue("id"))
	if err != nil {
		switch {
		case errors.Is(err, errJobNotFound):
			writeAPIError(w, http.StatusNotFound, "not_found", err.Error())
		case errors.Is(err, errCannotCancel):
			writeAPIError(w, http.StatusConflict, "cannot_cancel", err.Error())
		default:
			writeAPIError(w, http.StatusInternalServerError, "internal_error", err.Error())
		}
		return
	}
	writeJSON(w, http.StatusOK, j)
}

func (s *apiServer) handleDiagnoseRoots(w http.ResponseWriter, r *http.Request) {
	if !checkOptionalJSONBody(w, r) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"roots": s.roots.DiagnoseRoots(),
	})
}

func decodeJSONBody(w http.ResponseWriter, r *http.Request, dst any) bool {
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			writeAPIError(w, http.StatusRequestEntityTooLarge, "body_too_large", "request body exceeds 64 KiB limit")
			return false
		}
		writeAPIError(w, http.StatusBadRequest, "invalid_body", "failed to read request body")
		return false
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return false
	}
	return true
}

func checkOptionalJSONBody(w http.ResponseWriter, r *http.Request) bool {
	if r.Body == nil {
		return true
	}
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			writeAPIError(w, http.StatusRequestEntityTooLarge, "body_too_large", "request body exceeds 64 KiB limit")
			return false
		}
		writeAPIError(w, http.StatusBadRequest, "invalid_body", "failed to read request body")
		return false
	}
	if len(raw) == 0 {
		return true
	}
	var anyJSON any
	if err := json.Unmarshal(raw, &anyJSON); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func writeAPIError(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]any{
		"error": map[string]string{
			"code":    code,
			"message": msg,
		},
	})
}
