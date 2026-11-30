package api

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/alcorops/alcorops/internal/server/hub"
	"github.com/alcorops/alcorops/internal/server/service"
	"github.com/alcorops/alcorops/internal/server/store"
	"github.com/alcorops/alcorops/internal/shared/protocol"
	"github.com/alcorops/alcorops/internal/shared/tunnel"
)

func stubProbeNode(context.Context, service.NodeConnection) (service.NodeConnectionResult, error) {
	return service.NodeConnectionResult{HostKey: "SHA256:test"}, nil
}

func TestEndToEndAuthTunnelTemplatesAndSkillZip(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "e2e.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	if _, err := st.EnsureAdminUser("admin", "admin-pass-123"); err != nil {
		t.Fatal(err)
	}

	h := hub.New()
	svc := service.New(st, h)
	svc.ProbeNode = stubProbeNode
	auth := NewAuthManager("test-jwt-secret", time.Hour, st)
	ts := httptest.NewServer(NewRouter(svc, auth))
	defer ts.Close()

	// 1. Login as admin
	loginResp, err := http.Post(ts.URL+"/api/v1/auth/login", "application/json", strings.NewReader(`{"username":"admin","password":"admin-pass-123"}`))
	if err != nil || loginResp.StatusCode != http.StatusOK {
		t.Fatalf("login failed: resp=%v err=%v", loginResp, err)
	}
	var loginDoc struct {
		Token string `json:"token"`
	}
	_ = json.NewDecoder(loginResp.Body).Decode(&loginDoc)
	_ = loginResp.Body.Close()
	if loginDoc.Token == "" {
		t.Fatal("missing jwt token")
	}

	authReq := func(method, path, body string) *http.Response {
		req, _ := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+loginDoc.Token)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		return resp
	}

	// 2. Register node "scgpu"
	createNodeResp := authReq(http.MethodPost, "/api/v1/nodes", `{"id":"scgpu","display_name":"SCGPU","ssh_host":"gpu-node-01.internal"}`)
	if createNodeResp.StatusCode != http.StatusCreated {
		t.Fatalf("create node status=%d", createNodeResp.StatusCode)
	}
	var nodeDoc struct {
		AgentToken string `json:"agent_token"`
	}
	_ = json.NewDecoder(createNodeResp.Body).Decode(&nodeDoc)
	_ = createNodeResp.Body.Close()

	// 3. Connect simulated agent over WS + Yamux
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/api/v1/agent/connect"
	hdr := http.Header{}
	hdr.Set("Authorization", "Bearer "+nodeDoc.AgentToken)
	hdr.Set("X-Node-ID", "scgpu")
	wsConn, _, err := websocket.DefaultDialer.Dial(wsURL, hdr)
	if err != nil {
		t.Fatalf("agent dial failed: %v", err)
	}
	agentSess, err := tunnel.NewServerSession(wsConn)
	if err != nil {
		t.Fatal(err)
	}
	defer agentSess.Close()

	agentMux := http.NewServeMux()
	agentMux.HandleFunc("/agent/v1/hardware", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(protocol.HardwareSnapshot{
			Accelerator: "dcu",
			Cards:       []protocol.CardMetrics{{Index: 0, VRAMTotalMiB: 65520, VRAMUsedMiB: 32760, VRAMPct: 50}},
		})
	})
	go func() { _ = http.Serve(agentSess, agentMux) }()

	// Send heartbeat from agent
	hbBody, _ := json.Marshal(protocol.HeartbeatPayload{
		NodeID:       "scgpu",
		AgentVersion: "0.1.0-test",
		Hardware: protocol.HardwareSnapshot{
			Accelerator: "dcu",
			Cards:       []protocol.CardMetrics{{Index: 0, VRAMTotalMiB: 65520}},
		},
		Apps: []protocol.AppSummary{{ID: "bge-m3", Name: "BGE-M3", Category: "embedding"}},
	})
	agentCli := tunnel.NewHTTPClient(agentSess, 5*time.Second)
	hbResp, err := agentCli.Post("http://control-plane/internal/heartbeat", "application/json", bytes.NewReader(hbBody))
	if err != nil || hbResp.StatusCode != http.StatusOK {
		t.Fatalf("heartbeat failed: resp=%v err=%v", hbResp, err)
	}
	_ = hbResp.Body.Close()

	// 4. Query /api/v1/apps & /api/v1/nodes/scgpu/hardware
	appsResp := authReq(http.MethodGet, "/api/v1/apps?node=scgpu", "")
	var apps []protocol.AppSummary
	_ = json.NewDecoder(appsResp.Body).Decode(&apps)
	_ = appsResp.Body.Close()
	if len(apps) != 1 || apps[0].ID != "bge-m3" {
		t.Fatalf("unexpected apps: %+v", apps)
	}

	hwResp := authReq(http.MethodGet, "/api/v1/nodes/scgpu/hardware", "")
	var hw protocol.HardwareSnapshot
	_ = json.NewDecoder(hwResp.Body).Decode(&hw)
	_ = hwResp.Body.Close()
	if hw.Accelerator != "dcu" || len(hw.Cards) != 1 {
		t.Fatalf("unexpected hardware: %+v", hw)
	}

	// 5. Verify embedded templates (5 templates) and skill zip
	tplResp := authReq(http.MethodGet, "/api/v1/templates", "")
	var tpls []protocol.TemplateInfo
	_ = json.NewDecoder(tplResp.Body).Decode(&tpls)
	_ = tplResp.Body.Close()
	if len(tpls) != 5 {
		t.Fatalf("expected 5 embedded templates, got %d", len(tpls))
	}

	zipResp, err := http.Get(ts.URL + "/api/v1/skills/alcorops-model-deploy.zip")
	if err != nil || zipResp.StatusCode != http.StatusOK {
		t.Fatalf("skill zip download failed: resp=%v err=%v", zipResp, err)
	}
	var zipBuf bytes.Buffer
	_, _ = zipBuf.ReadFrom(zipResp.Body)
	_ = zipResp.Body.Close()
	zr, err := zip.NewReader(bytes.NewReader(zipBuf.Bytes()), int64(zipBuf.Len()))
	if err != nil {
		t.Fatalf("invalid skill zip: %v", err)
	}
	foundSkillMD, foundTemplate := false, false
	for _, f := range zr.File {
		if f.Name == "alcorops-model-deploy/SKILL.md" {
			foundSkillMD = true
		}
		if f.Name == "alcorops-model-deploy/templates/vllm-dcu/compose.yaml" {
			foundTemplate = true
		}
	}
	if !foundSkillMD || !foundTemplate {
		t.Fatalf("skill zip missing expected files (SKILL.md=%v template=%v)", foundSkillMD, foundTemplate)
	}
}

func TestSPAFallbackAndAPI404(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "spa.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.EnsureAdminUser("admin", "admin-pass-123"); err != nil {
		t.Fatal(err)
	}

	h := hub.New()
	svc := service.New(st, h)
	svc.ProbeNode = stubProbeNode
	auth := NewAuthManager("test-jwt-secret", time.Hour, st)
	ts := httptest.NewServer(NewRouter(svc, auth))
	defer ts.Close()

	// SPA routes return 200 HTML
	for _, p := range []string{"/", "/login", "/admin/users"} {
		resp, err := http.Get(ts.URL + p)
		if err != nil {
			t.Fatalf("GET %s: %v", p, err)
		}
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status=%d, want 200", p, resp.StatusCode)
		}
		if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "text/html") {
			t.Fatalf("GET %s content-type=%q, want text/html", p, ct)
		}
		if !strings.Contains(strings.ToLower(buf.String()), "<html") {
			t.Fatalf("GET %s body does not look like HTML", p)
		}
	}

	// Unmatched /api/* returns 404 JSON
	resp, err := http.Get(ts.URL + "/api/nonexistent")
	if err != nil {
		t.Fatal(err)
	}
	var errDoc map[string]string
	_ = json.NewDecoder(resp.Body).Decode(&errDoc)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound || errDoc["error"] != "not found" {
		t.Fatalf("GET /api/nonexistent status=%d body=%v", resp.StatusCode, errDoc)
	}

	// Authenticated unmatched /api/v1/* returns 404 JSON
	loginResp, err := http.Post(ts.URL+"/api/v1/auth/login", "application/json", strings.NewReader(`{"username":"admin","password":"admin-pass-123"}`))
	if err != nil {
		t.Fatal(err)
	}
	var loginDoc struct {
		Token string `json:"token"`
	}
	_ = json.NewDecoder(loginResp.Body).Decode(&loginDoc)
	_ = loginResp.Body.Close()

	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/nonexistent", nil)
	req.Header.Set("Authorization", "Bearer "+loginDoc.Token)
	v1Resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var v1Err map[string]string
	_ = json.NewDecoder(v1Resp.Body).Decode(&v1Err)
	_ = v1Resp.Body.Close()
	if v1Resp.StatusCode != http.StatusNotFound || v1Err["error"] != "not found" {
		t.Fatalf("GET /api/v1/nonexistent status=%d body=%v", v1Resp.StatusCode, v1Err)
	}

	// /healthz returns 200 JSON
	hzResp, err := http.Get(ts.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	_ = hzResp.Body.Close()
	if hzResp.StatusCode != http.StatusOK || !strings.Contains(hzResp.Header.Get("Content-Type"), "application/json") {
		t.Fatalf("GET /healthz status=%d ct=%q", hzResp.StatusCode, hzResp.Header.Get("Content-Type"))
	}
}

func TestPhase3SettingsBootstrapAndDeployRoutes(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "phase3.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	if _, err := st.EnsureAdminUser("admin", "admin-pass-123"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateUser("op1", "op-pass-123", "operator"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateUser("view1", "view-pass-123", "viewer"); err != nil {
		t.Fatal(err)
	}

	h := hub.New()
	svc := service.New(st, h)
	svc.ProbeNode = stubProbeNode
	auth := NewAuthManager("test-jwt-secret", time.Hour, st)
	ts := httptest.NewServer(NewRouter(svc, auth))
	defer ts.Close()

	loginAs := func(user, pass string) string {
		resp, err := http.Post(ts.URL+"/api/v1/auth/login", "application/json",
			strings.NewReader(`{"username":"`+user+`","password":"`+pass+`"}`))
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("login %s failed: resp=%v err=%v", user, resp, err)
		}
		var doc struct {
			Token string `json:"token"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&doc)
		_ = resp.Body.Close()
		return doc.Token
	}

	adminTok := loginAs("admin", "admin-pass-123")
	opTok := loginAs("op1", "op-pass-123")
	viewTok := loginAs("view1", "view-pass-123")

	doReq := func(tok, method, path, body string) *http.Response {
		req, _ := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+tok)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		return resp
	}

	// Register node and attach mock agent
	cnResp := doReq(adminTok, http.MethodPost, "/api/v1/nodes", `{"id":"scgpu","ssh_host":"127.0.0.1"}`)
	var nodeDoc struct {
		AgentToken string `json:"agent_token"`
	}
	_ = json.NewDecoder(cnResp.Body).Decode(&nodeDoc)
	_ = cnResp.Body.Close()

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/api/v1/agent/connect"
	hdr := http.Header{}
	hdr.Set("Authorization", "Bearer "+nodeDoc.AgentToken)
	hdr.Set("X-Node-ID", "scgpu")
	wsConn, _, err := websocket.DefaultDialer.Dial(wsURL, hdr)
	if err != nil {
		t.Fatalf("agent dial failed: %v", err)
	}
	agentSess, err := tunnel.NewServerSession(wsConn)
	if err != nil {
		t.Fatal(err)
	}
	defer agentSess.Close()

	agentMux := http.NewServeMux()
	agentMux.HandleFunc("/agent/v1/apps/bge-m3/settings", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPatch {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		_ = json.NewEncoder(w).Encode(protocol.UpdateAppSettingsResponse{
			OK:            true,
			AppID:         "bge-m3",
			MultiInstance: true,
			Name:          "BGE-M3",
			Message:       "updated",
		})
	})
	agentMux.HandleFunc("/agent/v1/apps", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(protocol.ActionResponse{OK: true, Message: "deployed"})
	})
	go func() { _ = http.Serve(agentSess, agentMux) }()

	// Wait briefly until hub marks node online
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !h.IsOnline("scgpu") {
		time.Sleep(20 * time.Millisecond)
	}

	// Send initial heartbeat so Hub snapshot exists with multi_instance=false
	hbBody, _ := json.Marshal(protocol.HeartbeatPayload{
		NodeID:       "scgpu",
		AgentVersion: "0.1.0-test",
		Apps:         []protocol.AppSummary{{ID: "bge-m3", Name: "BGE-M3", MultiInstance: false}},
	})
	agentCli := tunnel.NewHTTPClient(agentSess, 5*time.Second)
	hbResp, err := agentCli.Post("http://control-plane/internal/heartbeat", "application/json", bytes.NewReader(hbBody))
	if err != nil || hbResp.StatusCode != http.StatusOK {
		t.Fatalf("heartbeat failed: resp=%v err=%v", hbResp, err)
	}
	_ = hbResp.Body.Close()

	// 1. Viewer cannot PATCH settings -> 403
	vSetResp := doReq(viewTok, http.MethodPatch, "/api/v1/nodes/scgpu/apps/bge-m3/settings", `{"multi_instance":true}`)
	_ = vSetResp.Body.Close()
	if vSetResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected viewer PATCH settings 403, got %d", vSetResp.StatusCode)
	}

	// 2. Operator can PATCH settings -> 200 and overview reflects multi_instance=true immediately
	oSetResp := doReq(opTok, http.MethodPatch, "/api/v1/nodes/scgpu/apps/bge-m3/settings", `{"multi_instance":true}`)
	var setOut protocol.UpdateAppSettingsResponse
	_ = json.NewDecoder(oSetResp.Body).Decode(&setOut)
	_ = oSetResp.Body.Close()
	if oSetResp.StatusCode != http.StatusOK || !setOut.MultiInstance {
		t.Fatalf("expected operator PATCH settings 200, got %d (%+v)", oSetResp.StatusCode, setOut)
	}
	ovResp := doReq(opTok, http.MethodGet, "/api/v1/overview", "")
	var ovDoc service.ClusterOverview
	_ = json.NewDecoder(ovResp.Body).Decode(&ovDoc)
	_ = ovResp.Body.Close()
	if len(ovDoc.Nodes) != 1 || len(ovDoc.Nodes[0].Apps) != 1 || !ovDoc.Nodes[0].Apps[0].MultiInstance {
		t.Fatalf("expected overview to reflect multi_instance=true immediately without next heartbeat, got %+v", ovDoc)
	}

	// 3. Operator cannot POST bootstrap -> 403
	oBootResp := doReq(opTok, http.MethodPost, "/api/v1/nodes/scgpu/bootstrap", `{"operation":"install"}`)
	_ = oBootResp.Body.Close()
	if oBootResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected operator POST bootstrap 403, got %d", oBootResp.StatusCode)
	}

	// 4. Admin bootstrap no longer accepts per-request SSH credentials
	legacyResp := doReq(adminTok, http.MethodPost, "/api/v1/nodes/scgpu/bootstrap",
		`{"operation":"install","auth_method":"password","password":"x"}`)
	legacyBody, _ := io.ReadAll(legacyResp.Body)
	_ = legacyResp.Body.Close()
	if legacyResp.StatusCode != http.StatusBadRequest || !strings.Contains(string(legacyBody), "invalid bootstrap request") {
		t.Fatalf("bootstrap accepted per-request SSH credentials: %d %s", legacyResp.StatusCode, legacyBody)
	}

	badOpResp := doReq(adminTok, http.MethodPost, "/api/v1/nodes/scgpu/bootstrap", `{"operation":"upgrade"}`)
	_ = badOpResp.Body.Close()
	if badOpResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected unknown bootstrap operation 400, got %d", badOpResp.StatusCode)
	}

	installedResp := doReq(adminTok, http.MethodPost, "/api/v1/nodes/scgpu/bootstrap",
		`{"operation":"install","server_ws_url":"ws://127.0.0.1:8080/api/v1/agent/connect"}`)
	_ = installedResp.Body.Close()
	if installedResp.StatusCode != http.StatusConflict {
		t.Fatalf("expected install on online node 409, got %d", installedResp.StatusCode)
	}

	tokenResp := doReq(adminTok, http.MethodPost, "/api/v1/nodes/scgpu/agent-token", "")
	_ = tokenResp.Body.Close()
	if tokenResp.StatusCode != http.StatusConflict {
		t.Fatalf("expected agent-token on installed node 409, got %d", tokenResp.StatusCode)
	}

	// 5. Operator POST deploy -> 201 + audit log
	depResp := doReq(opTok, http.MethodPost, "/api/v1/nodes/scgpu/apps", `{"app_id":"demo-llm","app_name":"Demo","template_id":"vllm-dcu","service_yaml":"id: demo-llm","compose_yaml":"services: {}","env":{"SVC_PORT":"8000"}}`)
	_ = depResp.Body.Close()
	if depResp.StatusCode != http.StatusCreated {
		t.Fatalf("expected operator deploy 201, got %d", depResp.StatusCode)
	}

	logs, err := st.ListAuditLogs(20)
	if err != nil {
		t.Fatal(err)
	}
	foundSettings, foundDeploy := false, false
	for _, l := range logs {
		if l.Action == "app.settings.update" && l.TargetID == "scgpu/bge-m3" {
			foundSettings = true
		}
		if l.Action == "app.deploy" && l.TargetID == "scgpu/demo-llm" {
			foundDeploy = true
		}
	}
	if !foundSettings || !foundDeploy {
		t.Fatalf("missing expected audit logs (settings=%v deploy=%v)", foundSettings, foundDeploy)
	}
}

func TestPhase4BenchmarksRBACStreamCompareAndDesensitization(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "phase4.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	if _, err := st.EnsureAdminUser("admin", "admin-pass-123"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateUser("op1", "op-pass-123", "operator"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateUser("view1", "view-pass-123", "viewer"); err != nil {
		t.Fatal(err)
	}

	h := hub.New()
	svc := service.New(st, h)
	svc.ProbeNode = stubProbeNode
	auth := NewAuthManager("test-jwt-secret", time.Hour, st)
	ts := httptest.NewServer(NewRouter(svc, auth))
	defer ts.Close()

	loginAs := func(user, pass string) string {
		resp, err := http.Post(ts.URL+"/api/v1/auth/login", "application/json",
			strings.NewReader(`{"username":"`+user+`","password":"`+pass+`"}`))
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("login %s failed: resp=%v err=%v", user, resp, err)
		}
		var doc struct {
			Token string `json:"token"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&doc)
		_ = resp.Body.Close()
		return doc.Token
	}

	adminTok := loginAs("admin", "admin-pass-123")
	opTok := loginAs("op1", "op-pass-123")
	viewTok := loginAs("view1", "view-pass-123")

	doReq := func(tok, method, path, body string) *http.Response {
		req, _ := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+tok)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		return resp
	}

	cnResp := doReq(adminTok, http.MethodPost, "/api/v1/nodes", `{"id":"scgpu","ssh_host":"127.0.0.1"}`)
	var nodeDoc struct {
		AgentToken string `json:"agent_token"`
	}
	_ = json.NewDecoder(cnResp.Body).Decode(&nodeDoc)
	_ = cnResp.Body.Close()

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/api/v1/agent/connect"
	hdr := http.Header{}
	hdr.Set("Authorization", "Bearer "+nodeDoc.AgentToken)
	hdr.Set("X-Node-ID", "scgpu")
	wsConn, _, err := websocket.DefaultDialer.Dial(wsURL, hdr)
	if err != nil {
		t.Fatalf("agent dial failed: %v", err)
	}
	agentSess, err := tunnel.NewServerSession(wsConn)
	if err != nil {
		t.Fatal(err)
	}
	defer agentSess.Close()

	var busyFlag atomic.Bool
	var cancelledRun atomic.Bool
	agentMux := http.NewServeMux()
	agentMux.HandleFunc("/agent/v1/bench/presets", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(protocol.BenchPresetsResponse{
			Available:     true,
			Engine:        "evalscope",
			EngineVersion: "1.14.1",
			BaseImage:     "local/evalscope:test",
			ImageReady:    true,
			Presets: []protocol.BenchPreset{{
				ID:          "smoke",
				Name:        "smoke",
				Description: "Smoke test",
				Cases:       []protocol.BenchCaseSpec{{Parallel: 1, Number: 4, MinPromptLength: 64, MaxPromptLength: 64, MinTokens: 32, MaxTokens: 32}},
			}},
		})
	})
	agentMux.HandleFunc("/agent/v1/bench/runs", func(w http.ResponseWriter, r *http.Request) {
		if busyFlag.Load() {
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "another benchmark run is already active"})
			return
		}
		var req protocol.AgentBenchStartRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(protocol.AgentBenchStartResponse{
			RunID:      req.RunID,
			AppID:      req.AppID,
			InstanceID: req.InstanceID,
			ModelName:  "Qwen3.6-35B-A3B",
			Endpoint:   "http://127.0.0.1:8000/v1/chat/completions",
			AppVersion: "v1",
			Devices:    "0,1",
			TPSize:     2,
			Preset:     "smoke",
			RemoteDir:  "/data/ai/bench/runs/" + req.RunID,
			Cases:      []protocol.BenchCaseSpec{{Parallel: 1, Number: 4, MinPromptLength: 64, MaxPromptLength: 64, MinTokens: 32, MaxTokens: 32}},
			Status:     "running",
			StartedAt:  time.Now().UTC(),
		})
	})
	agentMux.HandleFunc("/agent/v1/bench/runs/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/cancel") {
			cancelledRun.Store(true)
			_ = json.NewEncoder(w).Encode(map[string]bool{"ok": true})
			return
		}
		if strings.HasSuffix(r.URL.Path, "/stream") {
			runID := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/agent/v1/bench/runs/"), "/stream")
			w.Header().Set("Content-Type", "text/event-stream")
			fl, _ := w.(http.Flusher)
			stB, _ := json.Marshal(protocol.BenchStatusEvent{RunID: runID, Status: "running", CurrentCase: "c1-p1-in64-out32", CaseIndex: 1, TotalCases: 1})
			_, _ = fmt.Fprintf(w, "event: status\ndata: %s\n\n", stB)
			logB, _ := json.Marshal(protocol.BenchLogEvent{RunID: runID, CaseName: "c1-p1-in64-out32", Stream: "stdout", Line: "benchmarking with ***", Ts: time.Now().UTC().Format(time.RFC3339)})
			_, _ = fmt.Fprintf(w, "event: log\ndata: %s\n\n", logB)
			hwB, _ := json.Marshal(protocol.BenchHardwareEvent{RunID: runID, Sample: protocol.BenchHardwareSample{Ts: 1000, Accelerator: "dcu", Cards: []protocol.BenchCardSample{{Index: 0, UtilPct: 80, PowerW: 250, VRAMPct: 90, VRAMUsedMiB: 60000}}}})
			_, _ = fmt.Fprintf(w, "event: hardware\ndata: %s\n\n", hwB)
			caseRes := protocol.BenchCaseResult{CaseName: "c1-p1-in64-out32", Parallel: 1, NumRequests: 4, InTokens: 64, OutTokens: 32, Success: 4, SuccessRate: 100, QPS: 2.5, OutTokS: 80, TotalTokS: 200, TTFTAvgS: 0.1, TTFTP50S: 0.095, TTFTP95S: 0.11, TTFTP99S: 0.12, TPOTAvgS: 0.01, TPOTP95S: 0.012, LatencyAvgS: 0.4, LatencyP95S: 0.45}
			caseB, _ := json.Marshal(protocol.BenchCaseDoneEvent{RunID: runID, Case: caseRes})
			_, _ = fmt.Fprintf(w, "event: case_done\ndata: %s\n\n", caseB)
			fin := time.Now().UTC()
			doneB, _ := json.Marshal(protocol.BenchDoneEvent{
				RunID: runID, Status: "succeeded", ReportMD: "# EvalScope Report\n\n| Case | Out Tok/s |\n| --- | ---: |\n| c1-p1-in64-out32 | 80.00 |\n",
				HardwareSummary: &protocol.BenchHardwareSummary{TargetDevices: []int{0, 1}, SampleCount: 1, PeakUtilPct: 80, PeakPowerW: 250},
				HardwareSamples: []protocol.BenchHardwareSample{{Ts: 1000, Accelerator: "dcu", Cards: []protocol.BenchCardSample{{Index: 0, UtilPct: 80}}}},
				Cases:           []protocol.BenchCaseResult{caseRes},
				FinishedAt:      &fin,
			})
			_, _ = fmt.Fprintf(w, "event: done\ndata: %s\n\n", doneB)
			if fl != nil {
				fl.Flush()
			}
			return
		}
		w.WriteHeader(http.StatusNotFound)
	})
	go func() { _ = http.Serve(agentSess, agentMux) }()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !h.IsOnline("scgpu") {
		time.Sleep(20 * time.Millisecond)
	}

	// 1. Viewer can GET presets, but cannot POST start -> 403
	vpResp := doReq(viewTok, http.MethodGet, "/api/v1/benchmarks/presets?node=scgpu", "")
	_ = vpResp.Body.Close()
	if vpResp.StatusCode != http.StatusOK {
		t.Fatalf("viewer GET presets expected 200, got %d", vpResp.StatusCode)
	}
	vStart := doReq(viewTok, http.MethodPost, "/api/v1/benchmarks", `{"node_id":"scgpu","app_id":"vllm-qwen","instance_id":"1","preset":"smoke"}`)
	_ = vStart.Body.Close()
	if vStart.StatusCode != http.StatusForbidden {
		t.Fatalf("viewer POST start expected 403, got %d", vStart.StatusCode)
	}

	// 2. Operator starts benchmark -> 201 and SSE stream emits done & persists DB
	oStart := doReq(opTok, http.MethodPost, "/api/v1/benchmarks", `{"node_id":"scgpu","app_id":"vllm-qwen","instance_id":"1","preset":"smoke"}`)
	var created protocol.BenchRunDetail
	_ = json.NewDecoder(oStart.Body).Decode(&created)
	_ = oStart.Body.Close()
	if oStart.StatusCode != http.StatusCreated || created.ID == "" {
		t.Fatalf("operator POST start failed: status=%d run=%+v", oStart.StatusCode, created)
	}

	queryTokResp, err := http.Get(ts.URL + "/api/v1/benchmarks/" + created.ID + "/stream?token=" + viewTok)
	if err != nil {
		t.Fatal(err)
	}
	_ = queryTokResp.Body.Close()
	if queryTokResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("query-string token must be rejected, got %d", queryTokResp.StatusCode)
	}
	sseResp := doReq(viewTok, http.MethodGet, "/api/v1/benchmarks/"+created.ID+"/stream", "")
	sseBytes, _ := io.ReadAll(sseResp.Body)
	_ = sseResp.Body.Close()
	if !strings.Contains(string(sseBytes), "event: done") {
		t.Fatalf("expected SSE stream to contain done event, got: %s", string(sseBytes))
	}

	// Wait briefly for DB commit from watchBenchRun
	var fetched protocol.BenchRunDetail
	for i := 0; i < 20; i++ {
		gResp := doReq(viewTok, http.MethodGet, "/api/v1/benchmarks/"+created.ID, "")
		_ = json.NewDecoder(gResp.Body).Decode(&fetched)
		_ = gResp.Body.Close()
		if fetched.Status == "succeeded" {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if fetched.Status != "succeeded" || len(fetched.Cases) != 1 || fetched.Cases[0].OutTokS != 80 {
		t.Fatalf("unexpected persisted benchmark detail: %+v", fetched)
	}

	// 3. Viewer can compare & download report.md
	cmpResp := doReq(viewTok, http.MethodGet, "/api/v1/benchmarks/compare?ids="+created.ID, "")
	var cmp protocol.BenchCompareResponse
	_ = json.NewDecoder(cmpResp.Body).Decode(&cmp)
	_ = cmpResp.Body.Close()
	if cmpResp.StatusCode != http.StatusOK || len(cmp.Runs) != 1 {
		t.Fatalf("compare failed: status=%d cmp=%+v", cmpResp.StatusCode, cmp)
	}

	mdResp := doReq(viewTok, http.MethodGet, "/api/v1/benchmarks/"+created.ID+"/report.md", "")
	mdBytes, _ := io.ReadAll(mdResp.Body)
	_ = mdResp.Body.Close()
	if mdResp.StatusCode != http.StatusOK || !strings.Contains(string(mdBytes), "EvalScope Report") {
		t.Fatalf("report.md failed: status=%d body=%s", mdResp.StatusCode, string(mdBytes))
	}

	// 4. Busy conflict 409 propagation
	busyFlag.Store(true)
	busyResp := doReq(opTok, http.MethodPost, "/api/v1/benchmarks", `{"node_id":"scgpu","app_id":"vllm-qwen","instance_id":"1","preset":"smoke"}`)
	_ = busyResp.Body.Close()
	if busyResp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 Conflict when node busy, got %d", busyResp.StatusCode)
	}

	// 5. Cancel RBAC: viewer 403, operator 200 on running run
	if err := st.CreateBenchRun(store.BenchRun{
		ID: "run-cancel-test", NodeID: "scgpu", AppID: "vllm-qwen", InstanceID: "1", ModelName: "Qwen", Status: "running",
	}); err != nil {
		t.Fatal(err)
	}
	vcResp := doReq(viewTok, http.MethodPost, "/api/v1/benchmarks/run-cancel-test/cancel", "")
	_ = vcResp.Body.Close()
	if vcResp.StatusCode != http.StatusForbidden {
		t.Fatalf("viewer cancel expected 403, got %d", vcResp.StatusCode)
	}
	ocResp := doReq(opTok, http.MethodPost, "/api/v1/benchmarks/run-cancel-test/cancel", "")
	_ = ocResp.Body.Close()
	if ocResp.StatusCode != http.StatusOK || !cancelledRun.Load() {
		t.Fatalf("operator cancel failed: status=%d cancelled=%v", ocResp.StatusCode, cancelledRun.Load())
	}

	// 6. Audit logs recorded bench.start & bench.cancel
	logs, _ := st.ListAuditLogs(20)
	var hasStart, hasCancel bool
	for _, l := range logs {
		if l.Action == "bench.start" && l.TargetID == created.ID {
			hasStart = true
		}
		if l.Action == "bench.cancel" && l.TargetID == "run-cancel-test" {
			hasCancel = true
		}
	}
	if !hasStart || !hasCancel {
		t.Fatalf("missing audit logs (start=%v cancel=%v)", hasStart, hasCancel)
	}
}

func TestNodeEditAndDeleteRequiresVerifiedUninstall(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "nodes.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.EnsureAdminUser("admin", "admin-pass-123"); err != nil {
		t.Fatal(err)
	}

	h := hub.New()
	svc := service.New(st, h)
	svc.ProbeNode = stubProbeNode
	auth := NewAuthManager("test-jwt-secret", time.Hour, st)
	ts := httptest.NewServer(NewRouter(svc, auth))
	defer ts.Close()

	loginResp, err := http.Post(ts.URL+"/api/v1/auth/login", "application/json",
		strings.NewReader(`{"username":"admin","password":"admin-pass-123"}`))
	if err != nil || loginResp.StatusCode != http.StatusOK {
		t.Fatalf("login failed: %v", err)
	}
	var loginDoc struct {
		Token string `json:"token"`
	}
	_ = json.NewDecoder(loginResp.Body).Decode(&loginDoc)
	_ = loginResp.Body.Close()

	doReq := func(method, path, body string) *http.Response {
		req, _ := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+loginDoc.Token)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		return resp
	}

	cnResp := doReq(http.MethodPost, "/api/v1/nodes", `{"id":"gpu-node-01","ssh_host":"10.0.0.10"}`)
	var nodeDoc struct {
		AgentToken string `json:"agent_token"`
	}
	_ = json.NewDecoder(cnResp.Body).Decode(&nodeDoc)
	_ = cnResp.Body.Close()

	// Connect agent so node is online
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/api/v1/agent/connect"
	hdr := http.Header{}
	hdr.Set("Authorization", "Bearer "+nodeDoc.AgentToken)
	hdr.Set("X-Node-ID", "gpu-node-01")
	wsConn, _, err := websocket.DefaultDialer.Dial(wsURL, hdr)
	if err != nil {
		t.Fatalf("agent dial failed: %v", err)
	}
	agentSess, err := tunnel.NewServerSession(wsConn)
	if err != nil {
		t.Fatal(err)
	}
	defer agentSess.Close()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !h.IsOnline("gpu-node-01") {
		time.Sleep(20 * time.Millisecond)
	}

	// 1. Edit all editable node metadata fields
	patchResp := doReq(http.MethodPatch, "/api/v1/nodes/gpu-node-01", `{
		"display_name":"Ascend Node 01",
		"ssh_host":"10.0.0.11",
		"ssh_port":2222,
		"ssh_user":"ops",
		"apps_root":"/opt/ai/apps",
		"models_root":"/opt/ai/models",
		"bench_root":"/opt/ai/bench"
	}`)
	var updated store.Node
	_ = json.NewDecoder(patchResp.Body).Decode(&updated)
	_ = patchResp.Body.Close()
	if patchResp.StatusCode != http.StatusOK || updated.DisplayName != "Ascend Node 01" ||
		updated.SSHHost != "10.0.0.11" || updated.SSHPort != 2222 || updated.SSHUser != "ops" ||
		updated.AppsRoot != "/opt/ai/apps" || updated.ModelsRoot != "/opt/ai/models" || updated.BenchRoot != "/opt/ai/bench" {
		t.Fatalf("unexpected updated node: status=%d node=%+v", patchResp.StatusCode, updated)
	}

	// 2. Delete without force while online -> 409 Conflict
	delNoForce := doReq(http.MethodDelete, "/api/v1/nodes/gpu-node-01", "")
	_ = delNoForce.Body.Close()
	if delNoForce.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 deleting online node without force, got %d", delNoForce.StatusCode)
	}

	delForce := doReq(http.MethodDelete, "/api/v1/nodes/gpu-node-01?force=true", "")
	_ = delForce.Body.Close()
	if delForce.StatusCode != http.StatusConflict || !h.IsOnline("gpu-node-01") {
		t.Fatalf("force must not bypass uninstall, got %d", delForce.StatusCode)
	}
	_ = agentSess.Close()
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && h.IsOnline("gpu-node-01") {
		time.Sleep(20 * time.Millisecond)
	}
	delOffline := doReq(http.MethodDelete, "/api/v1/nodes/gpu-node-01", "")
	_ = delOffline.Body.Close()
	if delOffline.StatusCode != http.StatusConflict {
		t.Fatalf("offline must not bypass uninstall, got %d", delOffline.StatusCode)
	}
	if err := st.SetAgentUninstalled("gpu-node-01", true); err != nil {
		t.Fatal(err)
	}
	deleted := doReq(http.MethodDelete, "/api/v1/nodes/gpu-node-01", "")
	_ = deleted.Body.Close()
	if deleted.StatusCode != http.StatusOK {
		t.Fatalf("expected verified uninstall to allow deletion, got %d", deleted.StatusCode)
	}
	if _, err := st.GetNode("gpu-node-01"); err == nil {
		t.Fatal("expected node removed from store")
	}
}

func TestMaintenanceModeReconnectAndGuards(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "maint.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.EnsureAdminUser("admin", "admin-pass-123"); err != nil {
		t.Fatal(err)
	}

	h := hub.New()
	svc := service.New(st, h)
	svc.ProbeNode = stubProbeNode
	auth := NewAuthManager("test-jwt-secret", time.Hour, st)
	ts := httptest.NewServer(NewRouter(svc, auth))
	defer ts.Close()

	loginResp, err := http.Post(ts.URL+"/api/v1/auth/login", "application/json",
		strings.NewReader(`{"username":"admin","password":"admin-pass-123"}`))
	if err != nil || loginResp.StatusCode != http.StatusOK {
		t.Fatalf("login failed: %v", err)
	}
	var loginDoc struct {
		Token string `json:"token"`
	}
	_ = json.NewDecoder(loginResp.Body).Decode(&loginDoc)
	_ = loginResp.Body.Close()

	doReq := func(method, path, body string) *http.Response {
		req, _ := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+loginDoc.Token)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		return resp
	}

	cnResp := doReq(http.MethodPost, "/api/v1/nodes", `{"id":"maint-node","ssh_host":"10.0.0.20"}`)
	var nodeDoc struct {
		AgentToken string `json:"agent_token"`
	}
	_ = json.NewDecoder(cnResp.Body).Decode(&nodeDoc)
	_ = cnResp.Body.Close()

	// Put node into maintenance mode before agent connects
	patchResp := doReq(http.MethodPatch, "/api/v1/nodes/maint-node", `{"status":"maintenance"}`)
	_ = patchResp.Body.Close()
	if patchResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 setting maintenance, got %d", patchResp.StatusCode)
	}

	// Connect agent over WebSocket/yamux
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/api/v1/agent/connect"
	hdr := http.Header{}
	hdr.Set("Authorization", "Bearer "+nodeDoc.AgentToken)
	hdr.Set("X-Node-ID", "maint-node")
	wsConn, _, err := websocket.DefaultDialer.Dial(wsURL, hdr)
	if err != nil {
		t.Fatalf("agent dial failed: %v", err)
	}
	agentSess, err := tunnel.NewServerSession(wsConn)
	if err != nil {
		t.Fatal(err)
	}
	defer agentSess.Close()

	agentMux := http.NewServeMux()
	agentMux.HandleFunc("/agent/v1/apps/demo/instances/1/stop", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(protocol.ActionResponse{OK: true, Message: "stopped"})
	})
	agentMux.HandleFunc("/agent/v1/apps/demo/instances/1/config", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(protocol.UpdateConfigResponse{OK: true, Applied: false, EnvMasked: map[string]string{"SVC_PORT": "8000"}})
	})
	agentMux.HandleFunc("/agent/v1/apps", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]protocol.AppSummary{})
	})
	go func() { _ = http.Serve(agentSess, agentMux) }()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !h.IsOnline("maint-node") {
		time.Sleep(20 * time.Millisecond)
	}
	if !h.IsOnline("maint-node") {
		t.Fatal("expected hub to report maint-node online")
	}

	// Node DB status must remain maintenance after reconnect
	n, err := st.GetNode("maint-node")
	if err != nil {
		t.Fatal(err)
	}
	if n.Status != "maintenance" {
		t.Fatalf("expected node status to remain maintenance after reconnect, got %q", n.Status)
	}

	// Mutating operations blocked with 409 Conflict
	blockedCalls := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPost, "/api/v1/nodes/maint-node/apps", `{"app_id":"demo"}`},
		{http.MethodPost, "/api/v1/nodes/maint-node/apps/demo/instances/1/start", `{}`},
		{http.MethodPatch, "/api/v1/nodes/maint-node/apps/demo/instances/1/config", `{"updates":{"SVC_PORT":"8001"},"apply":true}`},
		{http.MethodPost, "/api/v1/nodes/maint-node/apps/demo/instances", `{}`},
		{http.MethodPost, "/api/v1/nodes/maint-node/apps/demo/rollback", `{"revision":"snap-1"}`},
		{http.MethodPost, "/api/v1/benchmarks", `{"node_id":"maint-node","app_id":"demo","instance_id":"1"}`},
	}
	for _, tc := range blockedCalls {
		resp := doReq(tc.method, tc.path, tc.body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusConflict {
			t.Fatalf("%s %s during maintenance: expected 409, got %d", tc.method, tc.path, resp.StatusCode)
		}
	}

	// Stopping an instance and saving config without apply remain allowed
	stopResp := doReq(http.MethodPost, "/api/v1/nodes/maint-node/apps/demo/instances/1/stop?sync=true", `{}`)
	_ = stopResp.Body.Close()
	if stopResp.StatusCode != http.StatusOK {
		t.Fatalf("expected stop during maintenance to succeed (200), got %d", stopResp.StatusCode)
	}
	cfgResp := doReq(http.MethodPatch, "/api/v1/nodes/maint-node/apps/demo/instances/1/config", `{"updates":{"SVC_PORT":"8001"},"apply":false}`)
	_ = cfgResp.Body.Close()
	if cfgResp.StatusCode != http.StatusOK {
		t.Fatalf("expected config save without apply during maintenance to succeed (200), got %d", cfgResp.StatusCode)
	}
}

func TestSelfServiceChangePasswordAndLastAdminGuard(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "authpwd.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.EnsureAdminUser("admin", "admin-pass-123"); err != nil {
		t.Fatal(err)
	}
	adminUser, err := st.GetUserByUsername("admin")
	if err != nil {
		t.Fatal(err)
	}
	viewerUser, err := st.CreateUser("viewer1", "viewer-pass-1", "viewer")
	if err != nil {
		t.Fatal(err)
	}

	h := hub.New()
	svc := service.New(st, h)
	svc.ProbeNode = stubProbeNode
	auth := NewAuthManager("test-jwt-secret", time.Hour, st)
	ts := httptest.NewServer(NewRouter(svc, auth))
	defer ts.Close()

	loginAs := func(username, password string) (int, string) {
		resp, err := http.Post(ts.URL+"/api/v1/auth/login", "application/json",
			strings.NewReader(fmt.Sprintf(`{"username":%q,"password":%q}`, username, password)))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var doc struct {
			Token string `json:"token"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&doc)
		return resp.StatusCode, doc.Token
	}

	code, adminTok := loginAs("admin", "admin-pass-123")
	if code != http.StatusOK {
		t.Fatalf("admin login failed: %d", code)
	}
	code, viewerTok := loginAs("viewer1", "viewer-pass-1")
	if code != http.StatusOK {
		t.Fatalf("viewer login failed: %d", code)
	}

	// Admin cannot disable or demote the last active admin
	reqDisable, _ := http.NewRequest(http.MethodPatch, ts.URL+"/api/v1/users/"+adminUser.ID, strings.NewReader(`{"disabled":true}`))
	reqDisable.Header.Set("Authorization", "Bearer "+adminTok)
	reqDisable.Header.Set("Content-Type", "application/json")
	respDisable, err := http.DefaultClient.Do(reqDisable)
	if err != nil {
		t.Fatal(err)
	}
	_ = respDisable.Body.Close()
	if respDisable.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 disabling last active admin, got %d", respDisable.StatusCode)
	}

	// Viewer can self-service change their own password
	reqPwd, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/auth/password",
		strings.NewReader(`{"old_password":"viewer-pass-1","new_password":"viewer-pass-2"}`))
	reqPwd.Header.Set("Authorization", "Bearer "+viewerTok)
	reqPwd.Header.Set("Content-Type", "application/json")
	respPwd, err := http.DefaultClient.Do(reqPwd)
	if err != nil {
		t.Fatal(err)
	}
	var pwdDoc struct {
		Token string `json:"token"`
	}
	_ = json.NewDecoder(respPwd.Body).Decode(&pwdDoc)
	_ = respPwd.Body.Close()
	if respPwd.StatusCode != http.StatusOK || pwdDoc.Token == "" {
		t.Fatalf("expected 200 with a new token changing own password as viewer (%s), got %d", viewerUser.ID, respPwd.StatusCode)
	}

	meStatus := func(tok string) int {
		req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/auth/me", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	if code := meStatus(viewerTok); code != http.StatusUnauthorized {
		t.Fatalf("token issued before password change must be revoked, got %d", code)
	}
	if code := meStatus(pwdDoc.Token); code != http.StatusOK {
		t.Fatalf("token returned by password change must work, got %d", code)
	}

	if oldCode, _ := loginAs("viewer1", "viewer-pass-1"); oldCode != http.StatusUnauthorized {
		t.Fatalf("expected old password login to fail with 401, got %d", oldCode)
	}
	if newCode, _ := loginAs("viewer1", "viewer-pass-2"); newCode != http.StatusOK {
		t.Fatalf("expected new password login to succeed with 200, got %d", newCode)
	}

	// Admin reset revokes the viewer's current token too
	reqReset, _ := http.NewRequest(http.MethodPatch, ts.URL+"/api/v1/users/"+viewerUser.ID, strings.NewReader(`{"password":"viewer-pass-3"}`))
	reqReset.Header.Set("Authorization", "Bearer "+adminTok)
	reqReset.Header.Set("Content-Type", "application/json")
	respReset, err := http.DefaultClient.Do(reqReset)
	if err != nil {
		t.Fatal(err)
	}
	_ = respReset.Body.Close()
	if respReset.StatusCode != http.StatusOK {
		t.Fatalf("admin reset failed: %d", respReset.StatusCode)
	}
	if code := meStatus(pwdDoc.Token); code != http.StatusUnauthorized {
		t.Fatalf("token must be revoked after admin reset, got %d", code)
	}
	if code := meStatus(adminTok); code != http.StatusOK {
		t.Fatalf("admin token must stay valid, got %d", code)
	}
	if code, _ := loginAs("viewer1", "viewer-pass-3"); code != http.StatusOK {
		t.Fatalf("login with reset password failed: %d", code)
	}
}

func TestAsyncDeployTaskPartialFailureAndPreflightRoutes(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "async-deploy.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.EnsureAdminUser("admin", "admin-pass-123"); err != nil {
		t.Fatal(err)
	}

	h := hub.New()
	svc := service.New(st, h)
	svc.ProbeNode = stubProbeNode
	auth := NewAuthManager("test-jwt-secret", time.Hour, st)
	ts := httptest.NewServer(NewRouter(svc, auth))
	defer ts.Close()

	loginResp, err := http.Post(ts.URL+"/api/v1/auth/login", "application/json",
		strings.NewReader(`{"username":"admin","password":"admin-pass-123"}`))
	if err != nil || loginResp.StatusCode != http.StatusOK {
		t.Fatalf("login failed: %v", err)
	}
	var loginDoc struct {
		Token string `json:"token"`
	}
	_ = json.NewDecoder(loginResp.Body).Decode(&loginDoc)
	_ = loginResp.Body.Close()

	doReq := func(method, path, body string) *http.Response {
		req, _ := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+loginDoc.Token)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		return resp
	}

	cnResp := doReq(http.MethodPost, "/api/v1/nodes", `{"id":"dep-node","ssh_host":"10.0.0.30"}`)
	var nodeDoc struct {
		AgentToken string `json:"agent_token"`
	}
	_ = json.NewDecoder(cnResp.Body).Decode(&nodeDoc)
	_ = cnResp.Body.Close()

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/api/v1/agent/connect"
	hdr := http.Header{}
	hdr.Set("Authorization", "Bearer "+nodeDoc.AgentToken)
	hdr.Set("X-Node-ID", "dep-node")
	wsConn, _, err := websocket.DefaultDialer.Dial(wsURL, hdr)
	if err != nil {
		t.Fatal(err)
	}
	agentSess, err := tunnel.NewServerSession(wsConn)
	if err != nil {
		t.Fatal(err)
	}
	defer agentSess.Close()

	var inst3Calls int32
	agentMux := http.NewServeMux()
	agentMux.HandleFunc("/agent/v1/preflight/deploy", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(protocol.PreflightResponse{
			OK: true,
			Instances: []protocol.PreflightInstanceReport{
				{InstanceID: "1", Ref: "qwen-multi#1", OK: true},
				{InstanceID: "2", Ref: "qwen-multi#2", OK: true},
				{InstanceID: "3", Ref: "qwen-multi#3", OK: true},
			},
		})
	})
	agentMux.HandleFunc("/agent/v1/apps", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(protocol.ActionResponse{OK: true, Message: "written"})
			return
		}
		_ = json.NewEncoder(w).Encode([]protocol.AppSummary{})
	})
	agentMux.HandleFunc("/agent/v1/apps/qwen-multi/instances/1/start", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(protocol.ActionResponse{OK: true, Message: "started 1"})
	})
	agentMux.HandleFunc("/agent/v1/apps/qwen-multi/instances/2/start", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "container qwen-multi-2 exited during startup"})
	})
	agentMux.HandleFunc("/agent/v1/apps/qwen-multi/instances/3/start", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&inst3Calls, 1)
		_ = json.NewEncoder(w).Encode(protocol.ActionResponse{OK: true})
	})
	go func() { _ = http.Serve(agentSess, agentMux) }()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !h.IsOnline("dep-node") {
		time.Sleep(20 * time.Millisecond)
	}

	// 1. Preflight deploy proxy route
	pfResp := doReq(http.MethodPost, "/api/v1/nodes/dep-node/preflight/deploy", `{"app_id":"qwen-multi","service_yaml":"id: qwen-multi","compose_yaml":"services: {}"}`)
	var pfDoc protocol.PreflightResponse
	_ = json.NewDecoder(pfResp.Body).Decode(&pfDoc)
	_ = pfResp.Body.Close()
	if pfResp.StatusCode != http.StatusOK || !pfDoc.OK || len(pfDoc.Instances) != 3 {
		t.Fatalf("unexpected preflight deploy response: status=%d doc=%+v", pfResp.StatusCode, pfDoc)
	}

	// 2. Async deploy with 3 instances where #2 fails -> #1 ready, #2 failed, #3 skipped
	depResp := doReq(http.MethodPost, "/api/v1/nodes/dep-node/apps?async=true", `{
		"app_id":"qwen-multi",
		"app_name":"Qwen Multi",
		"service_yaml":"id: qwen-multi\nmulti_instance: true",
		"compose_yaml":"services: {}",
		"instances":[
			{"SVC_INSTANCE_ID":"1","SVC_PORT":"8001"},
			{"SVC_INSTANCE_ID":"2","SVC_PORT":"8002"},
			{"SVC_INSTANCE_ID":"3","SVC_PORT":"8003"}
		],
		"start":true
	}`)
	var task store.Task
	_ = json.NewDecoder(depResp.Body).Decode(&task)
	_ = depResp.Body.Close()
	if depResp.StatusCode != http.StatusAccepted || task.ID == "" {
		t.Fatalf("expected 202 task for async deploy, got status=%d task=%+v", depResp.StatusCode, task)
	}

	pollDeadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(pollDeadline) {
		gResp := doReq(http.MethodGet, "/api/v1/tasks/"+task.ID, "")
		_ = json.NewDecoder(gResp.Body).Decode(&task)
		_ = gResp.Body.Close()
		if task.Status != "running" && task.Status != "pending" {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if task.Status != "failed" {
		t.Fatalf("expected failed deploy task, got status=%s (%+v)", task.Status, task)
	}
	var prog protocol.AppTaskProgress
	if err := json.Unmarshal([]byte(task.ResultJSON), &prog); err != nil {
		t.Fatalf("unmarshal task result_json: %v", err)
	}
	if len(prog.Instances) != 3 ||
		prog.Instances[0].Status != "ready" ||
		prog.Instances[1].Status != "failed" ||
		prog.Instances[2].Status != "skipped" {
		t.Fatalf("unexpected per-instance deploy progress: %+v", prog)
	}
	if atomic.LoadInt32(&inst3Calls) != 0 {
		t.Fatalf("expected instance #3 not started after #2 failed, got %d calls", inst3Calls)
	}
}

func TestAsyncRollbackTaskProgressAndPreflightRoute(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "async-rb.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.EnsureAdminUser("admin", "admin-pass-123"); err != nil {
		t.Fatal(err)
	}

	h := hub.New()
	svc := service.New(st, h)
	svc.ProbeNode = stubProbeNode
	auth := NewAuthManager("test-jwt-secret", time.Hour, st)
	ts := httptest.NewServer(NewRouter(svc, auth))
	defer ts.Close()

	loginResp, err := http.Post(ts.URL+"/api/v1/auth/login", "application/json",
		strings.NewReader(`{"username":"admin","password":"admin-pass-123"}`))
	if err != nil || loginResp.StatusCode != http.StatusOK {
		t.Fatalf("login failed: %v", err)
	}
	var loginDoc struct {
		Token string `json:"token"`
	}
	_ = json.NewDecoder(loginResp.Body).Decode(&loginDoc)
	_ = loginResp.Body.Close()

	doReq := func(method, path, body string) *http.Response {
		req, _ := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+loginDoc.Token)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		return resp
	}

	cnResp := doReq(http.MethodPost, "/api/v1/nodes", `{"id":"rb-node","ssh_host":"10.0.0.31"}`)
	var nodeDoc struct {
		AgentToken string `json:"agent_token"`
	}
	_ = json.NewDecoder(cnResp.Body).Decode(&nodeDoc)
	_ = cnResp.Body.Close()

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/api/v1/agent/connect"
	hdr := http.Header{}
	hdr.Set("Authorization", "Bearer "+nodeDoc.AgentToken)
	hdr.Set("X-Node-ID", "rb-node")
	wsConn, _, err := websocket.DefaultDialer.Dial(wsURL, hdr)
	if err != nil {
		t.Fatal(err)
	}
	agentSess, err := tunnel.NewServerSession(wsConn)
	if err != nil {
		t.Fatal(err)
	}
	defer agentSess.Close()

	agentMux := http.NewServeMux()
	agentMux.HandleFunc("/agent/v1/apps/demo-rb/rollback/preflight", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(protocol.RollbackPreflightResponse{
			OK:                true,
			Revision:          "v1-snap",
			StopInstances:     []string{"2"},
			RecreateInstances: []string{"1"},
			Instances:         []protocol.PreflightInstanceReport{{InstanceID: "1", Ref: "demo-rb#1", OK: true}},
		})
	})
	agentMux.HandleFunc("/agent/v1/apps/demo-rb/rollback", func(w http.ResponseWriter, r *http.Request) {
		var req protocol.RollbackRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		if !req.SkipRecreate {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "expected skip_recreate=true"})
			return
		}
		_ = json.NewEncoder(w).Encode(protocol.ActionResponse{
			OK:                true,
			SnapshotTag:       "pre-rollback-1",
			StoppedInstances:  []string{"2"},
			RestoredInstances: []string{"1"},
		})
	})
	agentMux.HandleFunc("/agent/v1/apps/demo-rb/instances/1/recreate", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(protocol.ActionResponse{OK: true, Message: "recreated demo-rb#1"})
	})
	agentMux.HandleFunc("/agent/v1/apps", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]protocol.AppSummary{})
	})
	go func() { _ = http.Serve(agentSess, agentMux) }()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !h.IsOnline("rb-node") {
		time.Sleep(20 * time.Millisecond)
	}

	// 1. Preflight rollback proxy route
	pfResp := doReq(http.MethodPost, "/api/v1/nodes/rb-node/apps/demo-rb/rollback/preflight", `{"revision":"v1-snap"}`)
	var pfDoc protocol.RollbackPreflightResponse
	_ = json.NewDecoder(pfResp.Body).Decode(&pfDoc)
	_ = pfResp.Body.Close()
	if pfResp.StatusCode != http.StatusOK || !pfDoc.OK || len(pfDoc.StopInstances) != 1 || pfDoc.StopInstances[0] != "2" {
		t.Fatalf("unexpected rollback preflight response: status=%d doc=%+v", pfResp.StatusCode, pfDoc)
	}

	// 2. Async rollback tracks snapshot_tag, stopped_instances, and recreated instances
	rbResp := doReq(http.MethodPost, "/api/v1/nodes/rb-node/apps/demo-rb/rollback?async=true", `{"revision":"v1-snap"}`)
	var task store.Task
	_ = json.NewDecoder(rbResp.Body).Decode(&task)
	_ = rbResp.Body.Close()
	if rbResp.StatusCode != http.StatusAccepted || task.ID == "" {
		t.Fatalf("expected 202 task for async rollback, got status=%d task=%+v", rbResp.StatusCode, task)
	}

	pollDeadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(pollDeadline) {
		gResp := doReq(http.MethodGet, "/api/v1/tasks/"+task.ID, "")
		_ = json.NewDecoder(gResp.Body).Decode(&task)
		_ = gResp.Body.Close()
		if task.Status != "running" && task.Status != "pending" {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if task.Status != "succeeded" {
		t.Fatalf("expected succeeded rollback task, got status=%s (%+v)", task.Status, task)
	}
	var prog protocol.AppTaskProgress
	if err := json.Unmarshal([]byte(task.ResultJSON), &prog); err != nil {
		t.Fatalf("unmarshal rollback result_json: %v", err)
	}
	if prog.SnapshotTag != "pre-rollback-1" ||
		len(prog.StoppedInstances) != 1 || prog.StoppedInstances[0] != "2" ||
		len(prog.Instances) != 1 || prog.Instances[0].Status != "ready" {
		t.Fatalf("unexpected rollback task progress: %+v", prog)
	}
}

func TestArchiveAndRestoreProxyRoutes(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "archive.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.EnsureAdminUser("admin", "admin-pass-123"); err != nil {
		t.Fatal(err)
	}

	h := hub.New()
	svc := service.New(st, h)
	svc.ProbeNode = stubProbeNode
	auth := NewAuthManager("test-jwt-secret", time.Hour, st)
	ts := httptest.NewServer(NewRouter(svc, auth))
	defer ts.Close()

	loginResp, err := http.Post(ts.URL+"/api/v1/auth/login", "application/json",
		strings.NewReader(`{"username":"admin","password":"admin-pass-123"}`))
	if err != nil || loginResp.StatusCode != http.StatusOK {
		t.Fatalf("login failed: %v", err)
	}
	var loginDoc struct {
		Token string `json:"token"`
	}
	_ = json.NewDecoder(loginResp.Body).Decode(&loginDoc)
	_ = loginResp.Body.Close()

	doReq := func(method, path, body string) *http.Response {
		req, _ := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+loginDoc.Token)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		return resp
	}

	cnResp := doReq(http.MethodPost, "/api/v1/nodes", `{"id":"arc-node","ssh_host":"10.0.0.40"}`)
	var nodeDoc struct {
		AgentToken string `json:"agent_token"`
	}
	_ = json.NewDecoder(cnResp.Body).Decode(&nodeDoc)
	_ = cnResp.Body.Close()

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/api/v1/agent/connect"
	hdr := http.Header{}
	hdr.Set("Authorization", "Bearer "+nodeDoc.AgentToken)
	hdr.Set("X-Node-ID", "arc-node")
	wsConn, _, err := websocket.DefaultDialer.Dial(wsURL, hdr)
	if err != nil {
		t.Fatal(err)
	}
	agentSess, err := tunnel.NewServerSession(wsConn)
	if err != nil {
		t.Fatal(err)
	}
	defer agentSess.Close()

	agentMux := http.NewServeMux()
	agentMux.HandleFunc("/agent/v1/apps/old-llm/archive", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(protocol.ArchiveAppResponse{
			OK:               true,
			ArchiveID:        "old-llm-20261130-020000",
			AppID:            "old-llm",
			StoppedInstances: []string{"1"},
			Message:          "archived",
		})
	})
	agentMux.HandleFunc("/agent/v1/archives", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]protocol.ArchivedAppInfo{{
			ArchiveID:      "old-llm-20261130-020000",
			AppID:          "old-llm",
			Name:           "Old LLM",
			InstancesCount: 1,
		}})
	})
	agentMux.HandleFunc("/agent/v1/archives/old-llm-20261130-020000/restore", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(protocol.ActionResponse{OK: true, Message: "restored"})
	})
	agentMux.HandleFunc("/agent/v1/apps", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]protocol.AppSummary{})
	})
	go func() { _ = http.Serve(agentSess, agentMux) }()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !h.IsOnline("arc-node") {
		time.Sleep(20 * time.Millisecond)
	}

	// Put node in maintenance mode: archive stays allowed, restore is blocked (409)
	pResp := doReq(http.MethodPatch, "/api/v1/nodes/arc-node", `{"status":"maintenance"}`)
	_ = pResp.Body.Close()

	arcResp := doReq(http.MethodPost, "/api/v1/nodes/arc-node/apps/old-llm/archive", `{"stop_running":true,"note":"retire"}`)
	var arcDoc protocol.ArchiveAppResponse
	_ = json.NewDecoder(arcResp.Body).Decode(&arcDoc)
	_ = arcResp.Body.Close()
	if arcResp.StatusCode != http.StatusOK || arcDoc.ArchiveID != "old-llm-20261130-020000" {
		t.Fatalf("expected 200 archive during maintenance, got status=%d doc=%+v", arcResp.StatusCode, arcDoc)
	}

	listResp := doReq(http.MethodGet, "/api/v1/nodes/arc-node/archives", "")
	var listDoc []protocol.ArchivedAppInfo
	_ = json.NewDecoder(listResp.Body).Decode(&listDoc)
	_ = listResp.Body.Close()
	if listResp.StatusCode != http.StatusOK || len(listDoc) != 1 {
		t.Fatalf("expected 1 archive item, got status=%d doc=%+v", listResp.StatusCode, listDoc)
	}

	blockedRestore := doReq(http.MethodPost, "/api/v1/nodes/arc-node/archives/old-llm-20261130-020000/restore", "")
	_ = blockedRestore.Body.Close()
	if blockedRestore.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 restoring archive during maintenance, got %d", blockedRestore.StatusCode)
	}

	pOnline := doReq(http.MethodPatch, "/api/v1/nodes/arc-node", `{"status":"online"}`)
	_ = pOnline.Body.Close()

	restResp := doReq(http.MethodPost, "/api/v1/nodes/arc-node/archives/old-llm-20261130-020000/restore", "")
	_ = restResp.Body.Close()
	if restResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 restoring archive when online, got %d", restResp.StatusCode)
	}

	logs, _ := st.ListAuditLogs(20)
	var hasArchive, hasRestore bool
	for _, l := range logs {
		if l.Action == "app.archive" && l.TargetID == "arc-node/old-llm" {
			hasArchive = true
		}
		if l.Action == "app.archive.restore" && l.TargetID == "arc-node/old-llm-20261130-020000" {
			hasRestore = true
		}
	}
	if !hasArchive || !hasRestore {
		t.Fatalf("missing audit logs: archive=%v restore=%v", hasArchive, hasRestore)
	}
}

func TestJumpHostCRUDAndTunnelAgentUpgrade(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "upgrade.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.EnsureAdminUser("admin", "admin-pass-123"); err != nil {
		t.Fatal(err)
	}

	binDir := t.TempDir()
	amdBytes := []byte("MOCK-LINUX-AMD64-AGENT-BINARY")
	amdPath := filepath.Join(binDir, "alcorops-agent-linux-amd64")
	if err := os.WriteFile(amdPath, amdBytes, 0o755); err != nil {
		t.Fatal(err)
	}
	const currentVersion, targetVersion = "v0.1.0", "v0.2.0"
	if err := os.WriteFile(amdPath+".version", []byte(targetVersion+"\n2026-01-22T00:00:00Z\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	wantSum := sha256.Sum256(amdBytes)
	wantHex := hex.EncodeToString(wantSum[:])

	h := hub.New()
	svc := service.New(st, h)
	svc.ProbeNode = stubProbeNode
	svc.AgentBinaryPath = binDir
	auth := NewAuthManager("test-jwt-secret", time.Hour, st)
	ts := httptest.NewTLSServer(NewRouter(svc, auth))
	defer ts.Close()

	loginResp, err := ts.Client().Post(ts.URL+"/api/v1/auth/login", "application/json",
		strings.NewReader(`{"username":"admin","password":"admin-pass-123"}`))
	if err != nil || loginResp.StatusCode != http.StatusOK {
		t.Fatalf("login failed: %v", err)
	}
	var loginDoc struct {
		Token string `json:"token"`
	}
	_ = json.NewDecoder(loginResp.Body).Decode(&loginDoc)
	_ = loginResp.Body.Close()

	doReq := func(method, path, body string) *http.Response {
		req, _ := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+loginDoc.Token)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	// 1. Register node with jump host fields and verify persistence + update
	cnResp := doReq(http.MethodPost, "/api/v1/nodes",
		`{"id":"jump-node","ssh_host":"192.0.2.50","ssh_port":22,"ssh_user":"root","jump_host":"bastion.example.test","jump_port":2222,"jump_user":"ops"}`)
	var cnDoc struct {
		Node       store.Node `json:"node"`
		AgentToken string     `json:"agent_token"`
	}
	_ = json.NewDecoder(cnResp.Body).Decode(&cnDoc)
	_ = cnResp.Body.Close()
	if cnResp.StatusCode != http.StatusCreated || cnDoc.Node.JumpHost != "bastion.example.test" || cnDoc.Node.JumpPort != 2222 || cnDoc.Node.JumpUser != "ops" {
		t.Fatalf("expected jump host persisted on create, got status=%d doc=%+v", cnResp.StatusCode, cnDoc)
	}

	// 2. Binary download endpoint serves requested arch
	dlResp := doReq(http.MethodGet, "/api/v1/system/agent-binary?arch=amd64", "")
	dlBytes, _ := io.ReadAll(dlResp.Body)
	_ = dlResp.Body.Close()
	if dlResp.StatusCode != http.StatusOK || string(dlBytes) != string(amdBytes) {
		t.Fatalf("expected downloaded binary bytes, got status=%d len=%d", dlResp.StatusCode, len(dlBytes))
	}

	// 3. Offline upgrade returns 409 Conflict
	offResp := doReq(http.MethodPost, "/api/v1/nodes/jump-node/upgrade", "")
	_ = offResp.Body.Close()
	if offResp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 upgrading offline node, got %d", offResp.StatusCode)
	}

	wsURL := "wss" + strings.TrimPrefix(ts.URL, "https") + "/api/v1/agent/connect"
	hdr := http.Header{}
	hdr.Set("Authorization", "Bearer "+cnDoc.AgentToken)
	hdr.Set("X-Node-ID", "jump-node")
	dialer := websocket.Dialer{TLSClientConfig: ts.Client().Transport.(*http.Transport).TLSClientConfig}
	connectAgent := func(handler http.Handler) *http.Client {
		t.Helper()
		conn, _, err := dialer.Dial(wsURL, hdr)
		if err != nil {
			t.Fatal(err)
		}
		session, err := tunnel.NewServerSession(conn)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = session.Close() })
		go func() { _ = http.Serve(session, handler) }()
		return tunnel.NewHTTPClient(session, 5*time.Second)
	}
	sendHB := func(cli *http.Client, ver, upgradeID string, canUpgrade bool) {
		t.Helper()
		hbPayload := protocol.HeartbeatPayload{
			NodeID: "jump-node", AgentVersion: ver, Arch: "amd64", UpgradeID: upgradeID, TunnelUpgrade: canUpgrade,
			AppsRoot: "/data/ai/apps", ModelsRoot: "/data/ai/models", BenchRoot: "/data/ai/bench",
		}
		b, _ := json.Marshal(hbPayload)
		req, _ := http.NewRequest(http.MethodPost, "http://control-plane/internal/heartbeat", strings.NewReader(string(b)))
		resp, err := cli.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("heartbeat failed: %d", resp.StatusCode)
		}
	}

	pushed := make(chan string, 1)
	agentMux := http.NewServeMux()
	agentMux.HandleFunc("POST /agent/v1/self-upgrade", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if string(body) != string(amdBytes) || r.Header.Get("X-AlcorOps-SHA256") != wantHex ||
			r.Header.Get("X-AlcorOps-Target-Version") != targetVersion {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(protocol.SelfUpgradeResponse{OK: true})
		pushed <- r.Header.Get("X-AlcorOps-Upgrade-ID")
	})
	oldClient := connectAgent(agentMux)
	sendHB(oldClient, currentVersion, "", false)
	insecureResp := doReq(http.MethodPost, "/api/v1/nodes/jump-node/upgrade", "")
	_ = insecureResp.Body.Close()
	if insecureResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 without upgrade capability, got %d", insecureResp.StatusCode)
	}
	sendHB(oldClient, currentVersion, "", true)
	listed := func() service.NodeOverview {
		t.Helper()
		resp := doReq(http.MethodGet, "/api/v1/nodes", "")
		defer resp.Body.Close()
		var nodes []service.NodeOverview
		if err := json.NewDecoder(resp.Body).Decode(&nodes); err != nil || len(nodes) != 1 {
			t.Fatalf("expected one node in overview: %v (%v)", nodes, err)
		}
		return nodes[0]
	}
	if node := listed(); !node.AgentUpdateAvailable || !node.AgentUpgradeAvailable || node.AgentTargetVersion != targetVersion {
		t.Fatalf("overview did not offer the packaged update: %+v", node)
	}
	upResp := doReq(http.MethodPost, "/api/v1/nodes/jump-node/upgrade", "")
	var upDoc struct {
		TaskID string     `json:"task_id"`
		Task   store.Task `json:"task"`
	}
	_ = json.NewDecoder(upResp.Body).Decode(&upDoc)
	_ = upResp.Body.Close()
	if upResp.StatusCode != http.StatusAccepted || upDoc.TaskID == "" {
		t.Fatalf("expected 202 accepted on tunnel upgrade, got status=%d doc=%+v", upResp.StatusCode, upDoc)
	}

	select {
	case id := <-pushed:
		if id != upDoc.TaskID {
			t.Fatalf("upgrade ID %q did not match task", id)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Agent binary was not pushed")
	}
	sendHB(oldClient, targetVersion, upDoc.TaskID, true)
	time.Sleep(650 * time.Millisecond)
	if active, err := st.GetTask(upDoc.TaskID); err != nil || active.Status != "running" {
		t.Fatalf("same-session heartbeat completed upgrade: %v, %v", active, err)
	}

	committed := make(chan string, 1)
	newMux := http.NewServeMux()
	newMux.HandleFunc("POST /agent/v1/self-upgrade/commit", func(w http.ResponseWriter, r *http.Request) {
		committed <- r.Header.Get("X-AlcorOps-Upgrade-ID")
		w.WriteHeader(http.StatusNoContent)
	})
	newClient := connectAgent(newMux)
	sendHB(newClient, targetVersion, upDoc.TaskID, true)
	var finalTask *store.Task
	waitTask := time.Now().Add(4 * time.Second)
	for time.Now().Before(waitTask) {
		tk, err := st.GetTask(upDoc.TaskID)
		if err == nil && (tk.Status == "succeeded" || tk.Status == "failed") {
			finalTask = tk
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if finalTask == nil || finalTask.Status != "succeeded" {
		cur, _ := st.GetTask(upDoc.TaskID)
		t.Fatalf("expected tunnel upgrade task succeeded, final=%+v current=%+v", finalTask, cur)
	}
	select {
	case id := <-committed:
		if id != upDoc.TaskID {
			t.Fatalf("confirmed unexpected upgrade ID %q", id)
		}
	default:
		t.Fatal("new process did not receive confirmation")
	}

	if node := listed(); node.AgentUpdateAvailable || node.AgentUpgradeAvailable {
		t.Fatalf("overview still offers the installed version: %+v", node)
	}

	logs, _ := st.ListAuditLogs(20)
	hasAudit := false
	for _, l := range logs {
		if l.Action == "node.agent_upgrade" && l.TargetID == "jump-node" {
			hasAudit = true
		}
	}
	if !hasAudit {
		t.Fatal("expected node.agent_upgrade audit log entry")
	}
}

func TestNodeRegisterRequiresConnectionAndDeletesUninstalledNode(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "register.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.EnsureAdminUser("admin", "admin-pass-123"); err != nil {
		t.Fatal(err)
	}
	svc := service.New(st, hub.New())
	if err := svc.InitCredentials(t.TempDir(), ""); err != nil {
		t.Fatal(err)
	}
	auth := NewAuthManager("test-jwt-secret", time.Hour, st)
	ts := httptest.NewServer(NewRouter(svc, auth))
	defer ts.Close()

	loginResp, err := http.Post(ts.URL+"/api/v1/auth/login", "application/json",
		strings.NewReader(`{"username":"admin","password":"admin-pass-123"}`))
	if err != nil || loginResp.StatusCode != http.StatusOK {
		t.Fatalf("login failed: %v", err)
	}
	var loginDoc struct {
		Token string `json:"token"`
	}
	_ = json.NewDecoder(loginResp.Body).Decode(&loginDoc)
	_ = loginResp.Body.Close()
	doReq := func(method, path, body string) (int, string) {
		req, _ := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+loginDoc.Token)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(raw)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closedPort := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	status, body := doReq(http.MethodPost, "/api/v1/nodes",
		fmt.Sprintf(`{"id":"unreachable","ssh_host":"127.0.0.1","ssh_port":%d,"password":"secret-pass"}`, closedPort))
	if status != http.StatusUnprocessableEntity || !strings.Contains(body, "无法连接") {
		t.Fatalf("expected unreachable node rejected with 422, got %d %s", status, body)
	}
	if _, err := st.GetNode("unreachable"); err == nil {
		t.Fatal("unreachable node must not be saved")
	}

	svc.ProbeNode = stubProbeNode
	status, body = doReq(http.MethodPost, "/api/v1/nodes",
		`{"id":"fresh","ssh_host":"10.0.0.30","password":"secret-pass"}`)
	if status != http.StatusCreated {
		t.Fatalf("expected node created, got %d %s", status, body)
	}
	if strings.Contains(body, "secret-pass") || strings.Contains(body, "password_enc") {
		t.Fatalf("create response leaked password material: %s", body)
	}
	var created struct {
		Node store.Node `json:"node"`
	}
	if err := json.Unmarshal([]byte(body), &created); err != nil {
		t.Fatal(err)
	}
	if !created.Node.SSHVerified || !created.Node.HasPassword || !created.Node.AgentUninstalled {
		t.Fatalf("unexpected created node flags: %+v", created.Node)
	}

	if status, body = doReq(http.MethodPost, "/api/v1/nodes/fresh/agent-token", ""); status != http.StatusOK || !strings.Contains(body, "token") {
		t.Fatalf("expected manual install token, got %d %s", status, body)
	}
	if status, body = doReq(http.MethodDelete, "/api/v1/nodes/fresh", ""); status != http.StatusOK {
		t.Fatalf("expected node without agent to be deletable, got %d %s", status, body)
	}
}
