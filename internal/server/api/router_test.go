package api

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/alcorops/alcorops/internal/server/hub"
	"github.com/alcorops/alcorops/internal/server/service"
	"github.com/alcorops/alcorops/internal/server/store"
	"github.com/alcorops/alcorops/internal/shared/protocol"
	"github.com/alcorops/alcorops/internal/shared/tunnel"
)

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
