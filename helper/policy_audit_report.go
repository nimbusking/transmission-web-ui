package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"sort"
	"time"
)

const (
	auditMaxScanLineBytes    = 512 << 10 // 512 KiB per JSONL line
	auditMaxRetainedInMemIvs = 20000     // > 2x 720h of 5-min intervals
	auditMaxRetainedInMemEvs = 50000
	auditMinActiveSeconds    = 24 * 3600 // 24h minimum active runtime for pass/warn
	auditCoverageWarnPercent = 95.0
	auditUnlimitedFailSec    = 120
	auditOverspeedRatio      = 1.25
	auditWriteFailStreakSec  = 600 // 10 minutes
	auditLedgerMaxDiffPct    = 2.0
	auditInterIntervalGapSec = 90
	auditEdgeGapTolerance    = 10 * time.Minute
	auditWindowSpanTolerance = 10 * time.Minute
)

// AuditAnomaly describes one detected anomaly interval or event in a check.
type AuditAnomaly struct {
	Start    string  `json:"start"`
	End      string  `json:"end,omitempty"`
	Measured float64 `json:"measured,omitempty"`
	Limit    float64 `json:"limit,omitempty"`
	Detail   string  `json:"detail,omitempty"`
}

// AuditGap describes a missing/uncovered data interval inside the requested window.
type AuditGap struct {
	Start       string `json:"start"`
	End         string `json:"end"`
	DurationSec int64  `json:"duration_sec"`
}

// AuditCheckResult holds the independent evaluation of one acceptance check.
type AuditCheckResult struct {
	ID           string         `json:"id"`
	Level        string         `json:"level"` // "pass", "warn", "fail", "not_covered"
	Measured     float64        `json:"measured"`
	Limit        float64        `json:"limit"`
	Unit         string         `json:"unit"`
	Anomalies    []AuditAnomaly `json:"anomalies"`
	AnomalyTotal int            `json:"anomaly_total"`
}

// AuditWindowPeak summarizes the highest observed rolling-window usage.
type AuditWindowPeak struct {
	RawBytes        int64 `json:"raw_bytes"`
	EstimatedBytes  int64 `json:"estimated_bytes"`
	BudgetBytes     int64 `json:"budget_bytes"`
	UpperBoundBytes int64 `json:"upper_bound_bytes"`
	Covered         bool  `json:"covered"`
}

// AuditMaxWindowUsage groups peak rolling usage across 1h, 24h, and 30d windows.
type AuditMaxWindowUsage struct {
	Hourly  AuditWindowPeak `json:"hourly"`
	Daily   AuditWindowPeak `json:"daily"`
	Monthly AuditWindowPeak `json:"monthly"`
}

// AuditReportSummary aggregates descriptive metrics for the requested period.
type AuditReportSummary struct {
	TotalRawBytes       int64               `json:"total_raw_bytes"`
	TotalEstimatedBytes int64               `json:"total_estimated_bytes"`
	AvgSpeedKBps        float64             `json:"avg_speed_kbps"`
	MaxSpeedKBps        float64             `json:"max_speed_kbps"`
	LayerShare          map[string]float64  `json:"layer_share"`
	MaxWindowUsage      AuditMaxWindowUsage `json:"max_window_usage"`
	IntervalCount       int                 `json:"interval_count"`
}

// AuditReport is the JSON response served by GET /upload-policy/audit/report.
type AuditReport struct {
	Version         int                `json:"v"`
	GeneratedAt     string             `json:"generated_at"`
	Verdict         string             `json:"verdict"` // "pass", "warn", "fail", "insufficient"
	RequestedHours  int                `json:"requested_hours"`
	RequestedStart  string             `json:"requested_start"`
	RequestedEnd    string             `json:"requested_end"`
	CoveredStart    string             `json:"covered_start,omitempty"`
	CoveredEnd      string             `json:"covered_end,omitempty"`
	ActiveSeconds   int64              `json:"active_seconds"`
	CoveredSeconds  int64              `json:"covered_seconds"`
	CoveragePercent float64            `json:"coverage_percent"`
	CorruptLines    int                `json:"corrupt_lines"`
	Checks          []AuditCheckResult `json:"checks"`
	Gaps            []AuditGap         `json:"gaps"`
	GapTotal        int                `json:"gap_total"`
	EventCounts     map[string]int     `json:"event_counts"`
	Summary         AuditReportSummary `json:"summary"`
}

type auditLineHeader struct {
	V     int    `json:"v"`
	Type  string `json:"type"`
	TS    string `json:"ts"`
	Start string `json:"start,omitempty"`
	End   string `json:"end,omitempty"`
}

type parsedAuditInterval struct {
	rec   AuditIntervalRecord
	start time.Time
	end   time.Time
}

type parsedAuditEvent struct {
	rec AuditEventRecord
	ts  time.Time
}

type auditFileStream struct {
	file    *os.File
	scanner *bufio.Scanner
	hasCur  bool
	curTS   time.Time
	curTyp  string
	curHdr  auditLineHeader
	curRaw  []byte
	corrupt int
}

func newAuditFileStreamFromFile(f *os.File) *auditFileStream {
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), auditMaxScanLineBytes)
	st := &auditFileStream{file: f, scanner: sc}
	st.advance()
	return st
}

func openAuditFileHandles(basePath string, maxBackups int) ([]*os.File, error) {
	paths := auditFilePaths(basePath, maxBackups)
	files := make([]*os.File, 0, len(paths))
	for _, p := range paths {
		f, err := os.Open(p)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			for _, opened := range files {
				_ = opened.Close()
			}
			return nil, err
		}
		files = append(files, f)
	}
	return files, nil
}

func (s *auditFileStream) close() {
	if s.file != nil {
		_ = s.file.Close()
		s.file = nil
	}
}

func parseRFC3339Fast(s string) (time.Time, error) {
	if len(s) == 20 && s[4] == '-' && s[7] == '-' && s[10] == 'T' && s[13] == ':' && s[16] == ':' && s[19] == 'Z' {
		y, ok1 := parseDigits(s[0:4])
		mo, ok2 := parseDigits(s[5:7])
		d, ok3 := parseDigits(s[8:10])
		h, ok4 := parseDigits(s[11:13])
		mi, ok5 := parseDigits(s[14:16])
		sec, ok6 := parseDigits(s[17:19])
		if ok1 && ok2 && ok3 && ok4 && ok5 && ok6 &&
			mo >= 1 && mo <= 12 && d >= 1 && d <= 31 &&
			h >= 0 && h <= 23 && mi >= 0 && mi <= 59 && sec >= 0 && sec <= 59 {
			t := time.Date(y, time.Month(mo), d, h, mi, sec, 0, time.UTC)
			if int(t.Month()) == mo && t.Day() == d {
				return t, nil
			}
		}
	}
	return time.Parse(time.RFC3339, s)
}

func parseDigits(s string) (int, bool) {
	n := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + int(c-'0')
	}
	return n, len(s) > 0
}

// parseAuditLineHeaderFast extracts v, type, ts (and optionally start/end)
// without reflection for standard writer output, falling back to json.Unmarshal
// for arbitrary JSON formatting.
func parseAuditLineHeaderFast(raw []byte) (hdr auditLineHeader, ts time.Time, ok bool) {
	// Fast path for lines emitted by json.Marshal(AuditIntervalRecord / AuditEventRecord):
	// starts with `{"v":1,"type":"interval","ts":"...","start":"...","end":"..."`
	// or `{"v":1,"type":"event","ts":"..."`.
	if bytes.HasPrefix(raw, []byte(`{"v":1,"type":"`)) && json.Valid(raw) {
		rest := raw[len(`{"v":1,"type":"`):]
		var typ string
		switch {
		case bytes.HasPrefix(rest, []byte(`interval","ts":"`)):
			typ = "interval"
			rest = rest[len(`interval","ts":"`):]
		case bytes.HasPrefix(rest, []byte(`event","ts":"`)):
			typ = "event"
			rest = rest[len(`event","ts":"`):]
		}
		if typ != "" {
			if q := bytes.IndexByte(rest, '"'); q > 0 {
				tsStr := string(rest[:q])
				if parsedTS, err := parseRFC3339Fast(tsStr); err == nil {
					hdr = auditLineHeader{V: 1, Type: typ, TS: tsStr}
					if typ == "interval" {
						afterTS := rest[q:]
						if bytes.HasPrefix(afterTS, []byte(`","start":"`)) {
							sRest := afterTS[len(`","start":"`):]
							if sq := bytes.IndexByte(sRest, '"'); sq > 0 {
								eRest := sRest[sq:]
								if bytes.HasPrefix(eRest, []byte(`","end":"`)) {
									eRest = eRest[len(`","end":"`):]
									if eq := bytes.IndexByte(eRest, '"'); eq > 0 {
										hdr.Start = string(sRest[:sq])
										hdr.End = string(eRest[:eq])
										return hdr, parsedTS, true
									}
								}
							}
						}
					} else {
						return hdr, parsedTS, true
					}
				}
			}
		}
	}

	if err := json.Unmarshal(raw, &hdr); err != nil || hdr.V != auditSchemaVersion || (hdr.Type != "interval" && hdr.Type != "event") {
		return auditLineHeader{}, time.Time{}, false
	}
	parsedTS, err := parseRFC3339Fast(hdr.TS)
	if err != nil {
		return auditLineHeader{}, time.Time{}, false
	}
	return hdr, parsedTS, true
}

func (s *auditFileStream) advance() {
	s.hasCur = false
	s.curRaw = nil
	for s.scanner.Scan() {
		raw := bytes.TrimSpace(s.scanner.Bytes())
		if len(raw) == 0 {
			continue
		}
		hdr, ts, ok := parseAuditLineHeaderFast(raw)
		if !ok {
			s.corrupt++
			continue
		}
		s.curTS = ts
		s.curTyp = hdr.Type
		s.curHdr = hdr
		s.curRaw = append([]byte(nil), raw...)
		s.hasCur = true
		return
	}
	if s.scanner.Err() != nil {
		// Oversized or unreadable trailing line counts as corrupt without failing the read.
		s.corrupt++
	}
}

func auditFilePaths(basePath string, maxBackups int) []string {
	paths := make([]string, 0, maxBackups+1)
	for i := maxBackups; i >= 1; i-- {
		paths = append(paths, fmt.Sprintf("%s.%d", basePath, i))
	}
	paths = append(paths, basePath)
	return paths
}

// streamAuditFilesFromHandles performs a bounded-memory k-way chronological
// merge across already-opened audit file handles (closing every handle on
// return), skipping corrupt/incomplete lines and deduplicating identical
// adjacent lines. No writer mutex is held during scanning or parsing.
func streamAuditFilesFromHandles(files []*os.File, onRecord func(ts time.Time, hdr auditLineHeader, raw []byte) error) (int, error) {
	streams := make([]*auditFileStream, 0, len(files))
	defer func() {
		for _, st := range streams {
			st.close()
		}
	}()

	for _, f := range files {
		streams = append(streams, newAuditFileStreamFromFile(f))
	}

	var lastRaw []byte
	for {
		best := -1
		for i, st := range streams {
			if !st.hasCur {
				continue
			}
			if best == -1 || st.curTS.Before(streams[best].curTS) {
				best = i
			}
		}
		if best == -1 {
			break
		}
		st := streams[best]
		ts := st.curTS
		hdr := st.curHdr
		raw := st.curRaw
		st.advance()

		if bytes.Equal(raw, lastRaw) {
			continue
		}
		lastRaw = raw
		if err := onRecord(ts, hdr, raw); err != nil {
			corrupt := 0
			for _, s := range streams {
				corrupt += s.corrupt
			}
			return corrupt, err
		}
	}

	corrupt := 0
	for _, st := range streams {
		corrupt += st.corrupt
	}
	return corrupt, nil
}

// streamAuditFilesWithWriter opens a consistent snapshot of rotated audit file
// handles (synchronizing only handle open with auditLogWriter when non-nil) and
// streams them chronologically without holding any lock during reads.
func streamAuditFilesWithWriter(writer *auditLogWriter, basePath string, maxBackups int, onRecord func(ts time.Time, hdr auditLineHeader, raw []byte) error) (int, error) {
	var (
		files []*os.File
		err   error
	)
	if writer != nil {
		files, err = writer.OpenFilesSnapshot()
	} else {
		files, err = openAuditFileHandles(basePath, maxBackups)
	}
	if err != nil {
		return 0, err
	}
	return streamAuditFilesFromHandles(files, onRecord)
}

// StreamAuditJSONL streams raw JSONL records for [now - hours, now] in
// chronological order across rotated audit files with O(1) memory.
func StreamAuditJSONL(w io.Writer, basePath string, now time.Time, hours int) error {
	return streamAuditJSONLWithWriter(w, nil, basePath, now, hours)
}

func streamAuditJSONLWithWriter(w io.Writer, writer *auditLogWriter, basePath string, now time.Time, hours int) error {
	if hours < auditMinHours || hours > auditMaxHours {
		return fmt.Errorf("hours must be between %d and %d", auditMinHours, auditMaxHours)
	}
	reqEnd := now
	reqStart := now.Add(-time.Duration(hours) * time.Hour)
	bw := bufio.NewWriterSize(w, 32<<10)

	_, err := streamAuditFilesWithWriter(writer, basePath, defaultAuditMaxBackups, func(ts time.Time, hdr auditLineHeader, raw []byte) error {
		include := false
		if hdr.Type == "interval" {
			ivStart, err1 := parseRFC3339Fast(hdr.Start)
			ivEnd, err2 := parseRFC3339Fast(hdr.End)
			if err1 != nil || err2 != nil {
				return nil
			}
			if ivEnd.After(reqStart) && !ivStart.After(reqEnd) {
				include = true
			}
		} else {
			if !ts.Before(reqStart) && !ts.After(reqEnd) {
				include = true
			}
		}
		if !include {
			return nil
		}
		if _, werr := bw.Write(raw); werr != nil {
			return werr
		}
		return bw.WriteByte('\n')
	})
	if err != nil {
		return err
	}
	return bw.Flush()
}

// GenerateAuditReportFromFile streams rotated audit files on disk and computes
// an independent acceptance report for [now - hours, now]. It never invokes
// UsageLedger window functions or EvaluateRules; ledgerDailyRaw is used solely
// for the ledger_reconciliation check.
func GenerateAuditReportFromFile(basePath string, now time.Time, hours int, ledgerDailyRaw map[string]int64) (AuditReport, error) {
	return generateAuditReportWithWriter(nil, basePath, now, hours, ledgerDailyRaw)
}

func generateAuditReportWithWriter(writer *auditLogWriter, basePath string, now time.Time, hours int, ledgerDailyRaw map[string]int64) (AuditReport, error) {
	if hours < auditMinHours || hours > auditMaxHours {
		return AuditReport{}, fmt.Errorf("hours must be between %d and %d", auditMinHours, auditMaxHours)
	}
	reqEnd := now
	reqStart := now.Add(-time.Duration(hours) * time.Hour)

	intervals := make([]parsedAuditInterval, 0, min(hours*12+16, auditMaxRetainedInMemIvs))
	events := make([]parsedAuditEvent, 0, 128)
	eventCounts := map[string]int{}
	extraCorrupt := 0

	corrupt, err := streamAuditFilesWithWriter(writer, basePath, defaultAuditMaxBackups, func(ts time.Time, hdr auditLineHeader, raw []byte) error {
		switch hdr.Type {
		case "interval":
			// Fast pre-filter before full JSON unmarshal using parsed start/end header.
			if hdr.Start != "" && hdr.End != "" {
				ivStart, err1 := parseRFC3339Fast(hdr.Start)
				ivEnd, err2 := parseRFC3339Fast(hdr.End)
				if err1 != nil || err2 != nil || ivEnd.Before(ivStart) {
					extraCorrupt++
					return nil
				}
				if !ivEnd.After(reqStart) || ivStart.After(reqEnd) {
					return nil
				}
				var rec AuditIntervalRecord
				if uerr := json.Unmarshal(raw, &rec); uerr != nil {
					extraCorrupt++
					return nil
				}
				if len(intervals) < auditMaxRetainedInMemIvs {
					intervals = append(intervals, parsedAuditInterval{rec: rec, start: ivStart, end: ivEnd})
				}
				return nil
			}
			var rec AuditIntervalRecord
			if uerr := json.Unmarshal(raw, &rec); uerr != nil {
				extraCorrupt++
				return nil
			}
			ivStart, err1 := parseRFC3339Fast(rec.Start)
			ivEnd, err2 := parseRFC3339Fast(rec.End)
			if err1 != nil || err2 != nil || ivEnd.Before(ivStart) {
				extraCorrupt++
				return nil
			}
			if !ivEnd.After(reqStart) || ivStart.After(reqEnd) {
				return nil
			}
			if len(intervals) < auditMaxRetainedInMemIvs {
				intervals = append(intervals, parsedAuditInterval{rec: rec, start: ivStart, end: ivEnd})
			}
		case "event":
			if ts.Before(reqStart) || ts.After(reqEnd) {
				return nil
			}
			var rec AuditEventRecord
			if uerr := json.Unmarshal(raw, &rec); uerr != nil || rec.Event == "" {
				extraCorrupt++
				return nil
			}
			eventCounts[rec.Event]++
			if len(events) < auditMaxRetainedInMemEvs {
				events = append(events, parsedAuditEvent{rec: rec, ts: ts})
			}
		}
		return nil
	})
	if err != nil {
		return AuditReport{}, err
	}

	report := computeAuditReport(intervals, events, eventCounts, corrupt+extraCorrupt, now, hours, ledgerDailyRaw)
	return report, nil
}

// computeAuditReport is a pure, deterministic acceptance report engine with
// injectable clock (now). It depends solely on audit intervals/events and
// optional ledgerDailyRaw (for daily reconciliation only).
func computeAuditReport(
	intervals []parsedAuditInterval,
	events []parsedAuditEvent,
	eventCounts map[string]int,
	corruptLines int,
	now time.Time,
	hours int,
	ledgerDailyRaw map[string]int64,
) AuditReport {
	reqEnd := now
	reqStart := now.Add(-time.Duration(hours) * time.Hour)
	reqSpanSec := int64(hours) * 3600

	// Sort and deduplicate intervals chronologically.
	sort.SliceStable(intervals, func(i, j int) bool {
		if !intervals[i].start.Equal(intervals[j].start) {
			return intervals[i].start.Before(intervals[j].start)
		}
		return intervals[i].end.Before(intervals[j].end)
	})
	dedupIvs := intervals[:0]
	for _, iv := range intervals {
		if len(dedupIvs) > 0 {
			prev := dedupIvs[len(dedupIvs)-1]
			if prev.start.Equal(iv.start) && prev.end.Equal(iv.end) && prev.rec.RawBytes == iv.rec.RawBytes && prev.rec.CoveredSec == iv.rec.CoveredSec {
				continue
			}
		}
		dedupIvs = append(dedupIvs, iv)
	}
	intervals = dedupIvs

	sort.SliceStable(events, func(i, j int) bool {
		return events[i].ts.Before(events[j].ts)
	})
	if eventCounts == nil {
		eventCounts = map[string]int{}
		for _, ev := range events {
			eventCounts[ev.rec.Event]++
		}
	}

	// Compute coverage, gaps, summary totals, speeds, and layer shares.
	var (
		coveredSec     int64
		totalRawBytes  int64
		maxSpeedKBps   float64
		maxSpeedNonEst float64
		hasNonEstSpeed bool
		layerTotals    = map[string]int64{}
		totalLayerSec  int64
		coveredStart   time.Time
		coveredEnd     time.Time
	)

	for _, iv := range intervals {
		if coveredStart.IsZero() || iv.start.Before(coveredStart) {
			coveredStart = iv.start
		}
		if coveredEnd.IsZero() || iv.end.After(coveredEnd) {
			coveredEnd = iv.end
		}
		frac := overlapFraction(iv.start, iv.end, reqStart, reqEnd)
		if frac <= 0 {
			continue
		}
		covPart := int64(math.Round(float64(iv.rec.CoveredSec) * frac))
		coveredSec += covPart
		rawPart := int64(math.Round(float64(iv.rec.RawBytes) * frac))
		totalRawBytes += rawPart

		for layer, sec := range iv.rec.LayerSec {
			if sec > 0 {
				part := int64(math.Round(float64(sec) * frac))
				layerTotals[layer] += part
				totalLayerSec += part
			}
		}

		if iv.rec.CoveredSec > 0 && !iv.rec.Estimated {
			spd := float64(iv.rec.RawBytes) / float64(iv.rec.CoveredSec) / 1000.0
			if !hasNonEstSpeed || spd > maxSpeedNonEst {
				maxSpeedNonEst = spd
				hasNonEstSpeed = true
			}
		} else if iv.rec.DurationSec > 0 {
			spd := float64(iv.rec.RawBytes) / float64(iv.rec.DurationSec) / 1000.0
			if spd > maxSpeedKBps {
				maxSpeedKBps = spd
			}
		}
	}
	if hasNonEstSpeed {
		maxSpeedKBps = maxSpeedNonEst
	}
	if coveredSec > reqSpanSec {
		coveredSec = reqSpanSec
	}

	coveragePct := 0.0
	if reqSpanSec > 0 {
		coveragePct = float64(coveredSec) / float64(reqSpanSec) * 100.0
		if coveragePct > 100.0 {
			coveragePct = 100.0
		}
	}

	avgSpeedKBps := 0.0
	if coveredSec > 0 {
		avgSpeedKBps = float64(totalRawBytes) / float64(coveredSec) / 1000.0
	}

	layerShare := make(map[string]float64, len(layerTotals))
	if totalLayerSec > 0 {
		for k, v := range layerTotals {
			layerShare[k] = roundFloat(float64(v)/float64(totalLayerSec), 4)
		}
	}

	// Gaps & Check 1: data_coverage.
	gaps, gapTotal := detectAuditGaps(intervals, reqStart, reqEnd)
	covCheck := evaluateCoverageCheck(coveragePct, gaps, gapTotal)

	// Check 2: unlimited_duration.
	unlimitedCheck := evaluateUnlimitedCheck(intervals, reqStart, reqEnd)

	// Check 3: overspeed.
	overspeedCheck := evaluateOverspeedCheck(intervals)

	// Checks 4, 5, 6: rolling windows (1h, 24h, 30d) strictly from audit intervals.
	win1hCheck, peak1h := evaluateRollingWindowCheck("window_1h", intervals, hourWindowSeconds, hours, func(r AuditIntervalRecord) int64 { return r.HourlyBudgetBytes })
	win24hCheck, peak24h := evaluateRollingWindowCheck("window_24h", intervals, dayWindowSeconds, hours, func(r AuditIntervalRecord) int64 { return r.DailyBudgetBytes })
	win30dCheck, peak30d := evaluateRollingWindowCheck("window_30d", intervals, monthWindowSeconds, hours, func(r AuditIntervalRecord) int64 { return r.MonthlyBudgetBytes })

	// Check 7: write_reliability.
	writeCheck := evaluateWriteReliabilityCheck(intervals, events)

	// Check 8: state_anomalies.
	stateCheck := evaluateStateAnomaliesCheck(intervals, events)

	// Check 9: ledger_reconciliation.
	ledgerCheck := evaluateLedgerReconciliationCheck(intervals, reqStart, reqEnd, now.Location(), ledgerDailyRaw)

	checks := []AuditCheckResult{
		covCheck,
		unlimitedCheck,
		overspeedCheck,
		win1hCheck,
		win24hCheck,
		win30dCheck,
		writeCheck,
		stateCheck,
		ledgerCheck,
	}

	// Overall verdict precedence: fail > insufficient (< 24h active) > warn > pass.
	// Note: "not_covered" checks (e.g. 30d window on a 48h run) never affect verdict.
	hasFail := false
	hasWarn := false
	for _, ch := range checks {
		switch ch.Level {
		case "fail":
			hasFail = true
		case "warn":
			hasWarn = true
		}
	}
	verdict := "pass"
	switch {
	case hasFail:
		verdict = "fail"
	case coveredSec < auditMinActiveSeconds:
		verdict = "insufficient"
	case hasWarn:
		verdict = "warn"
	default:
		verdict = "pass"
	}

	rep := AuditReport{
		Version:         auditSchemaVersion,
		GeneratedAt:     now.UTC().Format(time.RFC3339),
		Verdict:         verdict,
		RequestedHours:  hours,
		RequestedStart:  reqStart.UTC().Format(time.RFC3339),
		RequestedEnd:    reqEnd.UTC().Format(time.RFC3339),
		ActiveSeconds:   coveredSec,
		CoveredSeconds:  coveredSec,
		CoveragePercent: roundFloat(coveragePct, 2),
		CorruptLines:    corruptLines,
		Checks:          checks,
		Gaps:            gaps,
		GapTotal:        gapTotal,
		EventCounts:     eventCounts,
		Summary: AuditReportSummary{
			TotalRawBytes:       totalRawBytes,
			TotalEstimatedBytes: int64(math.Round(float64(totalRawBytes) * policyOverheadMultiplier)),
			AvgSpeedKBps:        roundFloat(avgSpeedKBps, 2),
			MaxSpeedKBps:        roundFloat(maxSpeedKBps, 2),
			LayerShare:          layerShare,
			MaxWindowUsage: AuditMaxWindowUsage{
				Hourly:  peak1h,
				Daily:   peak24h,
				Monthly: peak30d,
			},
			IntervalCount: len(intervals),
		},
	}
	if !coveredStart.IsZero() {
		if coveredStart.Before(reqStart) {
			rep.CoveredStart = reqStart.UTC().Format(time.RFC3339)
		} else {
			rep.CoveredStart = coveredStart.UTC().Format(time.RFC3339)
		}
	}
	if !coveredEnd.IsZero() {
		if coveredEnd.After(reqEnd) {
			rep.CoveredEnd = reqEnd.UTC().Format(time.RFC3339)
		} else {
			rep.CoveredEnd = coveredEnd.UTC().Format(time.RFC3339)
		}
	}
	return rep
}

func overlapFraction(ivStart, ivEnd, winStart, winEnd time.Time) float64 {
	if !ivEnd.After(winStart) || !ivStart.Before(winEnd) {
		return 0
	}
	dur := ivEnd.Sub(ivStart).Seconds()
	if dur <= 0 {
		// Point interval inside window.
		if !ivStart.Before(winStart) && !ivStart.After(winEnd) {
			return 1
		}
		return 0
	}
	s := ivStart
	if s.Before(winStart) {
		s = winStart
	}
	e := ivEnd
	if e.After(winEnd) {
		e = winEnd
	}
	if !e.After(s) {
		return 0
	}
	return e.Sub(s).Seconds() / dur
}

func roundFloat(v float64, decimals int) float64 {
	p := math.Pow(10, float64(decimals))
	return math.Round(v*p) / p
}

func appendAnomalyCapped(dst *[]AuditAnomaly, total *int, a AuditAnomaly) {
	*total++
	if len(*dst) < auditMaxAnomaliesPerItem {
		*dst = append(*dst, a)
	}
}

func detectAuditGaps(intervals []parsedAuditInterval, reqStart, reqEnd time.Time) ([]AuditGap, int) {
	gaps := make([]AuditGap, 0)
	gapTotal := 0
	addGap := func(s, e time.Time) {
		if !e.After(s) {
			return
		}
		dur := int64(math.Round(e.Sub(s).Seconds()))
		if dur <= 0 {
			return
		}
		gapTotal++
		if len(gaps) < auditMaxGaps {
			gaps = append(gaps, AuditGap{
				Start:       s.UTC().Format(time.RFC3339),
				End:         e.UTC().Format(time.RFC3339),
				DurationSec: dur,
			})
		}
	}

	if len(intervals) == 0 {
		addGap(reqStart, reqEnd)
		return gaps, gapTotal
	}
	if intervals[0].start.Sub(reqStart) > auditEdgeGapTolerance {
		addGap(reqStart, intervals[0].start)
	}
	for i, iv := range intervals {
		if i > 0 {
			gap := iv.start.Sub(intervals[i-1].end)
			if gap > auditInterIntervalGapSec*time.Second {
				gs := intervals[i-1].end
				if gs.Before(reqStart) {
					gs = reqStart
				}
				ge := iv.start
				if ge.After(reqEnd) {
					ge = reqEnd
				}
				addGap(gs, ge)
			}
		}
		// Uncovered downtime interval (e.g. helper stopped during [start, end]).
		if iv.rec.CoveredSec == 0 && iv.end.Sub(iv.start) > auditInterIntervalGapSec*time.Second {
			gs := iv.start
			if gs.Before(reqStart) {
				gs = reqStart
			}
			ge := iv.end
			if ge.After(reqEnd) {
				ge = reqEnd
			}
			addGap(gs, ge)
		}
	}
	lastEnd := intervals[len(intervals)-1].end
	if reqEnd.Sub(lastEnd) > auditEdgeGapTolerance {
		addGap(lastEnd, reqEnd)
	}
	return gaps, gapTotal
}

func evaluateCoverageCheck(coveragePct float64, gaps []AuditGap, gapTotal int) AuditCheckResult {
	anomalies := make([]AuditAnomaly, 0, len(gaps))
	level := "pass"
	anomTotal := 0
	if coveragePct < auditCoverageWarnPercent {
		level = "warn"
		anomTotal = gapTotal
		for _, g := range gaps {
			if len(anomalies) >= auditMaxAnomaliesPerItem {
				break
			}
			anomalies = append(anomalies, AuditAnomaly{
				Start:    g.Start,
				End:      g.End,
				Measured: float64(g.DurationSec),
				Detail:   fmt.Sprintf("gap %ds", g.DurationSec),
			})
		}
	}
	return AuditCheckResult{
		ID:           "data_coverage",
		Level:        level,
		Measured:     roundFloat(coveragePct, 2),
		Limit:        auditCoverageWarnPercent,
		Unit:         "percent",
		Anomalies:    anomalies,
		AnomalyTotal: anomTotal,
	}
}

func evaluateUnlimitedCheck(intervals []parsedAuditInterval, reqStart, reqEnd time.Time) AuditCheckResult {
	var totalSec int64
	anomalies := make([]AuditAnomaly, 0)
	anomTotal := 0
	for _, iv := range intervals {
		if iv.rec.UnlimitedSec <= 0 {
			continue
		}
		frac := overlapFraction(iv.start, iv.end, reqStart, reqEnd)
		if frac <= 0 {
			continue
		}
		sec := int64(math.Round(float64(iv.rec.UnlimitedSec) * frac))
		if sec <= 0 {
			continue
		}
		totalSec += sec
		appendAnomalyCapped(&anomalies, &anomTotal, AuditAnomaly{
			Start:    iv.start.UTC().Format(time.RFC3339),
			End:      iv.end.UTC().Format(time.RFC3339),
			Measured: float64(sec),
			Limit:    auditUnlimitedFailSec,
			Detail:   fmt.Sprintf("unlimited %ds", sec),
		})
	}
	level := "pass"
	if totalSec > auditUnlimitedFailSec {
		level = "fail"
	} else if totalSec > 0 {
		level = "warn"
	}
	return AuditCheckResult{
		ID:           "unlimited_duration",
		Level:        level,
		Measured:     float64(totalSec),
		Limit:        auditUnlimitedFailSec,
		Unit:         "seconds",
		Anomalies:    anomalies,
		AnomalyTotal: anomTotal,
	}
}

func evaluateOverspeedCheck(intervals []parsedAuditInterval) AuditCheckResult {
	anomalies := make([]AuditAnomaly, 0)
	anomTotal := 0
	curStreak := 0
	maxStreak := 0
	var prevOverEnd time.Time

	for _, iv := range intervals {
		totalAllowed := iv.rec.AllowedBytes + iv.rec.AllowedGapBytes
		eligible := !iv.rec.Estimated &&
			!iv.rec.GapOverspeedExempt &&
			iv.rec.OverrideSec == 0 &&
			iv.rec.UnlimitedSec == 0 &&
			totalAllowed > 0
		if !eligible {
			curStreak = 0
			continue
		}
		limitBytes := auditOverspeedRatio * float64(totalAllowed)
		if float64(iv.rec.RawBytes) > limitBytes {
			if curStreak > 0 && iv.start.Sub(prevOverEnd) <= auditInterIntervalGapSec*time.Second {
				curStreak++
			} else {
				curStreak = 1
			}
			prevOverEnd = iv.end
			if curStreak > maxStreak {
				maxStreak = curStreak
			}
			ratio := float64(iv.rec.RawBytes) / float64(totalAllowed)
			appendAnomalyCapped(&anomalies, &anomTotal, AuditAnomaly{
				Start:    iv.start.UTC().Format(time.RFC3339),
				End:      iv.end.UTC().Format(time.RFC3339),
				Measured: roundFloat(ratio, 3),
				Limit:    auditOverspeedRatio,
				Detail:   fmt.Sprintf("raw=%d allowed=%d (%.2fx)", iv.rec.RawBytes, totalAllowed, ratio),
			})
		} else {
			curStreak = 0
		}
	}

	level := "pass"
	if maxStreak >= 2 {
		level = "fail"
	} else if anomTotal >= 1 {
		level = "warn"
	}
	return AuditCheckResult{
		ID:           "overspeed",
		Level:        level,
		Measured:     float64(maxStreak),
		Limit:        2,
		Unit:         "consecutive_intervals",
		Anomalies:    anomalies,
		AnomalyTotal: anomTotal,
	}
}

// slidingMaxDeque maintains the maximum int64 over a sliding index range [L, R]
// in O(1) amortized time per step.
type slidingMaxDeque struct {
	idxs []int
	vals []int64
	head int
}

func (d *slidingMaxDeque) push(idx int, val int64) {
	for len(d.vals) > d.head && d.vals[len(d.vals)-1] <= val {
		d.idxs = d.idxs[:len(d.idxs)-1]
		d.vals = d.vals[:len(d.vals)-1]
	}
	d.idxs = append(d.idxs, idx)
	d.vals = append(d.vals, val)
}

func (d *slidingMaxDeque) expireBefore(minIdx int) {
	for d.head < len(d.idxs) && d.idxs[d.head] < minIdx {
		d.head++
	}
	if d.head > 64 && d.head*2 >= len(d.idxs) {
		copy(d.idxs, d.idxs[d.head:])
		copy(d.vals, d.vals[d.head:])
		rem := len(d.idxs) - d.head
		d.idxs = d.idxs[:rem]
		d.vals = d.vals[:rem]
		d.head = 0
	}
}

func (d *slidingMaxDeque) max() int64 {
	if d.head >= len(d.vals) {
		return 0
	}
	return d.vals[d.head]
}

// evaluateRollingWindowCheck recomputes a rolling window (1h, 24h, or 30d)
// strictly from 5-minute audit intervals:
//   - FAIL evaluation uses ONLY intervals completely inside [T-W, T] to prevent
//     boundary false positives; windows containing estimated data or gaps warn
//     instead of failing.
//   - WARN evaluation may include partially-intersecting intervals against the
//     maximum budget observed in the window.
func evaluateRollingWindowCheck(
	id string,
	intervals []parsedAuditInterval,
	windowSec int64,
	requestedHours int,
	budgetOf func(AuditIntervalRecord) int64,
) (AuditCheckResult, AuditWindowPeak) {
	n := len(intervals)
	winDur := time.Duration(windowSec) * time.Second

	// Precompute gap flags per interval.
	gapBefore := make([]bool, n)
	ivHasInternalGap := make([]bool, n)
	hasAnyBudget := false
	for i, iv := range intervals {
		if budgetOf(iv.rec) > 0 {
			hasAnyBudget = true
		}
		if i > 0 && iv.start.Sub(intervals[i-1].end) > auditInterIntervalGapSec*time.Second {
			gapBefore[i] = true
		}
		if (iv.rec.CoveredSec == 0 && iv.end.Sub(iv.start) > auditInterIntervalGapSec*time.Second) ||
			iv.rec.UnreachableSec > auditInterIntervalGapSec {
			ivHasInternalGap[i] = true
		}
	}

	var span time.Duration
	if n > 0 {
		span = intervals[n-1].end.Sub(intervals[0].start)
	}
	sufficientSpan := n > 0 && int64(requestedHours)*3600 >= windowSec && span >= winDur-auditWindowSpanTolerance

	if n == 0 || !hasAnyBudget {
		return AuditCheckResult{
			ID:        id,
			Level:     "not_covered",
			Measured:  0,
			Limit:     0,
			Unit:      "bytes",
			Anomalies: []AuditAnomaly{},
		}, AuditWindowPeak{Covered: false}
	}

	// Strict window state: intervals completely inside [T-W, T] (start >= T-W && end <= T).
	lStrict := 0
	var strictRawSum int64
	strictEstCnt := 0
	strictIntGapCnt := 0
	strictBoundaryGapCnt := 0 // count of i in (lStrict, r] with gapBefore[i]
	strictDisabledCnt := 0
	var strictBudgetMax, strictFloorMax slidingMaxDeque

	// Intersecting window state: intervals overlapping [T-W, T] (end > T-W && start < T).
	lInter := 0
	var interRawSum int64
	interDisabledCnt := 0
	var interBudgetMax slidingMaxDeque

	var (
		peakStrictRaw  int64
		peakStrictEst  int64
		peakBudget     int64
		peakUpperBound int64
		hasFail        bool
		hasWarn        bool
		maxFailEst     float64
		failLimit      float64
		maxWarnEst     float64
		warnLimit      float64
		failAnomalies  = make([]AuditAnomaly, 0)
		failAnomTotal  int
		warnAnomalies  = make([]AuditAnomaly, 0)
		warnAnomTotal  int
	)

	for r := 0; r < n; r++ {
		iv := intervals[r]
		b := budgetOf(iv.rec)
		f := int64(iv.rec.FloorKBps)

		// Add r to strict window.
		strictRawSum += iv.rec.RawBytes
		if iv.rec.Estimated {
			strictEstCnt++
		}
		if ivHasInternalGap[r] {
			strictIntGapCnt++
		}
		if r > lStrict && gapBefore[r] {
			strictBoundaryGapCnt++
		}
		if b <= 0 {
			strictDisabledCnt++
		}
		strictBudgetMax.push(r, b)
		strictFloorMax.push(r, f)

		// Add r to intersecting window.
		interRawSum += iv.rec.RawBytes
		if b <= 0 {
			interDisabledCnt++
		}
		interBudgetMax.push(r, b)

		winEnd := iv.end
		winStart := winEnd.Add(-winDur)

		// Shrink strict window: require intervals[lStrict].start >= winStart.
		for lStrict <= r && intervals[lStrict].start.Before(winStart) {
			old := intervals[lStrict]
			strictRawSum -= old.rec.RawBytes
			if old.rec.Estimated {
				strictEstCnt--
			}
			if ivHasInternalGap[lStrict] {
				strictIntGapCnt--
			}
			if budgetOf(old.rec) <= 0 {
				strictDisabledCnt--
			}
			if lStrict+1 <= r && gapBefore[lStrict+1] {
				strictBoundaryGapCnt--
			}
			lStrict++
		}
		strictBudgetMax.expireBefore(lStrict)
		strictFloorMax.expireBefore(lStrict)

		// Shrink intersecting window: require intervals[lInter].end > winStart.
		for lInter <= r && !intervals[lInter].end.After(winStart) {
			old := intervals[lInter]
			interRawSum -= old.rec.RawBytes
			if budgetOf(old.rec) <= 0 {
				interDisabledCnt--
			}
			lInter++
		}
		interBudgetMax.expireBefore(lInter)

		if lStrict <= r {
			maxB := strictBudgetMax.max()
			maxF := strictFloorMax.max()
			strictEstF := float64(strictRawSum) * policyOverheadMultiplier
			strictEstI := int64(math.Round(strictEstF))
			upperF := float64(maxB) + policyOverheadMultiplier*float64(maxF)*1000.0*float64(windowSec)
			upperI := int64(math.Round(upperF))

			if strictEstI > peakStrictEst || (peakStrictEst == 0 && maxB > peakBudget) {
				peakStrictRaw = strictRawSum
				peakStrictEst = strictEstI
				peakBudget = maxB
				peakUpperBound = upperI
			}

			if strictDisabledCnt == 0 && maxB > 0 && strictEstF > upperF {
				hasEstOrGap := strictEstCnt > 0 || strictIntGapCnt > 0 || strictBoundaryGapCnt > 0
				if !hasEstOrGap {
					hasFail = true
					if strictEstF > maxFailEst {
						maxFailEst = strictEstF
						failLimit = upperF
					}
					appendAnomalyCapped(&failAnomalies, &failAnomTotal, AuditAnomaly{
						Start:    winStart.UTC().Format(time.RFC3339),
						End:      winEnd.UTC().Format(time.RFC3339),
						Measured: math.Round(strictEstF),
						Limit:    math.Round(upperF),
						Detail:   fmt.Sprintf("estimated %.0f > upper bound %.0f", strictEstF, upperF),
					})
				} else {
					hasWarn = true
					if strictEstF > maxWarnEst {
						maxWarnEst = strictEstF
						warnLimit = upperF
					}
					appendAnomalyCapped(&warnAnomalies, &warnAnomTotal, AuditAnomaly{
						Start:    winStart.UTC().Format(time.RFC3339),
						End:      winEnd.UTC().Format(time.RFC3339),
						Measured: math.Round(strictEstF),
						Limit:    math.Round(upperF),
						Detail:   fmt.Sprintf("estimated %.0f > upper bound %.0f (window has estimated/gap data)", strictEstF, upperF),
					})
				}
			}
		}

		if lInter <= r && interDisabledCnt == 0 {
			maxB := interBudgetMax.max()
			if maxB > 0 {
				interEstF := float64(interRawSum) * policyOverheadMultiplier
				if interEstF > float64(maxB) {
					hasWarn = true
					if interEstF > maxWarnEst {
						maxWarnEst = interEstF
						warnLimit = float64(maxB)
					}
					appendAnomalyCapped(&warnAnomalies, &warnAnomTotal, AuditAnomaly{
						Start:    winStart.UTC().Format(time.RFC3339),
						End:      winEnd.UTC().Format(time.RFC3339),
						Measured: math.Round(interEstF),
						Limit:    float64(maxB),
						Detail:   fmt.Sprintf("estimated %.0f > budget %d", interEstF, maxB),
					})
				}
			}
		}
	}

	peak := AuditWindowPeak{
		RawBytes:        peakStrictRaw,
		EstimatedBytes:  peakStrictEst,
		BudgetBytes:     peakBudget,
		UpperBoundBytes: peakUpperBound,
		Covered:         sufficientSpan,
	}

	switch {
	case hasFail:
		return AuditCheckResult{
			ID:           id,
			Level:        "fail",
			Measured:     math.Round(maxFailEst),
			Limit:        math.Round(failLimit),
			Unit:         "bytes",
			Anomalies:    failAnomalies,
			AnomalyTotal: failAnomTotal,
		}, peak
	case hasWarn:
		return AuditCheckResult{
			ID:           id,
			Level:        "warn",
			Measured:     math.Round(maxWarnEst),
			Limit:        math.Round(warnLimit),
			Unit:         "bytes",
			Anomalies:    warnAnomalies,
			AnomalyTotal: warnAnomTotal,
		}, peak
	case !sufficientSpan:
		return AuditCheckResult{
			ID:        id,
			Level:     "not_covered",
			Measured:  float64(peakStrictEst),
			Limit:     float64(peakUpperBound),
			Unit:      "bytes",
			Anomalies: []AuditAnomaly{},
		}, peak
	default:
		return AuditCheckResult{
			ID:        id,
			Level:     "pass",
			Measured:  float64(peakStrictEst),
			Limit:     float64(peakUpperBound),
			Unit:      "bytes",
			Anomalies: []AuditAnomaly{},
		}, peak
	}
}

func evaluateWriteReliabilityCheck(intervals []parsedAuditInterval, events []parsedAuditEvent) AuditCheckResult {
	// Collect write/readback failure events and healthy/successful intervals.
	failEvents := make([]parsedAuditEvent, 0)
	for _, ev := range events {
		if ev.rec.Event == "write_failed" || ev.rec.Event == "readback_failed" {
			failEvents = append(failEvents, ev)
		}
	}

	// Build sorted list of timestamps that break a continuous failure streak:
	// any interval with at least one successful write (writes > write_failures)
	// or a fully healthy interval with zero write failures and covered time.
	hasBreakerBetween := func(t0, t1 time.Time) bool {
		if !t1.After(t0) {
			return false
		}
		for _, iv := range intervals {
			if iv.end.Before(t0) {
				continue
			}
			if iv.start.After(t1) {
				break
			}
			if !iv.start.Before(t0) && !iv.end.After(t1) {
				if iv.rec.Writes > iv.rec.WriteFailures || (iv.rec.WriteFailures == 0 && iv.rec.CoveredSec > 0 && iv.rec.UnreachableSec == 0) {
					return true
				}
			}
		}
		return false
	}

	var maxStreakSec int64
	anomalies := make([]AuditAnomaly, 0)
	anomTotal := 0

	// 1. Evaluate streaks from failure events.
	if len(failEvents) > 0 {
		streakStart := failEvents[0].ts
		streakEnd := failEvents[0].ts
		streakCount := 1
		flushEventStreak := func() {
			dur := int64(math.Round(streakEnd.Sub(streakStart).Seconds()))
			if dur > maxStreakSec {
				maxStreakSec = dur
			}
			appendAnomalyCapped(&anomalies, &anomTotal, AuditAnomaly{
				Start:    streakStart.UTC().Format(time.RFC3339),
				End:      streakEnd.UTC().Format(time.RFC3339),
				Measured: float64(dur),
				Limit:    auditWriteFailStreakSec,
				Detail:   fmt.Sprintf("write/readback failures=%d duration=%ds", streakCount, dur),
			})
		}
		for i := 1; i < len(failEvents); i++ {
			ev := failEvents[i]
			if ev.ts.Sub(streakEnd) <= 3*time.Minute && !hasBreakerBetween(streakEnd, ev.ts) {
				streakEnd = ev.ts
				streakCount++
			} else {
				flushEventStreak()
				streakStart = ev.ts
				streakEnd = ev.ts
				streakCount = 1
			}
		}
		flushEventStreak()
	}

	// 2. Also evaluate streaks from interval counters (catches synthetic interval-only logs).
	var totalIntervalFailures int
	var ivStreakStart, ivStreakEnd time.Time
	inIvStreak := false
	ivStreakFails := 0
	flushIvStreak := func() {
		if !inIvStreak {
			return
		}
		dur := int64(math.Round(ivStreakEnd.Sub(ivStreakStart).Seconds()))
		if dur > maxStreakSec {
			maxStreakSec = dur
		}
		if len(failEvents) == 0 {
			appendAnomalyCapped(&anomalies, &anomTotal, AuditAnomaly{
				Start:    ivStreakStart.UTC().Format(time.RFC3339),
				End:      ivStreakEnd.UTC().Format(time.RFC3339),
				Measured: float64(dur),
				Limit:    auditWriteFailStreakSec,
				Detail:   fmt.Sprintf("interval write_failures=%d duration=%ds", ivStreakFails, dur),
			})
		}
		inIvStreak = false
		ivStreakFails = 0
	}
	for _, iv := range intervals {
		totalIntervalFailures += iv.rec.WriteFailures
		allFailed := iv.rec.WriteFailures > 0 && iv.rec.Writes <= iv.rec.WriteFailures
		if allFailed {
			if inIvStreak && iv.start.Sub(ivStreakEnd) <= auditInterIntervalGapSec*time.Second {
				ivStreakEnd = iv.end
				ivStreakFails += iv.rec.WriteFailures
			} else {
				flushIvStreak()
				inIvStreak = true
				ivStreakStart = iv.start
				ivStreakEnd = iv.end
				ivStreakFails = iv.rec.WriteFailures
			}
		} else {
			flushIvStreak()
			if iv.rec.WriteFailures > 0 && len(failEvents) == 0 {
				appendAnomalyCapped(&anomalies, &anomTotal, AuditAnomaly{
					Start:    iv.start.UTC().Format(time.RFC3339),
					End:      iv.end.UTC().Format(time.RFC3339),
					Measured: float64(iv.rec.WriteFailures),
					Limit:    auditWriteFailStreakSec,
					Detail:   fmt.Sprintf("sporadic write_failures=%d/%d", iv.rec.WriteFailures, iv.rec.Writes),
				})
			}
		}
	}
	flushIvStreak()

	totalFailures := len(failEvents)
	if totalIntervalFailures > totalFailures {
		totalFailures = totalIntervalFailures
	}

	level := "pass"
	if maxStreakSec > auditWriteFailStreakSec {
		level = "fail"
	} else if totalFailures > 0 {
		level = "warn"
	}
	return AuditCheckResult{
		ID:           "write_reliability",
		Level:        level,
		Measured:     float64(maxStreakSec),
		Limit:        auditWriteFailStreakSec,
		Unit:         "seconds",
		Anomalies:    anomalies,
		AnomalyTotal: anomTotal,
	}
}

func evaluateStateAnomaliesCheck(intervals []parsedAuditInterval, events []parsedAuditEvent) AuditCheckResult {
	failAnomalies := make([]AuditAnomaly, 0)
	warnAnomalies := make([]AuditAnomaly, 0)
	failTotal := 0
	warnTotal := 0

	sawOverrideEvent := false
	sawUnreachableEvent := false

	for _, ev := range events {
		switch ev.rec.Event {
		case "snapshot_invalid", "target_mismatch":
			appendAnomalyCapped(&failAnomalies, &failTotal, AuditAnomaly{
				Start:  ev.ts.UTC().Format(time.RFC3339),
				Detail: ev.rec.Event,
			})
		case "override_start":
			sawOverrideEvent = true
			appendAnomalyCapped(&warnAnomalies, &warnTotal, AuditAnomaly{
				Start:  ev.ts.UTC().Format(time.RFC3339),
				Detail: ev.rec.Event,
			})
		case "unreachable_start":
			sawUnreachableEvent = true
			appendAnomalyCapped(&warnAnomalies, &warnTotal, AuditAnomaly{
				Start:  ev.ts.UTC().Format(time.RFC3339),
				Detail: ev.rec.Event,
			})
		case "external_modification", "daemon_restart":
			appendAnomalyCapped(&warnAnomalies, &warnTotal, AuditAnomaly{
				Start:  ev.ts.UTC().Format(time.RFC3339),
				Detail: ev.rec.Event,
			})
		}
	}

	for _, iv := range intervals {
		if iv.rec.OverrideSec > 0 && !sawOverrideEvent {
			appendAnomalyCapped(&warnAnomalies, &warnTotal, AuditAnomaly{
				Start:    iv.start.UTC().Format(time.RFC3339),
				End:      iv.end.UTC().Format(time.RFC3339),
				Measured: float64(iv.rec.OverrideSec),
				Detail:   "override",
			})
		}
		if iv.rec.UnreachableSec > 0 && !sawUnreachableEvent {
			appendAnomalyCapped(&warnAnomalies, &warnTotal, AuditAnomaly{
				Start:    iv.start.UTC().Format(time.RFC3339),
				End:      iv.end.UTC().Format(time.RFC3339),
				Measured: float64(iv.rec.UnreachableSec),
				Detail:   "unreachable",
			})
		}
		if iv.rec.UnrestrictedTorrents > 0 {
			appendAnomalyCapped(&warnAnomalies, &warnTotal, AuditAnomaly{
				Start:    iv.start.UTC().Format(time.RFC3339),
				End:      iv.end.UTC().Format(time.RFC3339),
				Measured: float64(iv.rec.UnrestrictedTorrents),
				Detail:   fmt.Sprintf("unrestricted_torrents=%d", iv.rec.UnrestrictedTorrents),
			})
		}
	}

	level := "pass"
	anomalies := make([]AuditAnomaly, 0, auditMaxAnomaliesPerItem)
	total := failTotal + warnTotal
	if failTotal > 0 {
		level = "fail"
		anomalies = append(anomalies, failAnomalies...)
		for _, w := range warnAnomalies {
			if len(anomalies) >= auditMaxAnomaliesPerItem {
				break
			}
			anomalies = append(anomalies, w)
		}
	} else if warnTotal > 0 {
		level = "warn"
		anomalies = append(anomalies, warnAnomalies...)
	}

	return AuditCheckResult{
		ID:           "state_anomalies",
		Level:        level,
		Measured:     float64(total),
		Limit:        0,
		Unit:         "count",
		Anomalies:    anomalies,
		AnomalyTotal: total,
	}
}

func localDayStart(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, t.Location())
}

func evaluateLedgerReconciliationCheck(
	intervals []parsedAuditInterval,
	reqStart, reqEnd time.Time,
	loc *time.Location,
	ledgerDailyRaw map[string]int64,
) AuditCheckResult {
	if ledgerDailyRaw == nil || len(intervals) == 0 {
		return AuditCheckResult{
			ID:        "ledger_reconciliation",
			Level:     "not_covered",
			Measured:  0,
			Limit:     auditLedgerMaxDiffPct,
			Unit:      "percent",
			Anomalies: []AuditAnomaly{},
		}
	}
	if loc == nil {
		loc = time.UTC
	}

	firstStart := intervals[0].start
	lastEnd := intervals[len(intervals)-1].end

	// Accumulate audit daily raw bytes and covered seconds per local calendar day.
	auditDailyBytes := map[string]int64{}
	auditDailyCovered := map[string]float64{}
	for _, iv := range intervals {
		w0 := iv.start.In(loc)
		w1 := iv.end.In(loc)
		totalSec := w1.Sub(w0).Seconds()
		if totalSec <= 0 {
			key := w1.Format("2006-01-02")
			auditDailyBytes[key] += iv.rec.RawBytes
			auditDailyCovered[key] += float64(iv.rec.CoveredSec)
			continue
		}
		cur := localDayStart(w0)
		endDay := localDayStart(w1)
		fRaw := float64(iv.rec.RawBytes)
		fCov := float64(iv.rec.CoveredSec)
		for !cur.After(endDay) {
			next := cur.AddDate(0, 0, 1)
			segStart := cur
			if segStart.Before(w0) {
				segStart = w0
			}
			segEnd := next
			if segEnd.After(w1) {
				segEnd = w1
			}
			if segEnd.After(segStart) {
				key := cur.Format("2006-01-02")
				prevCum := int64(math.Round(fRaw * segStart.Sub(w0).Seconds() / totalSec))
				nextCum := int64(math.Round(fRaw * segEnd.Sub(w0).Seconds() / totalSec))
				auditDailyBytes[key] += nextCum - prevCum
				auditDailyCovered[key] += fCov * segEnd.Sub(segStart).Seconds() / totalSec
			}
			cur = next
		}
	}

	// Iterate complete local calendar days inside [reqStart, reqEnd] that have full audit coverage.
	curDay := localDayStart(reqStart.In(loc))
	if curDay.Before(reqStart) {
		curDay = curDay.AddDate(0, 0, 1)
	}

	completeDays := 0
	maxDiffPct := 0.0
	anomalies := make([]AuditAnomaly, 0)
	anomTotal := 0

	for !curDay.AddDate(0, 0, 1).After(reqEnd) {
		nextDay := curDay.AddDate(0, 0, 1)
		dayDurSec := nextDay.Sub(curDay).Seconds()
		key := curDay.Format("2006-01-02")

		// Require that the audit log actually spans and covers this full day.
		if !firstStart.After(curDay.Add(5*time.Minute)) &&
			!lastEnd.Before(nextDay.Add(-5*time.Minute)) &&
			auditDailyCovered[key] >= 0.95*dayDurSec {
			completeDays++
			aBytes := auditDailyBytes[key]
			lBytes := ledgerDailyRaw[key]
			denom := aBytes
			if lBytes > denom {
				denom = lBytes
			}
			diffPct := 0.0
			if denom > 0 {
				diff := aBytes - lBytes
				if diff < 0 {
					diff = -diff
				}
				diffPct = float64(diff) / float64(denom) * 100.0
			}
			if diffPct > maxDiffPct {
				maxDiffPct = diffPct
			}
			if diffPct > auditLedgerMaxDiffPct {
				appendAnomalyCapped(&anomalies, &anomTotal, AuditAnomaly{
					Start:    curDay.UTC().Format(time.RFC3339),
					End:      nextDay.UTC().Format(time.RFC3339),
					Measured: roundFloat(diffPct, 2),
					Limit:    auditLedgerMaxDiffPct,
					Detail:   fmt.Sprintf("date=%s audit_bytes=%d ledger_bytes=%d", key, aBytes, lBytes),
				})
			}
		}
		curDay = nextDay
	}

	if completeDays == 0 {
		return AuditCheckResult{
			ID:        "ledger_reconciliation",
			Level:     "not_covered",
			Measured:  0,
			Limit:     auditLedgerMaxDiffPct,
			Unit:      "percent",
			Anomalies: []AuditAnomaly{},
		}
	}

	level := "pass"
	if anomTotal > 0 {
		level = "fail"
	}
	return AuditCheckResult{
		ID:           "ledger_reconciliation",
		Level:        level,
		Measured:     roundFloat(maxDiffPct, 2),
		Limit:        auditLedgerMaxDiffPct,
		Unit:         "percent",
		Anomalies:    anomalies,
		AnomalyTotal: anomTotal,
	}
}
