package service

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/alcorops/alcorops/internal/server/store"
	"github.com/alcorops/alcorops/internal/shared/protocol"
)

// HTTPStatusError preserves HTTP status codes (such as 409 Conflict) across agent proxy calls.
type HTTPStatusError struct {
	StatusCode int
	Message    string
}

func (e *HTTPStatusError) Error() string {
	return e.Message
}

func (s *Service) ProxyJSONWithStatus(ctx context.Context, nodeID, method, agentPath string, reqBody any, respOut any) error {
	cli, err := s.Hub.ClientFor(nodeID)
	if err != nil {
		return &HTTPStatusError{StatusCode: http.StatusBadGateway, Message: err.Error()}
	}
	var bodyReader io.Reader
	if reqBody != nil {
		b, err := json.Marshal(reqBody)
		if err != nil {
			return &HTTPStatusError{StatusCode: http.StatusBadRequest, Message: err.Error()}
		}
		bodyReader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://agent"+agentPath, bodyReader)
	if err != nil {
		return &HTTPStatusError{StatusCode: http.StatusBadRequest, Message: err.Error()}
	}
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := cli.Do(req)
	if err != nil {
		return &HTTPStatusError{StatusCode: http.StatusBadGateway, Message: err.Error()}
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return &HTTPStatusError{StatusCode: http.StatusBadGateway, Message: err.Error()}
	}
	if resp.StatusCode >= 400 {
		var errDoc struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(raw, &errDoc) == nil && errDoc.Error != "" {
			return &HTTPStatusError{StatusCode: resp.StatusCode, Message: errDoc.Error}
		}
		return &HTTPStatusError{StatusCode: resp.StatusCode, Message: fmt.Sprintf("agent HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))}
	}
	if respOut != nil && len(raw) > 0 {
		return json.Unmarshal(raw, respOut)
	}
	return nil
}

type benchSSEFrame struct {
	Event string
	Data  []byte
}

type benchStreamHub struct {
	mu     sync.Mutex
	frames []benchSSEFrame
	subs   map[chan benchSSEFrame]struct{}
	done   bool
}

func newBenchStreamHub() *benchStreamHub {
	return &benchStreamHub{
		subs: make(map[chan benchSSEFrame]struct{}),
	}
}

func (h *benchStreamHub) publish(event string, data []byte) {
	cp := append([]byte(nil), data...)
	frame := benchSSEFrame{Event: event, Data: cp}

	h.mu.Lock()
	if event == "log" && len(h.frames) >= 2400 {
		trimmed := make([]benchSSEFrame, 0, len(h.frames))
		dropped := false
		for _, f := range h.frames {
			if !dropped && f.Event == "log" {
				dropped = true
				continue
			}
			trimmed = append(trimmed, f)
		}
		h.frames = trimmed
	}
	h.frames = append(h.frames, frame)
	if event == "done" {
		h.done = true
	}
	subs := make([]chan benchSSEFrame, 0, len(h.subs))
	for ch := range h.subs {
		subs = append(subs, ch)
	}
	h.mu.Unlock()

	for _, ch := range subs {
		select {
		case ch <- frame:
		default:
			if event == "done" || event == "case_done" {
				select {
				case <-ch:
				default:
				}
				select {
				case ch <- frame:
				default:
				}
			}
		}
	}
}

func (h *benchStreamHub) subscribe() (replay []benchSSEFrame, ch chan benchSSEFrame, done bool, unsub func()) {
	ch = make(chan benchSSEFrame, 256)
	h.mu.Lock()
	replay = append([]benchSSEFrame(nil), h.frames...)
	done = h.done
	if !done {
		h.subs[ch] = struct{}{}
	}
	h.mu.Unlock()

	unsub = func() {
		h.mu.Lock()
		delete(h.subs, ch)
		h.mu.Unlock()
	}
	return replay, ch, done, unsub
}

func (s *Service) GetBenchPresets(ctx context.Context, nodeID string) (protocol.BenchPresetsResponse, error) {
	if strings.TrimSpace(nodeID) == "" {
		return protocol.BenchPresetsResponse{}, &HTTPStatusError{StatusCode: http.StatusBadRequest, Message: "node query parameter is required"}
	}
	var out protocol.BenchPresetsResponse
	if err := s.ProxyJSONWithStatus(ctx, nodeID, http.MethodGet, "/agent/v1/bench/presets", nil, &out); err != nil {
		return protocol.BenchPresetsResponse{}, err
	}
	return out, nil
}

func (s *Service) StartBenchmark(
	ctx context.Context,
	req protocol.StartBenchRequest,
	operator *store.User,
	ipAddr string,
) (*protocol.BenchRunDetail, error) {
	req.NodeID = strings.TrimSpace(req.NodeID)
	req.AppID = strings.TrimSpace(req.AppID)
	req.InstanceID = strings.TrimSpace(req.InstanceID)
	req.Preset = strings.TrimSpace(req.Preset)
	if req.NodeID == "" || req.AppID == "" || req.InstanceID == "" {
		return nil, &HTTPStatusError{StatusCode: http.StatusBadRequest, Message: "node_id, app_id, and instance_id are required"}
	}
	node, err := s.Store.GetNode(req.NodeID)
	if err != nil {
		return nil, &HTTPStatusError{StatusCode: http.StatusNotFound, Message: fmt.Sprintf("node %q not found", req.NodeID)}
	}
	if node.Status == "maintenance" {
		return nil, &HTTPStatusError{
			StatusCode: http.StatusConflict,
			Message:    fmt.Sprintf("node %q is in maintenance mode", req.NodeID),
		}
	}
	if !s.Hub.IsOnline(req.NodeID) {
		return nil, &HTTPStatusError{StatusCode: http.StatusBadGateway, Message: fmt.Sprintf("node %q is offline", req.NodeID)}
	}

	runID := generateBenchRunID(req.AppID, req.InstanceID)
	agentReq := protocol.AgentBenchStartRequest{
		RunID:      runID,
		AppID:      req.AppID,
		InstanceID: req.InstanceID,
		Preset:     req.Preset,
		Cases:      req.Cases,
		ModelName:  strings.TrimSpace(req.ModelName),
		Endpoint:   strings.TrimSpace(req.Endpoint),
		Note:       strings.TrimSpace(req.Note),
	}

	var agentResp protocol.AgentBenchStartResponse
	if err := s.ProxyJSONWithStatus(ctx, req.NodeID, http.MethodPost, "/agent/v1/bench/runs", agentReq, &agentResp); err != nil {
		return nil, err
	}

	cfgBytes, _ := json.Marshal(agentResp.Cases)
	if err := s.Store.CreateBenchRun(store.BenchRun{
		ID:         runID,
		NodeID:     req.NodeID,
		AppID:      agentResp.AppID,
		InstanceID: agentResp.InstanceID,
		ModelName:  agentResp.ModelName,
		Endpoint:   agentResp.Endpoint,
		AppVersion: agentResp.AppVersion,
		Devices:    agentResp.Devices,
		TPSize:     agentResp.TPSize,
		Preset:     agentResp.Preset,
		Status:     "running",
		Note:       req.Note,
		RemoteDir:  agentResp.RemoteDir,
		ConfigJSON: string(cfgBytes),
		OperatorID: operator.ID,
		StartedAt:  &agentResp.StartedAt,
	}); err != nil {
		return nil, &HTTPStatusError{StatusCode: http.StatusInternalServerError, Message: fmt.Sprintf("persist benchmark run: %v", err)}
	}

	auditDetail, _ := json.Marshal(map[string]any{
		"node_id":     req.NodeID,
		"app_id":      agentResp.AppID,
		"instance_id": agentResp.InstanceID,
		"model_name":  agentResp.ModelName,
		"preset":      agentResp.Preset,
		"cases_count": len(agentResp.Cases),
	})
	_ = s.Store.WriteAuditLog(store.AuditLog{
		OperatorID:   operator.ID,
		OperatorName: operator.Username,
		Action:       "bench.start",
		TargetType:   "bench",
		TargetID:     runID,
		DetailJSON:   string(auditDetail),
		IPAddr:       ipAddr,
	})

	streamHub := newBenchStreamHub()
	s.benchMu.Lock()
	if s.benchHubs == nil {
		s.benchHubs = make(map[string]*benchStreamHub)
	}
	s.benchHubs[runID] = streamHub
	s.benchMu.Unlock()

	go s.watchBenchRun(req.NodeID, runID, streamHub)

	return s.Store.GetBenchRun(runID)
}

func (s *Service) watchBenchRun(nodeID, runID string, streamHub *benchStreamHub) {
	defer func() {
		time.AfterFunc(5*time.Minute, func() {
			s.benchMu.Lock()
			if cur, ok := s.benchHubs[runID]; ok && cur == streamHub {
				delete(s.benchHubs, runID)
			}
			s.benchMu.Unlock()
		})
	}()

	cli, err := s.Hub.ClientFor(nodeID)
	if err != nil {
		s.finalizeWatchFailure(runID, streamHub, fmt.Sprintf("connect to agent stream: %v", err))
		return
	}

	target := fmt.Sprintf("http://agent/agent/v1/bench/runs/%s/stream", url.PathEscape(runID))
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, target, nil)
	if err != nil {
		s.finalizeWatchFailure(runID, streamHub, err.Error())
		return
	}
	resp, err := cli.Do(req)
	if err != nil {
		s.finalizeWatchFailure(runID, streamHub, fmt.Sprintf("agent stream error: %v", err))
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		body, _ := io.ReadAll(resp.Body)
		s.finalizeWatchFailure(runID, streamHub, fmt.Sprintf("agent stream HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body))))
		return
	}

	gotDone := s.consumeAgentBenchSSE(runID, resp.Body, streamHub)
	if gotDone {
		return
	}

	// Stream ended before done event; attempt fallback fetch of final run state from agent.
	time.Sleep(1500 * time.Millisecond)
	var detail protocol.BenchRunDetail
	if err := s.ProxyJSONWithStatus(context.Background(), nodeID, http.MethodGet, "/agent/v1/bench/runs/"+url.PathEscape(runID), nil, &detail); err == nil {
		if detail.Status == "succeeded" || detail.Status == "failed" || detail.Status == "cancelled" {
			s.persistDoneState(runID, protocol.BenchDoneEvent{
				RunID:           runID,
				Status:          detail.Status,
				ErrorMsg:        detail.ErrorMsg,
				ReportMD:        detail.ReportMD,
				HardwareSummary: detail.HardwareSummary,
				HardwareSamples: detail.HardwareSamples,
				Cases:           detail.Cases,
				FinishedAt:      detail.FinishedAt,
				Run:             &detail,
			}, streamHub)
			return
		}
	}

	s.finalizeWatchFailure(runID, streamHub, "agent stream disconnected unexpectedly")
}

func (s *Service) consumeAgentBenchSSE(runID string, body io.Reader, streamHub *benchStreamHub) bool {
	sc := bufio.NewScanner(body)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)

	var eventName string
	var dataLines []string
	gotDone := false

	dispatch := func() {
		if len(dataLines) == 0 {
			eventName = ""
			return
		}
		if eventName == "" {
			eventName = "message"
		}
		payload := []byte(strings.Join(dataLines, "\n"))
		switch eventName {
		case "case_done":
			var evt protocol.BenchCaseDoneEvent
			if json.Unmarshal(payload, &evt) == nil {
				evt.Case.RunID = runID
				_ = s.Store.UpsertBenchCase(evt.Case)
			}
			streamHub.publish(eventName, payload)
		case "done":
			var evt protocol.BenchDoneEvent
			if json.Unmarshal(payload, &evt) == nil {
				s.persistDoneState(runID, evt, streamHub)
			} else {
				streamHub.publish(eventName, payload)
			}
			gotDone = true
		default:
			streamHub.publish(eventName, payload)
		}
		eventName = ""
		dataLines = nil
	}

	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		if line == "" {
			dispatch()
			if gotDone {
				return true
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		if strings.HasPrefix(line, "event:") {
			eventName = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		} else if strings.HasPrefix(line, "data:") {
			dataLines = append(dataLines, strings.TrimSpace(strings.TrimPrefix(line, "data:")))
		}
	}
	dispatch()
	return gotDone
}

func (s *Service) persistDoneState(runID string, evt protocol.BenchDoneEvent, streamHub *benchStreamHub) {
	hwSumJSON := "{}"
	if evt.HardwareSummary != nil {
		if b, err := json.Marshal(evt.HardwareSummary); err == nil {
			hwSumJSON = string(b)
		}
	}
	hwSamplesJSON := "[]"
	if len(evt.HardwareSamples) > 0 {
		if b, err := json.Marshal(evt.HardwareSamples); err == nil {
			hwSamplesJSON = string(b)
		}
	}
	_ = s.Store.CompleteBenchRun(
		runID,
		evt.Status,
		evt.ErrorMsg,
		evt.ReportMD,
		hwSumJSON,
		hwSamplesJSON,
		evt.Cases,
		evt.FinishedAt,
	)

	if updated, err := s.Store.GetBenchRun(runID); err == nil {
		evt.Run = updated
		if b, merr := json.Marshal(evt); merr == nil {
			streamHub.publish("done", b)
			return
		}
	}
	if b, merr := json.Marshal(evt); merr == nil {
		streamHub.publish("done", b)
	}
}

func (s *Service) finalizeWatchFailure(runID string, streamHub *benchStreamHub, errMsg string) {
	now := time.Now().UTC()
	existing, gerr := s.Store.GetBenchRun(runID)
	var cases []protocol.BenchCaseResult
	if gerr == nil && existing != nil {
		cases = existing.Cases
	}
	if cases == nil {
		cases = []protocol.BenchCaseResult{}
	}
	_ = s.Store.CompleteBenchRun(runID, "failed", errMsg, "", "{}", "[]", cases, &now)
	updated, _ := s.Store.GetBenchRun(runID)
	doneEvt := protocol.BenchDoneEvent{
		RunID:      runID,
		Status:     "failed",
		ErrorMsg:   errMsg,
		Cases:      cases,
		FinishedAt: &now,
		Run:        updated,
	}
	b, _ := json.Marshal(doneEvt)
	streamHub.publish("done", b)
}

func (s *Service) CancelBenchmark(ctx context.Context, runID string, operator *store.User, ipAddr string) error {
	run, err := s.Store.GetBenchRun(runID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return &HTTPStatusError{StatusCode: http.StatusNotFound, Message: "benchmark run not found"}
		}
		return &HTTPStatusError{StatusCode: http.StatusInternalServerError, Message: err.Error()}
	}
	if run.Status != "running" && run.Status != "pending" {
		return &HTTPStatusError{StatusCode: http.StatusConflict, Message: fmt.Sprintf("benchmark run %s already %s", runID, run.Status)}
	}
	agentPath := fmt.Sprintf("/agent/v1/bench/runs/%s/cancel", url.PathEscape(runID))
	if err := s.ProxyJSONWithStatus(ctx, run.NodeID, http.MethodPost, agentPath, nil, nil); err != nil {
		return err
	}
	_ = s.Store.WriteAuditLog(store.AuditLog{
		OperatorID:   operator.ID,
		OperatorName: operator.Username,
		Action:       "bench.cancel",
		TargetType:   "bench",
		TargetID:     runID,
		DetailJSON:   fmt.Sprintf(`{"node_id":%q}`, run.NodeID),
		IPAddr:       ipAddr,
	})
	return nil
}

func (s *Service) StreamBenchmark(ctx context.Context, runID string, w http.ResponseWriter) error {
	run, err := s.Store.GetBenchRun(runID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return &HTTPStatusError{StatusCode: http.StatusNotFound, Message: "benchmark run not found"}
		}
		return &HTTPStatusError{StatusCode: http.StatusInternalServerError, Message: err.Error()}
	}

	s.benchMu.Lock()
	streamHub := s.benchHubs[runID]
	s.benchMu.Unlock()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)

	if streamHub == nil {
		doneEvt := protocol.BenchDoneEvent{
			RunID:           run.ID,
			Status:          run.Status,
			ErrorMsg:        run.ErrorMsg,
			ReportMD:        run.ReportMD,
			HardwareSummary: run.HardwareSummary,
			HardwareSamples: run.HardwareSamples,
			Cases:           run.Cases,
			FinishedAt:      run.FinishedAt,
			Run:             run,
		}
		b, _ := json.Marshal(doneEvt)
		_, _ = fmt.Fprintf(w, "event: done\ndata: %s\n\n", b)
		if flusher != nil {
			flusher.Flush()
		}
		return nil
	}

	replay, ch, done, unsub := streamHub.subscribe()
	defer unsub()

	for _, f := range replay {
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", f.Event, f.Data); err != nil {
			return err
		}
	}
	if flusher != nil {
		flusher.Flush()
	}
	if done {
		return nil
	}

	keepalive := time.NewTicker(20 * time.Second)
	defer keepalive.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-keepalive.C:
			if _, err := fmt.Fprint(w, ": keepalive\n\n"); err != nil {
				return err
			}
			if flusher != nil {
				flusher.Flush()
			}
		case f := <-ch:
			if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", f.Event, f.Data); err != nil {
				return err
			}
			if flusher != nil {
				flusher.Flush()
			}
			if f.Event == "done" {
				return nil
			}
		}
	}
}

func (s *Service) ListBenchmarks(filter store.BenchRunFilter) ([]protocol.BenchRunDetail, error) {
	return s.Store.ListBenchRuns(filter)
}

func (s *Service) GetBenchmark(runID string) (*protocol.BenchRunDetail, error) {
	run, err := s.Store.GetBenchRun(runID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, &HTTPStatusError{StatusCode: http.StatusNotFound, Message: "benchmark run not found"}
		}
		return nil, &HTTPStatusError{StatusCode: http.StatusInternalServerError, Message: err.Error()}
	}
	return run, nil
}

func (s *Service) CompareBenchmarks(ids []string) (protocol.BenchCompareResponse, error) {
	if len(ids) == 0 || len(ids) > 6 {
		return protocol.BenchCompareResponse{}, &HTTPStatusError{StatusCode: http.StatusBadRequest, Message: "provide 1 to 6 benchmark run ids"}
	}
	runs, err := s.Store.GetBenchRunsByIDs(ids)
	if err != nil {
		return protocol.BenchCompareResponse{}, &HTTPStatusError{StatusCode: http.StatusInternalServerError, Message: err.Error()}
	}
	return protocol.BenchCompareResponse{Runs: runs}, nil
}

func generateBenchRunID(appID, instID string) string {
	b := make([]byte, 2)
	_, _ = rand.Read(b)
	ts := time.Now().Format("20060102-150405")
	return fmt.Sprintf("%s-%s-%s-%s", ts, appID, instID, hex.EncodeToString(b))
}
