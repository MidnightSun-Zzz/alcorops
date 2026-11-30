package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/alcorops/alcorops/internal/server/service"
	"github.com/alcorops/alcorops/internal/server/store"
	"github.com/alcorops/alcorops/internal/shared/protocol"
)

func writeServiceErr(w http.ResponseWriter, fallbackStatus int, err error) {
	var httpErr *service.HTTPStatusError
	if errors.As(err, &httpErr) && httpErr.StatusCode >= 400 {
		writeErr(w, httpErr.StatusCode, httpErr.Message)
		return
	}
	writeErr(w, fallbackStatus, err.Error())
}

func (s *Server) handleBenchPresets(w http.ResponseWriter, r *http.Request) {
	nodeID := chi.URLParam(r, "nodeID")
	if nodeID == "" {
		nodeID = r.URL.Query().Get("node")
	}
	out, err := s.Svc.GetBenchPresets(r.Context(), nodeID)
	if err != nil {
		writeServiceErr(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleListBenchmarks(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	runs, err := s.Svc.ListBenchmarks(store.BenchRunFilter{
		NodeID: strings.TrimSpace(q.Get("node")),
		AppID:  strings.TrimSpace(q.Get("app")),
		Status: strings.TrimSpace(q.Get("status")),
		Limit:  limit,
	})
	if err != nil {
		writeServiceErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, runs)
}

func (s *Server) handleStartBenchmark(w http.ResponseWriter, r *http.Request) {
	var req protocol.StartBenchRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json payload")
		return
	}
	detail, err := s.Svc.StartBenchmark(r.Context(), req, UserFromContext(r.Context()), clientIP(r))
	if err != nil {
		writeServiceErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusCreated, detail)
}

func (s *Server) handleGetBenchmark(w http.ResponseWriter, r *http.Request) {
	detail, err := s.Svc.GetBenchmark(chi.URLParam(r, "runID"))
	if err != nil {
		writeServiceErr(w, http.StatusNotFound, err)
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (s *Server) handleStreamBenchmark(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Accel-Buffering", "no")
	if err := s.Svc.StreamBenchmark(r.Context(), chi.URLParam(r, "runID"), w); err != nil {
		writeServiceErr(w, http.StatusNotFound, err)
	}
}

func (s *Server) handleCancelBenchmark(w http.ResponseWriter, r *http.Request) {
	if err := s.Svc.CancelBenchmark(r.Context(), chi.URLParam(r, "runID"), UserFromContext(r.Context()), clientIP(r)); err != nil {
		writeServiceErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleCompareBenchmarks(w http.ResponseWriter, r *http.Request) {
	rawIDs := strings.TrimSpace(r.URL.Query().Get("ids"))
	if rawIDs == "" {
		writeErr(w, http.StatusBadRequest, "ids query parameter is required")
		return
	}
	var ids []string
	seen := make(map[string]bool)
	for _, part := range strings.Split(rawIDs, ",") {
		p := strings.TrimSpace(part)
		if p != "" && !seen[p] {
			seen[p] = true
			ids = append(ids, p)
		}
	}
	res, err := s.Svc.CompareBenchmarks(ids)
	if err != nil {
		writeServiceErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleDownloadBenchReport(w http.ResponseWriter, r *http.Request) {
	detail, err := s.Svc.GetBenchmark(chi.URLParam(r, "runID"))
	if err != nil {
		writeServiceErr(w, http.StatusNotFound, err)
		return
	}
	content := detail.ReportMD
	if strings.TrimSpace(content) == "" {
		content = fmt.Sprintf("# EvalScope Benchmark Report: %s\n\n- Status: `%s`\n- Model: `%s`\n", detail.ID, detail.Status, detail.ModelName)
	}
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="bench-%s.md"`, detail.ID))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(content))
}
