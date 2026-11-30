package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/gorilla/websocket"

	serverassets "github.com/alcorops/alcorops/internal/server"
	"github.com/alcorops/alcorops/internal/server/service"
	"github.com/alcorops/alcorops/internal/server/store"
	"github.com/alcorops/alcorops/internal/shared/manifest"
	"github.com/alcorops/alcorops/internal/shared/protocol"
	"github.com/alcorops/alcorops/internal/shared/tunnel"
	"github.com/alcorops/alcorops/internal/shared/version"
)

type Server struct {
	Svc  *service.Service
	Auth *AuthManager
	Seal *Sealer
}

func NewRouter(svc *service.Service, auth *AuthManager) http.Handler {
	sealer, err := NewSealer()
	if err != nil {
		panic(fmt.Sprintf("init request sealer: %v", err))
	}
	s := &Server{Svc: svc, Auth: auth, Seal: sealer}
	r := chi.NewRouter()
	r.Use(middleware.RealIP)
	r.Use(middleware.Recoverer)
	r.Use(sealer.Middleware)

	r.Get("/healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{
			"status":  "ok",
			"version": version.Version,
		})
	})

	// Agent outbound WebSocket + Yamux tunnel endpoint
	r.Get("/api/v1/agent/connect", s.handleAgentConnect)

	// Public auth & skill download endpoints
	r.Post("/api/v1/seal/challenge", sealer.handleChallenge)
	r.Post("/api/v1/auth/login", s.handleLogin)
	r.Get("/api/v1/skills/alcorops-model-deploy.zip", s.handleDownloadSkillZip)
	r.Head("/api/v1/skills/alcorops-model-deploy.zip", s.handleDownloadSkillZip)

	// Authenticated API routes
	r.Route("/api/v1", func(ar chi.Router) {
		ar.Use(auth.Middleware)

		ar.Get("/auth/me", s.handleMe)
		ar.Post("/auth/password", s.handleChangePassword)
		ar.Get("/overview", s.handleOverview)
		ar.Get("/stream/overview", s.handleOverviewStream)
		ar.Get("/templates", s.handleListTemplates)
		ar.Get("/apps", s.handleListApps)
		ar.Get("/tasks", s.handleListTasks)
		ar.Get("/tasks/{taskID}", s.handleGetTask)
		ar.Get("/audit-logs", s.handleListAuditLogs)

		// Nodes (read for all authenticated, write for admin/operator)
		ar.Get("/nodes", s.handleListNodes)
		ar.Get("/nodes/{nodeID}/hardware", s.handleNodeHardware)
		ar.Get("/nodes/{nodeID}/models", s.handleNodeModels)
		ar.Get("/nodes/{nodeID}/images", s.handleNodeImages)
		ar.Get("/nodes/{nodeID}/bench/presets", s.handleBenchPresets)
		ar.Get("/nodes/{nodeID}/apps/{appID}/instances/{instID}/logs", s.handleInstanceLogs)
		ar.Get("/nodes/{nodeID}/apps/{appID}/revisions", s.handleListRevisions)
		ar.Get("/nodes/{nodeID}/archives", s.handleListArchives)

		// Benchmarks (read/compare/report for all authenticated; start/cancel for operator/admin)
		ar.Get("/benchmarks/presets", s.handleBenchPresets)
		ar.Get("/benchmarks/compare", s.handleCompareBenchmarks)
		ar.Get("/benchmarks", s.handleListBenchmarks)
		ar.Get("/benchmarks/{runID}", s.handleGetBenchmark)
		ar.Get("/benchmarks/{runID}/stream", s.handleStreamBenchmark)
		ar.Get("/benchmarks/{runID}/report.md", s.handleDownloadBenchReport)

		// Operator + Admin mutating routes
		ar.Group(func(op chi.Router) {
			op.Use(RequireRoles("admin", "operator"))

			op.Post("/nodes/{nodeID}/preflight/deploy", s.handlePreflightDeploy)
			op.Post("/nodes/{nodeID}/apps/{appID}/instances/{instID}/preflight", s.handlePreflightInstance)
			op.Post("/nodes/{nodeID}/apps/{appID}/rollback/preflight", s.handlePreflightRollback)

			op.Post("/nodes/{nodeID}/apps", s.handleDeployApp)
			op.Patch("/nodes/{nodeID}/apps/{appID}/settings", s.handleUpdateAppSettings)
			op.Post("/nodes/{nodeID}/apps/{appID}/instances/{instID}/{action}", s.handleInstanceAction)
			op.Patch("/nodes/{nodeID}/apps/{appID}/instances/{instID}/config", s.handleUpdateConfig)
			op.Post("/nodes/{nodeID}/apps/{appID}/instances", s.handleCreateInstance)
			op.Delete("/nodes/{nodeID}/apps/{appID}/instances/{instID}", s.handleDeleteInstance)
			op.Post("/nodes/{nodeID}/apps/{appID}/rollback", s.handleRollback)
			op.Post("/nodes/{nodeID}/apps/{appID}/archive", s.handleArchiveApp)
			op.Post("/nodes/{nodeID}/archives/{archiveID}/restore", s.handleRestoreArchive)

			op.Post("/benchmarks", s.handleStartBenchmark)
			op.Post("/benchmarks/{runID}/cancel", s.handleCancelBenchmark)
		})

		// Admin-only routes
		ar.Group(func(adm chi.Router) {
			adm.Use(RequireRoles("admin"))

			adm.Get("/users", s.handleListUsers)
			adm.Post("/users", s.handleCreateUser)
			adm.Patch("/users/{userID}", s.handleUpdateUser)

			adm.Post("/nodes", s.handleCreateNode)
			adm.Patch("/nodes/{nodeID}", s.handleUpdateNode)
			adm.Delete("/nodes/{nodeID}", s.handleDeleteNode)
			adm.Post("/nodes/{nodeID}/bootstrap", s.handleBootstrapNode)
			adm.Post("/nodes/{nodeID}/upgrade", s.handleUpgradeNodeAgent)
			adm.Post("/nodes/{nodeID}/agent-token", s.handleIssueAgentToken)
			adm.Get("/system/agent-binary", s.handleDownloadAgentBinary)
			adm.Get("/system/ssh-public-key", s.handleSSHPublicKey)
		})
	})

	// Embedded web assets with SPA history fallback
	spa := spaHandler(serverassets.WebFS())
	r.Handle("/*", spa)
	r.NotFound(spa.ServeHTTP)

	return r
}

func spaHandler(fsys fs.FS) http.Handler {
	fileServer := http.FileServer(http.FS(fsys))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api" || strings.HasPrefix(r.URL.Path, "/api/") {
			writeErr(w, http.StatusNotFound, "not found")
			return
		}
		cleaned := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		if cleaned != "" {
			if info, err := fs.Stat(fsys, cleaned); err == nil && !info.IsDir() {
				if strings.HasPrefix(cleaned, "assets/") {
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				} else if cleaned == "index.html" {
					w.Header().Set("Cache-Control", "no-cache")
				}
				fileServer.ServeHTTP(w, r)
				return
			}
		}
		indexBytes, err := fs.ReadFile(fsys, "index.html")
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(indexBytes)
	})
}

var wsUpgrader = websocket.Upgrader{
	CheckOrigin: func(r *http.Request) bool { return true },
}

func (s *Server) handleAgentConnect(w http.ResponseWriter, r *http.Request) {
	nodeID := strings.TrimSpace(r.Header.Get("X-Node-ID"))
	authz := strings.TrimSpace(r.Header.Get("Authorization"))
	token := strings.TrimSpace(strings.TrimPrefix(authz, "Bearer "))
	if nodeID == "" || !strings.HasPrefix(authz, "Bearer ") || token == "" {
		writeErr(w, http.StatusUnauthorized, "missing X-Node-ID or Bearer token")
		return
	}
	if _, ok := s.Svc.Store.VerifyNodeToken(nodeID, token); !ok {
		writeErr(w, http.StatusUnauthorized, "invalid node credentials")
		return
	}

	wsConn, err := wsUpgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Printf("agent ws upgrade failed for %s: %v", nodeID, err)
		return
	}
	sess, err := tunnel.NewClientSession(wsConn)
	if err != nil {
		_ = wsConn.Close()
		log.Printf("agent yamux session failed for %s: %v", nodeID, err)
		return
	}

	log.Printf("agent connected: node=%s remote=%s", nodeID, r.RemoteAddr)
	_ = s.Svc.Store.SetAgentUninstalled(nodeID, false)
	if n, gerr := s.Svc.Store.GetNode(nodeID); gerr != nil || n.Status != "maintenance" {
		_ = s.Svc.Store.SetNodeStatus(nodeID, "online")
	}

	err = s.Svc.Hub.Attach(nodeID, sess, func(hb protocol.HeartbeatPayload) {
		vramPerCard := 0
		if len(hb.Hardware.Cards) > 0 {
			vramPerCard = hb.Hardware.Cards[0].VRAMTotalMiB
		}
		_ = s.Svc.Store.UpdateNodeHeartbeat(
			nodeID,
			hb.Hardware.Accelerator,
			len(hb.Hardware.Cards),
			vramPerCard,
			hb.AgentVersion,
		)
	})
	log.Printf("agent disconnected: node=%s err=%v", nodeID, err)
	if !s.Svc.Hub.IsOnline(nodeID) {
		if n, gerr := s.Svc.Store.GetNode(nodeID); gerr == nil && n.Status != "maintenance" {
			_ = s.Svc.Store.SetNodeStatus(nodeID, "offline")
		}
	}
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json payload")
		return
	}
	u, err := s.Svc.Store.GetUserByUsername(strings.TrimSpace(req.Username))
	if err != nil || u.Disabled || !store.VerifyPassword(u.PasswordHash, req.Password) {
		writeErr(w, http.StatusUnauthorized, "invalid username or password")
		return
	}
	tok, exp, err := s.Auth.IssueToken(u)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to sign token")
		return
	}
	_ = s.Svc.Store.WriteAuditLog(store.AuditLog{
		OperatorID:   u.ID,
		OperatorName: u.Username,
		Action:       "auth.login",
		TargetType:   "user",
		TargetID:     u.ID,
		IPAddr:       clientIP(r),
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"token":      tok,
		"expires_at": exp.UTC(),
		"user":       u,
	})
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, UserFromContext(r.Context()))
}

func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	var req struct {
		OldPassword string `json:"old_password"`
		NewPassword string `json:"new_password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	if req.OldPassword == "" || len(req.NewPassword) < 6 {
		writeErr(w, http.StatusBadRequest, "old_password is required and new_password must be >= 6 chars")
		return
	}
	op := UserFromContext(r.Context())
	if err := s.Svc.Store.ChangePassword(op.ID, req.OldPassword, req.NewPassword); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	_ = s.Svc.Store.WriteAuditLog(store.AuditLog{
		OperatorID:   op.ID,
		OperatorName: op.Username,
		Action:       "auth.password.change",
		TargetType:   "user",
		TargetID:     op.ID,
		IPAddr:       clientIP(r),
	})
	u, err := s.Svc.Store.GetUserByID(op.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	tok, exp, err := s.Auth.IssueToken(u)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to sign token")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"token":      tok,
		"expires_at": exp.UTC(),
	})
}

func (s *Server) handleListUsers(w http.ResponseWriter, r *http.Request) {
	users, err := s.Svc.Store.ListUsers()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, users)
}

func (s *Server) handleCreateUser(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
		Role     string `json:"role"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	req.Username = strings.TrimSpace(req.Username)
	if req.Username == "" || len(req.Password) < 6 {
		writeErr(w, http.StatusBadRequest, "username required and password must be >= 6 chars")
		return
	}
	if req.Role == "" {
		req.Role = "viewer"
	}
	u, err := s.Svc.Store.CreateUser(req.Username, req.Password, req.Role)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	op := UserFromContext(r.Context())
	_ = s.Svc.Store.WriteAuditLog(store.AuditLog{
		OperatorID:   op.ID,
		OperatorName: op.Username,
		Action:       "user.create",
		TargetType:   "user",
		TargetID:     u.ID,
		DetailJSON:   fmt.Sprintf(`{"username":%q,"role":%q}`, u.Username, u.Role),
		IPAddr:       clientIP(r),
	})
	writeJSON(w, http.StatusCreated, u)
}

func (s *Server) handleUpdateUser(w http.ResponseWriter, r *http.Request) {
	userID := chi.URLParam(r, "userID")
	var req struct {
		Role     *string `json:"role"`
		Disabled *bool   `json:"disabled"`
		Password *string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	u, err := s.Svc.Store.UpdateUser(userID, req.Role, req.Disabled, req.Password)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	op := UserFromContext(r.Context())
	_ = s.Svc.Store.WriteAuditLog(store.AuditLog{
		OperatorID:   op.ID,
		OperatorName: op.Username,
		Action:       "user.update",
		TargetType:   "user",
		TargetID:     u.ID,
		IPAddr:       clientIP(r),
	})
	writeJSON(w, http.StatusOK, u)
}

func (s *Server) handleOverview(w http.ResponseWriter, r *http.Request) {
	ov, err := s.Svc.BuildOverview()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, ov)
}

func (s *Server) handleOverviewStream(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}

	send := func() error {
		ov, err := s.Svc.BuildOverview()
		if err != nil {
			return err
		}
		b, err := json.Marshal(ov)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(w, "event: overview\ndata: %s\n\n", b)
		if err == nil {
			flusher.Flush()
		}
		return err
	}

	if err := send(); err != nil {
		return
	}
	subCh, unsub := s.Svc.Hub.Subscribe()
	defer unsub()

	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-subCh:
			if err := send(); err != nil {
				return
			}
		case <-ticker.C:
			if err := send(); err != nil {
				return
			}
		}
	}
}

func (s *Server) handleListNodes(w http.ResponseWriter, r *http.Request) {
	ov, err := s.Svc.BuildOverview()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, ov.Nodes)
}

func (s *Server) handleCreateNode(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID           string `json:"id"`
		DisplayName  string `json:"display_name"`
		SSHHost      string `json:"ssh_host"`
		SSHPort      int    `json:"ssh_port"`
		SSHUser      string `json:"ssh_user"`
		JumpHost     string `json:"jump_host"`
		JumpPort     int    `json:"jump_port"`
		JumpUser     string `json:"jump_user"`
		AppsRoot     string `json:"apps_root"`
		BenchRoot    string `json:"bench_root"`
		ModelsRoot   string `json:"models_root"`
		Password     string `json:"password"`
		JumpPassword string `json:"jump_password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	req.ID = strings.TrimSpace(req.ID)
	if err := manifest.ValidateAppID(req.ID); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid node id: "+err.Error())
		return
	}
	if req.JumpPort < 0 || req.JumpPort > 65535 {
		writeErr(w, http.StatusBadRequest, "jump_port must be between 1 and 65535")
		return
	}
	if strings.TrimSpace(req.SSHHost) == "" {
		req.SSHHost = req.ID
	}
	node, rawToken, err := s.Svc.RegisterNode(r.Context(), store.Node{
		ID:          req.ID,
		DisplayName: req.DisplayName,
		SSHHost:     req.SSHHost,
		SSHPort:     req.SSHPort,
		SSHUser:     req.SSHUser,
		JumpHost:    req.JumpHost,
		JumpPort:    req.JumpPort,
		JumpUser:    req.JumpUser,
		AppsRoot:    req.AppsRoot,
		BenchRoot:   req.BenchRoot,
		ModelsRoot:  req.ModelsRoot,
	}, req.Password, req.JumpPassword)
	if err != nil {
		writeNodeConnectionErr(w, err)
		return
	}
	op := UserFromContext(r.Context())
	_ = s.Svc.Store.WriteAuditLog(store.AuditLog{
		OperatorID:   op.ID,
		OperatorName: op.Username,
		Action:       "node.add",
		TargetType:   "node",
		TargetID:     node.ID,
		IPAddr:       clientIP(r),
	})
	writeJSON(w, http.StatusCreated, map[string]any{
		"node":        node,
		"agent_token": rawToken,
	})
}

func (s *Server) handleUpdateNode(w http.ResponseWriter, r *http.Request) {
	nodeID := chi.URLParam(r, "nodeID")
	var req struct {
		DisplayName *string `json:"display_name"`
		SSHHost     *string `json:"ssh_host"`
		SSHUser     *string `json:"ssh_user"`
		SSHPort     *int    `json:"ssh_port"`
		JumpHost    *string `json:"jump_host"`
		JumpPort    *int    `json:"jump_port"`
		JumpUser    *string `json:"jump_user"`
		Status      *string `json:"status"`
		AppsRoot    *string `json:"apps_root"`
		BenchRoot   *string `json:"bench_root"`
		ModelsRoot  *string `json:"models_root"`
	}
	var secrets struct {
		Password     *string `json:"password"`
		JumpPassword *string `json:"jump_password"`
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil || json.Unmarshal(body, &req) != nil || json.Unmarshal(body, &secrets) != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	if req.JumpPort != nil && (*req.JumpPort < 0 || *req.JumpPort > 65535) {
		writeErr(w, http.StatusBadRequest, "jump_port must be between 1 and 65535")
		return
	}
	node, err := s.Svc.UpdateNode(r.Context(), nodeID, store.NodeMetaPatch{
		DisplayName: req.DisplayName,
		SSHHost:     req.SSHHost,
		SSHUser:     req.SSHUser,
		SSHPort:     req.SSHPort,
		JumpHost:    req.JumpHost,
		JumpPort:    req.JumpPort,
		JumpUser:    req.JumpUser,
		Status:      req.Status,
		AppsRoot:    req.AppsRoot,
		BenchRoot:   req.BenchRoot,
		ModelsRoot:  req.ModelsRoot,
	}, secrets.Password, secrets.JumpPassword)
	if err != nil {
		writeNodeConnectionErr(w, err)
		return
	}
	if op := UserFromContext(r.Context()); op != nil {
		detailBytes, _ := json.Marshal(req)
		_ = s.Svc.Store.WriteAuditLog(store.AuditLog{
			OperatorID:   op.ID,
			OperatorName: op.Username,
			Action:       "node.update",
			TargetType:   "node",
			TargetID:     nodeID,
			DetailJSON:   string(detailBytes),
			IPAddr:       clientIP(r),
		})
	}
	writeJSON(w, http.StatusOK, node)
}

func writeNodeConnectionErr(w http.ResponseWriter, err error) {
	var connErr *service.ConnectionError
	switch {
	case errors.As(err, &connErr):
		writeErr(w, http.StatusUnprocessableEntity, err.Error())
	case errors.Is(err, service.ErrNodeExists):
		writeErr(w, http.StatusConflict, err.Error())
	case errors.Is(err, sql.ErrNoRows):
		writeErr(w, http.StatusNotFound, "node not found")
	default:
		writeErr(w, http.StatusBadRequest, err.Error())
	}
}

func (s *Server) handleIssueAgentToken(w http.ResponseWriter, r *http.Request) {
	nodeID := chi.URLParam(r, "nodeID")
	token, err := s.Svc.IssueManualAgentToken(nodeID)
	if err != nil {
		status := http.StatusBadRequest
		switch {
		case service.IsAgentInstalledError(err):
			status = http.StatusConflict
		case errors.Is(err, sql.ErrNoRows):
			status = http.StatusNotFound
		}
		writeErr(w, status, err.Error())
		return
	}
	op := UserFromContext(r.Context())
	_ = s.Svc.Store.WriteAuditLog(store.AuditLog{
		OperatorID:   op.ID,
		OperatorName: op.Username,
		Action:       "node.agent_token",
		TargetType:   "node",
		TargetID:     nodeID,
		IPAddr:       clientIP(r),
	})
	writeJSON(w, http.StatusOK, map[string]string{"agent_token": token})
}

func (s *Server) handleSSHPublicKey(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"public_key": s.Svc.ControlPublicKey()})
}

func (s *Server) handleDeleteNode(w http.ResponseWriter, r *http.Request) {
	nodeID := chi.URLParam(r, "nodeID")
	if s.Svc.Hub.IsOnline(nodeID) {
		writeErr(w, http.StatusConflict, store.ErrNodeAgentNotUninstalled.Error())
		return
	}
	if err := s.Svc.Store.DeleteNode(nodeID); err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, store.ErrNodeAgentNotUninstalled) {
			status = http.StatusConflict
		}
		writeErr(w, status, err.Error())
		return
	}
	s.Svc.Hub.Disconnect(nodeID)
	op := UserFromContext(r.Context())
	_ = s.Svc.Store.WriteAuditLog(store.AuditLog{
		OperatorID:   op.ID,
		OperatorName: op.Username,
		Action:       "node.delete",
		TargetType:   "node",
		TargetID:     nodeID,
		DetailJSON:   `{"agent_uninstalled":true}`,
		IPAddr:       clientIP(r),
	})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleNodeHardware(w http.ResponseWriter, r *http.Request) {
	nodeID := chi.URLParam(r, "nodeID")
	var snap protocol.HardwareSnapshot
	if err := s.Svc.ProxyJSON(r.Context(), nodeID, http.MethodGet, "/agent/v1/hardware", nil, &snap); err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleNodeModels(w http.ResponseWriter, r *http.Request) {
	nodeID := chi.URLParam(r, "nodeID")
	var list []protocol.ModelDirInfo
	if err := s.Svc.ProxyJSON(r.Context(), nodeID, http.MethodGet, "/agent/v1/models", nil, &list); err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleNodeImages(w http.ResponseWriter, r *http.Request) {
	nodeID := chi.URLParam(r, "nodeID")
	var list []protocol.DockerImageInfo
	if err := s.Svc.ProxyJSON(r.Context(), nodeID, http.MethodGet, "/agent/v1/images", nil, &list); err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleListApps(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	// Optional live refresh directly from agent if ?live=true and node specified
	if q.Get("live") == "true" && q.Get("node") != "" {
		var list []protocol.AppSummary
		if err := s.Svc.ProxyJSON(r.Context(), q.Get("node"), http.MethodGet, "/agent/v1/apps", nil, &list); err != nil {
			writeErr(w, http.StatusBadGateway, err.Error())
			return
		}
		for i := range list {
			list[i].NodeID = q.Get("node")
		}
		protocol.MaskAppsSecretEnv(list)
		writeJSON(w, http.StatusOK, list)
		return
	}
	apps, err := s.Svc.ListApps(q.Get("node"), q.Get("status"), q.Get("category"), q.Get("q"))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, apps)
}

func (s *Server) rejectIfMaintenance(w http.ResponseWriter, nodeID string) bool {
	if n, err := s.Svc.Store.GetNode(nodeID); err == nil && n.Status == "maintenance" {
		writeErr(w, http.StatusConflict, fmt.Sprintf("node %q is in maintenance mode", nodeID))
		return true
	}
	return false
}

func (s *Server) handlePreflightDeploy(w http.ResponseWriter, r *http.Request) {
	nodeID := chi.URLParam(r, "nodeID")
	var req protocol.DeployAppRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	var resp protocol.PreflightResponse
	if err := s.Svc.ProxyJSON(r.Context(), nodeID, http.MethodPost, "/agent/v1/preflight/deploy", req, &resp); err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handlePreflightInstance(w http.ResponseWriter, r *http.Request) {
	nodeID := chi.URLParam(r, "nodeID")
	appID := chi.URLParam(r, "appID")
	instID := chi.URLParam(r, "instID")
	var req protocol.InstancePreflightRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	var resp protocol.PreflightResponse
	agentPath := fmt.Sprintf("/agent/v1/apps/%s/instances/%s/preflight", url.PathEscape(appID), url.PathEscape(instID))
	if err := s.Svc.ProxyJSON(r.Context(), nodeID, http.MethodPost, agentPath, req, &resp); err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handlePreflightRollback(w http.ResponseWriter, r *http.Request) {
	nodeID := chi.URLParam(r, "nodeID")
	appID := chi.URLParam(r, "appID")
	var req protocol.RollbackRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	var resp protocol.RollbackPreflightResponse
	agentPath := fmt.Sprintf("/agent/v1/apps/%s/rollback/preflight", url.PathEscape(appID))
	if err := s.Svc.ProxyJSON(r.Context(), nodeID, http.MethodPost, agentPath, req, &resp); err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleDeployApp(w http.ResponseWriter, r *http.Request) {
	nodeID := chi.URLParam(r, "nodeID")
	if s.rejectIfMaintenance(w, nodeID) {
		return
	}
	var req protocol.DeployAppRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	if r.URL.Query().Get("async") == "true" {
		task, err := s.Svc.RunDeployAppTask(nodeID, req, UserFromContext(r.Context()), clientIP(r))
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusAccepted, task)
		return
	}
	var resp protocol.ActionResponse
	if err := s.Svc.ProxyJSON(r.Context(), nodeID, http.MethodPost, "/agent/v1/apps", req, &resp); err != nil {
		s.Svc.SyncNodeApps(context.Background(), nodeID)
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	instCount := len(req.Instances)
	if instCount == 0 {
		instCount = 1
	}
	detailBytes, _ := json.Marshal(map[string]any{
		"template_id":     req.TemplateID,
		"start":           req.Start,
		"instances_count": instCount,
		"stop_conflicts":  req.StopConflicts,
	})
	op := UserFromContext(r.Context())
	_ = s.Svc.Store.WriteAuditLog(store.AuditLog{
		OperatorID:   op.ID,
		OperatorName: op.Username,
		Action:       "app.deploy",
		TargetType:   "app",
		TargetID:     nodeID + "/" + req.AppID,
		DetailJSON:   string(detailBytes),
		IPAddr:       clientIP(r),
	})
	s.Svc.SyncNodeApps(r.Context(), nodeID)
	writeJSON(w, http.StatusCreated, resp)
}

func (s *Server) handleUpdateAppSettings(w http.ResponseWriter, r *http.Request) {
	nodeID := chi.URLParam(r, "nodeID")
	appID := chi.URLParam(r, "appID")
	var req protocol.UpdateAppSettingsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	var resp protocol.UpdateAppSettingsResponse
	agentPath := fmt.Sprintf("/agent/v1/apps/%s/settings", url.PathEscape(appID))
	if err := s.Svc.ProxyJSON(r.Context(), nodeID, http.MethodPatch, agentPath, req, &resp); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	detailBytes, _ := json.Marshal(req)
	op := UserFromContext(r.Context())
	_ = s.Svc.Store.WriteAuditLog(store.AuditLog{
		OperatorID:   op.ID,
		OperatorName: op.Username,
		Action:       "app.settings.update",
		TargetType:   "app",
		TargetID:     nodeID + "/" + appID,
		DetailJSON:   string(detailBytes),
		IPAddr:       clientIP(r),
	})
	s.Svc.Hub.PatchAppSettings(nodeID, appID, resp.MultiInstance, resp.Name)
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleBootstrapNode(w http.ResponseWriter, r *http.Request) {
	nodeID := chi.URLParam(r, "nodeID")
	var req protocol.BootstrapNodeRequest
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid bootstrap request")
		return
	}
	task, err := s.Svc.StartBootstrapNode(r.Context(), nodeID, req, UserFromContext(r.Context()), clientIP(r))
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, store.ErrNodeAgentTaskRunning) || service.IsAgentInstalledError(err) {
			status = http.StatusConflict
		}
		writeErr(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{
		"task_id": task.ID,
		"task":    task,
	})
}

func (s *Server) handleInstanceAction(w http.ResponseWriter, r *http.Request) {
	nodeID := chi.URLParam(r, "nodeID")
	appID := chi.URLParam(r, "appID")
	instID := chi.URLParam(r, "instID")
	action := chi.URLParam(r, "action")
	switch action {
	case "start", "stop", "restart", "recreate":
	default:
		writeErr(w, http.StatusNotFound, "unknown action")
		return
	}
	if action != "stop" && s.rejectIfMaintenance(w, nodeID) {
		return
	}
	var req protocol.ActionRequest
	_ = json.NewDecoder(r.Body).Decode(&req)
	syncExec := r.URL.Query().Get("sync") == "true"

	task, err := s.Svc.RunInstanceAction(r.Context(), nodeID, appID, instID, action, req, UserFromContext(r.Context()), clientIP(r), syncExec)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error(), "task": task})
		return
	}
	status := http.StatusAccepted
	if syncExec {
		status = http.StatusOK
	}
	writeJSON(w, status, task)
}

func (s *Server) handleUpdateConfig(w http.ResponseWriter, r *http.Request) {
	nodeID := chi.URLParam(r, "nodeID")
	appID := chi.URLParam(r, "appID")
	instID := chi.URLParam(r, "instID")
	var req protocol.UpdateConfigRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	if req.Apply && s.rejectIfMaintenance(w, nodeID) {
		return
	}
	var resp protocol.UpdateConfigResponse
	agentPath := fmt.Sprintf("/agent/v1/apps/%s/instances/%s/config", url.PathEscape(appID), url.PathEscape(instID))
	if err := s.Svc.ProxyJSON(r.Context(), nodeID, http.MethodPatch, agentPath, req, &resp); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}

	secretKeys := s.Svc.AppSecretEnvKeys(nodeID, appID)
	resp.EnvMasked = manifest.MaskEnvKeys(resp.EnvMasked, secretKeys)
	if resp.SnapshotEnvMasked != nil {
		resp.SnapshotEnvMasked = manifest.MaskEnvKeys(resp.SnapshotEnvMasked, secretKeys)
	}
	op := UserFromContext(r.Context())
	maskedDetail, _ := json.Marshal(manifest.MaskEnvKeys(req.Updates, secretKeys))
	_ = s.Svc.Store.WriteAuditLog(store.AuditLog{
		OperatorID:   op.ID,
		OperatorName: op.Username,
		Action:       "app.config.update",
		TargetType:   "instance",
		TargetID:     fmt.Sprintf("%s/%s#%s", nodeID, appID, instID),
		DetailJSON:   string(maskedDetail),
		IPAddr:       clientIP(r),
	})
	if resp.SnapshotTag != "" {
		revEnv := resp.SnapshotEnvMasked
		if len(revEnv) == 0 {
			revEnv = resp.EnvMasked
		}
		envJSON, _ := json.Marshal(revEnv)
		_ = s.Svc.Store.CreateRevision(store.ConfigRevision{
			NodeID:      nodeID,
			AppID:       appID,
			RevisionTag: resp.SnapshotTag,
			Version:     revEnv["SVC_VERSION"],
			EnvMasked:   string(envJSON),
			ComposeYAML: "",
			OperatorID:  op.ID,
			Note:        req.Note,
		})
	}
	s.Svc.SyncNodeApps(r.Context(), nodeID)
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleCreateInstance(w http.ResponseWriter, r *http.Request) {
	nodeID := chi.URLParam(r, "nodeID")
	if s.rejectIfMaintenance(w, nodeID) {
		return
	}
	appID := chi.URLParam(r, "appID")
	var req protocol.CreateInstanceRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	var resp protocol.InstanceSummary
	agentPath := fmt.Sprintf("/agent/v1/apps/%s/instances", url.PathEscape(appID))
	if err := s.Svc.ProxyJSON(r.Context(), nodeID, http.MethodPost, agentPath, req, &resp); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	resp.EnvMasked = manifest.MaskEnvKeys(resp.EnvMasked, s.Svc.AppSecretEnvKeys(nodeID, appID))
	op := UserFromContext(r.Context())
	_ = s.Svc.Store.WriteAuditLog(store.AuditLog{
		OperatorID:   op.ID,
		OperatorName: op.Username,
		Action:       "app.instance.create",
		TargetType:   "instance",
		TargetID:     fmt.Sprintf("%s/%s#%s", nodeID, appID, resp.InstanceID),
		IPAddr:       clientIP(r),
	})
	s.Svc.SyncNodeApps(r.Context(), nodeID)
	writeJSON(w, http.StatusCreated, resp)
}

func (s *Server) handleDeleteInstance(w http.ResponseWriter, r *http.Request) {
	nodeID := chi.URLParam(r, "nodeID")
	appID := chi.URLParam(r, "appID")
	instID := chi.URLParam(r, "instID")
	agentPath := fmt.Sprintf("/agent/v1/apps/%s/instances/%s", url.PathEscape(appID), url.PathEscape(instID))
	if err := s.Svc.ProxyJSON(r.Context(), nodeID, http.MethodDelete, agentPath, nil, nil); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	op := UserFromContext(r.Context())
	_ = s.Svc.Store.WriteAuditLog(store.AuditLog{
		OperatorID:   op.ID,
		OperatorName: op.Username,
		Action:       "app.instance.delete",
		TargetType:   "instance",
		TargetID:     fmt.Sprintf("%s/%s#%s", nodeID, appID, instID),
		IPAddr:       clientIP(r),
	})
	s.Svc.SyncNodeApps(r.Context(), nodeID)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleInstanceLogs(w http.ResponseWriter, r *http.Request) {
	nodeID := chi.URLParam(r, "nodeID")
	appID := chi.URLParam(r, "appID")
	instID := chi.URLParam(r, "instID")
	tail := r.URL.Query().Get("tail")
	follow := r.URL.Query().Get("follow") != "false"
	w.Header().Set("X-Accel-Buffering", "no")
	if err := s.Svc.StreamInstanceLogs(r.Context(), nodeID, appID, instID, tail, follow, w); err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
	}
}

func (s *Server) handleListRevisions(w http.ResponseWriter, r *http.Request) {
	nodeID := chi.URLParam(r, "nodeID")
	appID := chi.URLParam(r, "appID")
	var list []protocol.RevisionInfo
	agentPath := fmt.Sprintf("/agent/v1/apps/%s/revisions", url.PathEscape(appID))
	if err := s.Svc.ProxyJSON(r.Context(), nodeID, http.MethodGet, agentPath, nil, &list); err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	secretKeys := s.Svc.AppSecretEnvKeys(nodeID, appID)
	for i := range list {
		if list[i].EnvMasked != nil {
			list[i].EnvMasked = manifest.MaskEnvKeys(list[i].EnvMasked, secretKeys)
		}
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleRollback(w http.ResponseWriter, r *http.Request) {
	nodeID := chi.URLParam(r, "nodeID")
	if s.rejectIfMaintenance(w, nodeID) {
		return
	}
	appID := chi.URLParam(r, "appID")
	var req protocol.RollbackRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	if r.URL.Query().Get("async") == "true" {
		task, err := s.Svc.RunRollbackTask(nodeID, appID, req, UserFromContext(r.Context()), clientIP(r))
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusAccepted, task)
		return
	}
	var resp protocol.ActionResponse
	agentPath := fmt.Sprintf("/agent/v1/apps/%s/rollback", url.PathEscape(appID))
	if err := s.Svc.ProxyJSON(r.Context(), nodeID, http.MethodPost, agentPath, req, &resp); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	op := UserFromContext(r.Context())
	_ = s.Svc.Store.WriteAuditLog(store.AuditLog{
		OperatorID:   op.ID,
		OperatorName: op.Username,
		Action:       "app.rollback",
		TargetType:   "app",
		TargetID:     fmt.Sprintf("%s/%s", nodeID, appID),
		DetailJSON:   fmt.Sprintf(`{"revision":%q}`, req.Revision),
		IPAddr:       clientIP(r),
	})
	s.Svc.SyncNodeApps(r.Context(), nodeID)
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleListArchives(w http.ResponseWriter, r *http.Request) {
	nodeID := chi.URLParam(r, "nodeID")
	var list []protocol.ArchivedAppInfo
	if err := s.Svc.ProxyJSON(r.Context(), nodeID, http.MethodGet, "/agent/v1/archives", nil, &list); err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	if list == nil {
		list = []protocol.ArchivedAppInfo{}
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleArchiveApp(w http.ResponseWriter, r *http.Request) {
	nodeID := chi.URLParam(r, "nodeID")
	appID := chi.URLParam(r, "appID")
	var req protocol.ArchiveAppRequest
	_ = json.NewDecoder(r.Body).Decode(&req)
	var resp protocol.ArchiveAppResponse
	agentPath := fmt.Sprintf("/agent/v1/apps/%s/archive", url.PathEscape(appID))
	if err := s.Svc.ProxyJSON(r.Context(), nodeID, http.MethodPost, agentPath, req, &resp); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	op := UserFromContext(r.Context())
	detailBytes, _ := json.Marshal(map[string]any{
		"archive_id":   resp.ArchiveID,
		"stop_running": req.StopRunning,
		"note":         req.Note,
	})
	_ = s.Svc.Store.WriteAuditLog(store.AuditLog{
		OperatorID:   op.ID,
		OperatorName: op.Username,
		Action:       "app.archive",
		TargetType:   "app",
		TargetID:     fmt.Sprintf("%s/%s", nodeID, appID),
		DetailJSON:   string(detailBytes),
		IPAddr:       clientIP(r),
	})
	s.Svc.SyncNodeApps(r.Context(), nodeID)
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleRestoreArchive(w http.ResponseWriter, r *http.Request) {
	nodeID := chi.URLParam(r, "nodeID")
	if s.rejectIfMaintenance(w, nodeID) {
		return
	}
	archiveID := chi.URLParam(r, "archiveID")
	var resp protocol.ActionResponse
	agentPath := fmt.Sprintf("/agent/v1/archives/%s/restore", url.PathEscape(archiveID))
	if err := s.Svc.ProxyJSON(r.Context(), nodeID, http.MethodPost, agentPath, nil, &resp); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	op := UserFromContext(r.Context())
	_ = s.Svc.Store.WriteAuditLog(store.AuditLog{
		OperatorID:   op.ID,
		OperatorName: op.Username,
		Action:       "app.archive.restore",
		TargetType:   "archive",
		TargetID:     fmt.Sprintf("%s/%s", nodeID, archiveID),
		IPAddr:       clientIP(r),
	})
	s.Svc.SyncNodeApps(r.Context(), nodeID)
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleListTemplates(w http.ResponseWriter, r *http.Request) {
	list, err := s.Svc.ListTemplates()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleDownloadSkillZip(w http.ResponseWriter, r *http.Request) {
	data, err := serverassets.BuildSkillZip()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="alcorops-model-deploy.zip"`)
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (s *Server) handleUpgradeNodeAgent(w http.ResponseWriter, r *http.Request) {
	nodeID := chi.URLParam(r, "nodeID")
	op := UserFromContext(r.Context())
	task, err := s.Svc.StartAgentUpgrade(r.Context(), nodeID, op, clientIP(r))
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, service.ErrUpgradeConflict) || errors.Is(err, store.ErrNodeAgentTaskRunning) {
			status = http.StatusConflict
		} else if strings.Contains(strings.ToLower(err.Error()), "not found") && !strings.Contains(strings.ToLower(err.Error()), "binary") {
			status = http.StatusNotFound
		}
		writeErr(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{
		"task_id": task.ID,
		"task":    task,
	})
}

func (s *Server) handleDownloadAgentBinary(w http.ResponseWriter, r *http.Request) {
	arch := strings.TrimSpace(r.URL.Query().Get("arch"))
	if arch == "" {
		arch = "amd64"
	}
	binPath, filename, err := s.Svc.ResolveAgentBinaryForDownload(arch)
	if err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	if _, statErr := os.Stat(binPath); statErr != nil {
		writeErr(w, http.StatusNotFound, statErr.Error())
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	http.ServeFile(w, r, binPath)
}

func (s *Server) handleListTasks(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	tasks, err := s.Svc.Store.ListTasks(r.URL.Query().Get("node"), limit)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, tasks)
}

func (s *Server) handleGetTask(w http.ResponseWriter, r *http.Request) {
	task, err := s.Svc.Store.GetTask(chi.URLParam(r, "taskID"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "task not found")
		return
	}
	writeJSON(w, http.StatusOK, task)
}

func (s *Server) handleListAuditLogs(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	logs, err := s.Svc.Store.ListAuditLogs(limit)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, logs)
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
