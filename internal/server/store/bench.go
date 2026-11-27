package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/alcorops/alcorops/internal/shared/protocol"
)

type BenchRun struct {
	ID                  string     `json:"id"`
	NodeID              string     `json:"node_id"`
	AppID               string     `json:"app_id"`
	InstanceID          string     `json:"instance_id"`
	ModelName           string     `json:"model_name"`
	Endpoint            string     `json:"endpoint"`
	AppVersion          string     `json:"app_version"`
	Devices             string     `json:"devices"`
	TPSize              int        `json:"tp_size"`
	Preset              string     `json:"preset"`
	Status              string     `json:"status"`
	Note                string     `json:"note"`
	ErrorMsg            string     `json:"error_msg"`
	RemoteDir           string     `json:"remote_dir"`
	ReportMD            string     `json:"report_md"`
	ConfigJSON          string     `json:"config_json"`
	HardwareSummaryJSON string     `json:"hardware_summary_json"`
	HardwareSamplesJSON string     `json:"hardware_samples_json"`
	OperatorID          string     `json:"operator_id"`
	StartedAt           *time.Time `json:"started_at,omitempty"`
	FinishedAt          *time.Time `json:"finished_at,omitempty"`
	CreatedAt           time.Time  `json:"created_at"`
}

type BenchCase struct {
	ID          int64   `json:"id"`
	RunID       string  `json:"run_id"`
	CaseName    string  `json:"case_name"`
	Parallel    int     `json:"parallel"`
	NumRequests int     `json:"num_requests"`
	InTokens    int     `json:"in_tokens"`
	OutTokens   int     `json:"out_tokens"`
	Success     int     `json:"success"`
	Failed      int     `json:"failed"`
	QPS         float64 `json:"qps"`
	OutTokS     float64 `json:"out_tok_s"`
	TotalTokS   float64 `json:"total_tok_s"`
	TTFTAvgS    float64 `json:"ttft_avg_s"`
	TTFTP50S    float64 `json:"ttft_p50_s"`
	TTFTP95S    float64 `json:"ttft_p95_s"`
	TTFTP99S    float64 `json:"ttft_p99_s"`
	TPOTAvgS    float64 `json:"tpot_avg_s"`
	TPOTP95S    float64 `json:"tpot_p95_s"`
	LatencyAvgS float64 `json:"latency_avg_s"`
	LatencyP95S float64 `json:"latency_p95_s"`
}

type BenchRunFilter struct {
	NodeID string
	AppID  string
	Status string
	Limit  int
}

func ensureBenchColumns(db *sql.DB) error {
	migrations := []struct {
		table   string
		column  string
		ddlType string
	}{
		{"bench_runs", "endpoint", "TEXT NOT NULL DEFAULT ''"},
		{"bench_runs", "note", "TEXT NOT NULL DEFAULT ''"},
		{"bench_runs", "error_msg", "TEXT NOT NULL DEFAULT ''"},
		{"bench_runs", "config_json", "TEXT NOT NULL DEFAULT '{}'"},
		{"bench_runs", "hardware_summary_json", "TEXT NOT NULL DEFAULT '{}'"},
		{"bench_runs", "hardware_samples_json", "TEXT NOT NULL DEFAULT '[]'"},
		{"bench_cases", "total_tok_s", "REAL NOT NULL DEFAULT 0"},
		{"bench_cases", "ttft_p50_s", "REAL NOT NULL DEFAULT 0"},
		{"bench_cases", "ttft_p99_s", "REAL NOT NULL DEFAULT 0"},
		{"bench_cases", "tpot_p95_s", "REAL NOT NULL DEFAULT 0"},
		{"bench_cases", "latency_p95_s", "REAL NOT NULL DEFAULT 0"},
	}

	existing := make(map[string]map[string]bool)
	for _, tbl := range []string{"bench_runs", "bench_cases"} {
		cols, err := tableColumns(db, tbl)
		if err != nil {
			return err
		}
		existing[tbl] = cols
	}

	for _, m := range migrations {
		if existing[m.table][m.column] {
			continue
		}
		stmt := fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s", m.table, m.column, m.ddlType)
		if _, err := db.Exec(stmt); err != nil {
			return err
		}
		existing[m.table][m.column] = true
	}
	return nil
}

func tableColumns(db *sql.DB, table string) (map[string]bool, error) {
	rows, err := db.Query(fmt.Sprintf("PRAGMA table_info(%s)", table))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols := make(map[string]bool)
	for rows.Next() {
		var (
			cid        int
			name, ctyp string
			notnull    int
			dflt       sql.NullString
			pk         int
		)
		if err := rows.Scan(&cid, &name, &ctyp, &notnull, &dflt, &pk); err != nil {
			return nil, err
		}
		cols[name] = true
	}
	return cols, rows.Err()
}

func (s *Store) FailStaleBenchRuns() error {
	_, err := s.db.Exec(
		`UPDATE bench_runs SET status = 'failed', error_msg = CASE WHEN error_msg = '' THEN 'control plane restarted before benchmark finished' ELSE error_msg END, finished_at = COALESCE(finished_at, ?) WHERE status IN ('pending', 'running')`,
		time.Now().UTC(),
	)
	return err
}

func (s *Store) CreateBenchRun(r BenchRun) error {
	if r.Status == "" {
		r.Status = "running"
	}
	if r.Preset == "" {
		r.Preset = "custom"
	}
	if r.TPSize <= 0 {
		r.TPSize = 1
	}
	if r.ConfigJSON == "" {
		r.ConfigJSON = "{}"
	}
	if r.HardwareSummaryJSON == "" {
		r.HardwareSummaryJSON = "{}"
	}
	if r.HardwareSamplesJSON == "" {
		r.HardwareSamplesJSON = "[]"
	}
	now := time.Now().UTC()
	if r.StartedAt == nil {
		r.StartedAt = &now
	}
	_, err := s.db.Exec(
		`INSERT INTO bench_runs (
			id, node_id, app_id, instance_id, model_name, endpoint, app_version, devices, tp_size,
			preset, status, note, error_msg, remote_dir, report_md, config_json, hardware_summary_json, hardware_samples_json,
			operator_id, started_at, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.ID, r.NodeID, r.AppID, r.InstanceID, r.ModelName, r.Endpoint, r.AppVersion, r.Devices, r.TPSize,
		r.Preset, r.Status, r.Note, r.ErrorMsg, r.RemoteDir, r.ReportMD, r.ConfigJSON, r.HardwareSummaryJSON, r.HardwareSamplesJSON,
		r.OperatorID, r.StartedAt, now,
	)
	return err
}

func (s *Store) UpdateBenchRunStatus(id, status, errMsg string) error {
	var finished *time.Time
	if status == "succeeded" || status == "failed" || status == "cancelled" {
		now := time.Now().UTC()
		finished = &now
	}
	_, err := s.db.Exec(
		`UPDATE bench_runs SET status = ?, error_msg = CASE WHEN ? != '' THEN ? ELSE error_msg END, finished_at = COALESCE(?, finished_at) WHERE id = ?`,
		status, errMsg, errMsg, finished, id,
	)
	return err
}

func (s *Store) UpsertBenchCase(c protocol.BenchCaseResult) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.Exec(`DELETE FROM bench_cases WHERE run_id = ? AND case_name = ?`, c.RunID, c.CaseName); err != nil {
		return err
	}
	if err := insertBenchCaseTx(tx, c); err != nil {
		return err
	}
	return tx.Commit()
}

func insertBenchCaseTx(tx *sql.Tx, c protocol.BenchCaseResult) error {
	_, err := tx.Exec(
		`INSERT INTO bench_cases (
			run_id, case_name, parallel, num_requests, in_tokens, out_tokens,
			success, failed, qps, out_tok_s, total_tok_s,
			ttft_avg_s, ttft_p50_s, ttft_p95_s, ttft_p99_s,
			tpot_avg_s, tpot_p95_s, latency_avg_s, latency_p95_s
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		c.RunID, c.CaseName, c.Parallel, c.NumRequests, c.InTokens, c.OutTokens,
		c.Success, c.Failed, c.QPS, c.OutTokS, c.TotalTokS,
		c.TTFTAvgS, c.TTFTP50S, c.TTFTP95S, c.TTFTP99S,
		c.TPOTAvgS, c.TPOTP95S, c.LatencyAvgS, c.LatencyP95S,
	)
	return err
}

func (s *Store) CompleteBenchRun(
	runID string,
	status string,
	errMsg string,
	reportMD string,
	hwSummaryJSON string,
	hwSamplesJSON string,
	cases []protocol.BenchCaseResult,
	finishedAt *time.Time,
) error {
	if hwSummaryJSON == "" {
		hwSummaryJSON = "{}"
	}
	if hwSamplesJSON == "" {
		hwSamplesJSON = "[]"
	}
	fin := time.Now().UTC()
	if finishedAt != nil {
		fin = *finishedAt
	}

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.Exec(
		`UPDATE bench_runs SET status = ?, error_msg = ?, report_md = ?, hardware_summary_json = ?, hardware_samples_json = ?, finished_at = ? WHERE id = ?`,
		status, errMsg, reportMD, hwSummaryJSON, hwSamplesJSON, fin, runID,
	); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM bench_cases WHERE run_id = ?`, runID); err != nil {
		return err
	}
	for _, c := range cases {
		c.RunID = runID
		if err := insertBenchCaseTx(tx, c); err != nil {
			return err
		}
	}
	return tx.Commit()
}

const benchRunColumns = `id, node_id, app_id, instance_id, model_name, endpoint, app_version, devices, tp_size,
	preset, status, note, error_msg, remote_dir, report_md, config_json, hardware_summary_json, hardware_samples_json,
	operator_id, started_at, finished_at, created_at`

func scanBenchRun(sc scanner) (*BenchRun, error) {
	var r BenchRun
	var started, finished sql.NullTime
	if err := sc.Scan(
		&r.ID, &r.NodeID, &r.AppID, &r.InstanceID, &r.ModelName, &r.Endpoint, &r.AppVersion, &r.Devices, &r.TPSize,
		&r.Preset, &r.Status, &r.Note, &r.ErrorMsg, &r.RemoteDir, &r.ReportMD, &r.ConfigJSON, &r.HardwareSummaryJSON, &r.HardwareSamplesJSON,
		&r.OperatorID, &started, &finished, &r.CreatedAt,
	); err != nil {
		return nil, err
	}
	if started.Valid {
		t := started.Time
		r.StartedAt = &t
	}
	if finished.Valid {
		t := finished.Time
		r.FinishedAt = &t
	}
	return &r, nil
}

func (s *Store) listCasesForRuns(runIDs []string) (map[string][]protocol.BenchCaseResult, error) {
	out := make(map[string][]protocol.BenchCaseResult)
	if len(runIDs) == 0 {
		return out, nil
	}
	placeholders := make([]string, len(runIDs))
	args := make([]any, len(runIDs))
	for i, id := range runIDs {
		placeholders[i] = "?"
		args[i] = id
	}
	q := fmt.Sprintf(
		`SELECT id, run_id, case_name, parallel, num_requests, in_tokens, out_tokens,
			success, failed, qps, out_tok_s, total_tok_s,
			ttft_avg_s, ttft_p50_s, ttft_p95_s, ttft_p99_s,
			tpot_avg_s, tpot_p95_s, latency_avg_s, latency_p95_s
		FROM bench_cases WHERE run_id IN (%s) ORDER BY id ASC`,
		strings.Join(placeholders, ","),
	)
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var c protocol.BenchCaseResult
		if err := rows.Scan(
			&c.ID, &c.RunID, &c.CaseName, &c.Parallel, &c.NumRequests, &c.InTokens, &c.OutTokens,
			&c.Success, &c.Failed, &c.QPS, &c.OutTokS, &c.TotalTokS,
			&c.TTFTAvgS, &c.TTFTP50S, &c.TTFTP95S, &c.TTFTP99S,
			&c.TPOTAvgS, &c.TPOTP95S, &c.LatencyAvgS, &c.LatencyP95S,
		); err != nil {
			return nil, err
		}
		total := c.Success + c.Failed
		if total == 0 {
			total = c.NumRequests
		}
		if total > 0 && c.Success > 0 {
			c.SuccessRate = float64(int(float64(c.Success)*10000.0/float64(total)+0.5)) / 100.0
		}
		out[c.RunID] = append(out[c.RunID], c)
	}
	return out, rows.Err()
}

func (s *Store) GetBenchRun(id string) (*protocol.BenchRunDetail, error) {
	row := s.db.QueryRow(`SELECT `+benchRunColumns+` FROM bench_runs WHERE id = ?`, id)
	r, err := scanBenchRun(row)
	if err != nil {
		return nil, err
	}
	casesMap, err := s.listCasesForRuns([]string{id})
	if err != nil {
		return nil, err
	}
	detail := benchRunToDetail(r, casesMap[id], true)
	return &detail, nil
}

func (s *Store) ListBenchRuns(filter BenchRunFilter) ([]protocol.BenchRunDetail, error) {
	limit := filter.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var conds []string
	var args []any
	if filter.NodeID != "" {
		conds = append(conds, "node_id = ?")
		args = append(args, filter.NodeID)
	}
	if filter.AppID != "" {
		conds = append(conds, "app_id = ?")
		args = append(args, filter.AppID)
	}
	if filter.Status != "" {
		conds = append(conds, "status = ?")
		args = append(args, filter.Status)
	}
	where := ""
	if len(conds) > 0 {
		where = "WHERE " + strings.Join(conds, " AND ")
	}
	args = append(args, limit)
	q := fmt.Sprintf(`SELECT %s FROM bench_runs %s ORDER BY created_at DESC LIMIT ?`, benchRunColumns, where)
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var runs []*BenchRun
	var ids []string
	for rows.Next() {
		r, err := scanBenchRun(rows)
		if err != nil {
			return nil, err
		}
		runs = append(runs, r)
		ids = append(ids, r.ID)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	casesMap, err := s.listCasesForRuns(ids)
	if err != nil {
		return nil, err
	}

	out := make([]protocol.BenchRunDetail, 0, len(runs))
	for _, r := range runs {
		out = append(out, benchRunToDetail(r, casesMap[r.ID], false))
	}
	return out, nil
}

func (s *Store) GetBenchRunsByIDs(ids []string) ([]protocol.BenchRunDetail, error) {
	if len(ids) == 0 {
		return []protocol.BenchRunDetail{}, nil
	}
	placeholders := make([]string, len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		placeholders[i] = "?"
		args[i] = id
	}
	q := fmt.Sprintf(`SELECT %s FROM bench_runs WHERE id IN (%s)`, benchRunColumns, strings.Join(placeholders, ","))
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	byID := make(map[string]*BenchRun, len(ids))
	for rows.Next() {
		r, err := scanBenchRun(rows)
		if err != nil {
			return nil, err
		}
		byID[r.ID] = r
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	casesMap, err := s.listCasesForRuns(ids)
	if err != nil {
		return nil, err
	}

	out := make([]protocol.BenchRunDetail, 0, len(ids))
	for _, id := range ids {
		if r, ok := byID[id]; ok {
			out = append(out, benchRunToDetail(r, casesMap[id], true))
		}
	}
	return out, nil
}

func benchRunToDetail(r *BenchRun, cases []protocol.BenchCaseResult, includeHeavy bool) protocol.BenchRunDetail {
	if cases == nil {
		cases = []protocol.BenchCaseResult{}
	}
	d := protocol.BenchRunDetail{
		ID:         r.ID,
		NodeID:     r.NodeID,
		AppID:      r.AppID,
		InstanceID: r.InstanceID,
		ModelName:  r.ModelName,
		Endpoint:   r.Endpoint,
		AppVersion: r.AppVersion,
		Devices:    r.Devices,
		TPSize:     r.TPSize,
		Preset:     r.Preset,
		Status:     r.Status,
		Note:       r.Note,
		ErrorMsg:   r.ErrorMsg,
		RemoteDir:  r.RemoteDir,
		OperatorID: r.OperatorID,
		Cases:      cases,
		StartedAt:  r.StartedAt,
		FinishedAt: r.FinishedAt,
		CreatedAt:  r.CreatedAt,
	}
	if r.ConfigJSON != "" && r.ConfigJSON != "{}" {
		var specs []protocol.BenchCaseSpec
		if json.Unmarshal([]byte(r.ConfigJSON), &specs) == nil && len(specs) > 0 {
			d.CasesSpec = specs
			d.TotalCases = len(specs)
		}
	}
	if r.HardwareSummaryJSON != "" && r.HardwareSummaryJSON != "{}" {
		var hw protocol.BenchHardwareSummary
		if json.Unmarshal([]byte(r.HardwareSummaryJSON), &hw) == nil && (hw.SampleCount > 0 || len(hw.TargetDevices) > 0) {
			d.HardwareSummary = &hw
		}
	}
	if includeHeavy {
		d.ReportMD = r.ReportMD
		if r.HardwareSamplesJSON != "" && r.HardwareSamplesJSON != "[]" {
			var samples []protocol.BenchHardwareSample
			if json.Unmarshal([]byte(r.HardwareSamplesJSON), &samples) == nil && len(samples) > 0 {
				d.HardwareSamples = samples
			}
		}
	}
	return d
}
