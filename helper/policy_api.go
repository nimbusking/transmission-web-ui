package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
)

func (s *apiServer) handleGetUploadPolicy(w http.ResponseWriter, _ *http.Request) {
	if s.policy == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "policy_unavailable", "upload policy controller is not initialized")
		return
	}
	writeJSON(w, http.StatusOK, s.policy.GetView())
}

func (s *apiServer) handlePutUploadPolicy(w http.ResponseWriter, r *http.Request) {
	if s.policy == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "policy_unavailable", "upload policy controller is not initialized")
		return
	}
	var req PolicyPatchRequest
	if !decodeStrictJSONBody(w, r, &req) {
		return
	}
	resp, err := s.policy.ApplyPatch(r.Context(), req)
	if err != nil {
		var pe *policyError
		if errors.As(err, &pe) {
			writeAPIError(w, pe.Status, pe.Code, pe.Message)
			return
		}
		writeAPIError(w, http.StatusInternalServerError, "internal_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *apiServer) handleGetUploadPolicyHistory(w http.ResponseWriter, r *http.Request) {
	if s.policy == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "policy_unavailable", "upload policy controller is not initialized")
		return
	}
	days := 90
	if rawDays := strings.TrimSpace(r.URL.Query().Get("days")); rawDays != "" {
		n, err := strconv.Atoi(rawDays)
		if err != nil || n < 1 || n > dailyRetainDays {
			writeAPIError(w, http.StatusBadRequest, "invalid_request", "days must be an integer between 1 and 400")
			return
		}
		days = n
	}
	writeJSON(w, http.StatusOK, s.policy.GetHistory(days))
}

func parseAuditHoursParam(r *http.Request) (int, bool) {
	raw := strings.TrimSpace(r.URL.Query().Get("hours"))
	if raw == "" {
		return auditDefaultHours, true
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < auditMinHours || n > auditMaxHours {
		return 0, false
	}
	return n, true
}

func (s *apiServer) handleGetUploadPolicyAuditReport(w http.ResponseWriter, r *http.Request) {
	if s.policy == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "policy_unavailable", "upload policy controller is not initialized")
		return
	}
	hours, ok := parseAuditHoursParam(r)
	if !ok {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "hours must be an integer between 1 and 720")
		return
	}
	report, err := s.policy.GetAuditReport(hours)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "internal_error", sanitizeError(err))
		return
	}
	writeJSON(w, http.StatusOK, report)
}

type lazyStreamResponseWriter struct {
	w       http.ResponseWriter
	started bool
}

func (lw *lazyStreamResponseWriter) Write(p []byte) (int, error) {
	if !lw.started {
		lw.started = true
		lw.w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
		lw.w.Header().Set("Content-Disposition", `attachment; filename="upload-audit.jsonl"`)
		lw.w.WriteHeader(http.StatusOK)
	}
	return lw.w.Write(p)
}

func (s *apiServer) handleGetUploadPolicyAudit(w http.ResponseWriter, r *http.Request) {
	if s.policy == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "policy_unavailable", "upload policy controller is not initialized")
		return
	}
	hours, ok := parseAuditHoursParam(r)
	if !ok {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "hours must be an integer between 1 and 720")
		return
	}
	lw := &lazyStreamResponseWriter{w: w}
	if err := s.policy.StreamAuditLog(lw, hours); err != nil {
		if !lw.started {
			writeAPIError(w, http.StatusInternalServerError, "internal_error", sanitizeError(err))
		}
		return
	}
	if !lw.started {
		w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="upload-audit.jsonl"`)
		w.WriteHeader(http.StatusOK)
	}
}

func decodeStrictJSONBody(w http.ResponseWriter, r *http.Request, dst any) bool {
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
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		writeAPIError(w, http.StatusBadRequest, "invalid_json", "request body must be a JSON object")
		return false
	}
	if trimmed[0] != '{' {
		writeAPIError(w, http.StatusBadRequest, "invalid_json", "request body must be a JSON object")
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return false
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		writeAPIError(w, http.StatusBadRequest, "invalid_json", "unexpected trailing data after JSON object")
		return false
	}
	return true
}
