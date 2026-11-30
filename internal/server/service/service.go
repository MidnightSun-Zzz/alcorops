package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
	"gopkg.in/yaml.v3"

	serverassets "github.com/alcorops/alcorops/internal/server"
	"github.com/alcorops/alcorops/internal/server/hub"
	"github.com/alcorops/alcorops/internal/server/store"
	"github.com/alcorops/alcorops/internal/shared/protocol"
)

type inflightAction struct {
	taskID string
	cancel context.CancelFunc
}

type Service struct {
	Store           *store.Store
	Hub             *hub.Hub
	AgentBinaryPath string
	SSHKeyFile      string
	JumpSSHKeyFile  string
	// ProbeNode replaces the real SSH connection check (used by tests).
	ProbeNode     func(context.Context, NodeConnection) (NodeConnectionResult, error)
	secretKey     []byte
	sshSigner     ssh.Signer
	jumpSSHSigner ssh.Signer
	inflightMu    sync.Mutex
	inflight      map[string]inflightAction
	benchMu       sync.Mutex
	benchHubs     map[string]*benchStreamHub
}

func New(st *store.Store, h *hub.Hub) *Service {
	return &Service{
		Store:     st,
		Hub:       h,
		inflight:  make(map[string]inflightAction),
		benchHubs: make(map[string]*benchStreamHub),
	}
}

type NodeOverview struct {
	Node                  store.Node                 `json:"node"`
	Online                bool                       `json:"online"`
	Arch                  string                     `json:"arch,omitempty"`
	AgentTargetVersion    string                     `json:"agent_target_version,omitempty"`
	AgentUpgradeAvailable bool                       `json:"agent_upgrade_available,omitempty"`
	AgentUpdateAvailable  bool                       `json:"agent_update_available,omitempty"`
	TunnelUpgrade         bool                       `json:"tunnel_upgrade,omitempty"`
	Hardware              *protocol.HardwareSnapshot `json:"hardware,omitempty"`
	Apps                  []protocol.AppSummary      `json:"apps"`
}

type ClusterOverview struct {
	Timestamp time.Time      `json:"timestamp"`
	Nodes     []NodeOverview `json:"nodes"`
}

func (s *Service) BuildOverview() (ClusterOverview, error) {
	nodes, err := s.Store.ListNodes()
	if err != nil {
		return ClusterOverview{}, err
	}
	snaps := s.Hub.AllSnapshots()
	out := ClusterOverview{
		Timestamp: time.Now().UTC(),
		Nodes:     make([]NodeOverview, 0, len(nodes)),
	}
	packages := make(map[string]agentPackage)
	getPackage := func(arch string) agentPackage {
		if pkg, ok := packages[arch]; ok {
			return pkg
		}
		pkg, _ := s.resolveAgentPackage(arch)
		packages[arch] = pkg
		return pkg
	}
	for _, n := range nodes {
		online := s.Hub.IsOnline(n.ID)
		if !online && n.Status == "online" {
			n.Status = "offline"
		}
		item := NodeOverview{
			Node:   n,
			Online: online,
			Apps:   []protocol.AppSummary{},
		}
		if snap, ok := snaps[n.ID]; ok {
			item.Arch = snap.Arch
			if current, _, connected := s.Hub.ConnectedHeartbeat(n.ID); connected {
				item.TunnelUpgrade = current.TunnelUpgrade && current.Arch != ""
			}
			hw := snap.Hardware
			item.Hardware = &hw
			if snap.Apps != nil {
				item.Apps = snap.Apps
			}
		}
		snap := snaps[n.ID]
		if snap.AgentVersion == "" {
			snap.AgentVersion = n.AgentVersion
		}
		var target agentPackage
		if item.Arch != "" {
			target = getPackage(item.Arch)
		} else {
			amd64, arm64 := getPackage("amd64"), getPackage("arm64")
			if amd64.version == arm64.version {
				target = amd64
			}
		}
		item.AgentTargetVersion = target.version
		item.AgentUpdateAvailable = !n.AgentUninstalled && target.newerThan(snap)
		_, comparable := compareReleaseVersions(target.version, snap.AgentVersion)
		legacyUpgrade := !item.TunnelUpgrade && snap.AgentBuildTime == "" && !comparable &&
			snap.AgentVersion != "" && target.version != "" && target.version != snap.AgentVersion
		item.AgentUpgradeAvailable = online && !n.AgentUninstalled && (item.AgentUpdateAvailable || legacyUpgrade)
		out.Nodes = append(out.Nodes, item)
	}
	return out, nil
}

func (s *Service) ListApps(nodeFilter, statusFilter, categoryFilter, query string) ([]protocol.AppSummary, error) {
	ov, err := s.BuildOverview()
	if err != nil {
		return nil, err
	}
	q := strings.ToLower(strings.TrimSpace(query))
	var out []protocol.AppSummary
	for _, no := range ov.Nodes {
		if nodeFilter != "" && no.Node.ID != nodeFilter {
			continue
		}
		for _, app := range no.Apps {
			app.NodeID = no.Node.ID
			if categoryFilter != "" && !strings.EqualFold(app.Category, categoryFilter) {
				continue
			}
			if q != "" && !strings.Contains(strings.ToLower(app.ID+" "+app.Name+" "+app.Runtime), q) {
				continue
			}
			if statusFilter != "" {
				matched := false
				for _, inst := range app.Instances {
					if strings.EqualFold(inst.Status, statusFilter) {
						matched = true
						break
					}
				}
				if !matched {
					continue
				}
			}
			out = append(out, app)
		}
	}
	if out == nil {
		out = []protocol.AppSummary{}
	}
	return out, nil
}

func (s *Service) ProxyJSON(ctx context.Context, nodeID, method, agentPath string, reqBody any, respOut any) error {
	var bodyReader io.Reader
	var headers map[string]string
	if reqBody != nil {
		b, err := json.Marshal(reqBody)
		if err != nil {
			return err
		}
		bodyReader = bytes.NewReader(b)
		headers = map[string]string{"Content-Type": "application/json"}
	}
	return s.ProxyRaw(ctx, nodeID, method, agentPath, headers, bodyReader, respOut)
}

// ProxyRaw forwards an HTTP request with an arbitrary body stream (such as a binary upgrade)
// to an agent over the reverse Yamux tunnel and optionally decodes the JSON response.
func (s *Service) ProxyRaw(ctx context.Context, nodeID, method, agentPath string, headers map[string]string, body io.Reader, respOut any) error {
	cli, err := s.Hub.ClientFor(nodeID)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://agent"+agentPath, body)
	if err != nil {
		return err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := cli.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode >= 400 {
		var errDoc struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(raw, &errDoc) == nil && errDoc.Error != "" {
			return fmt.Errorf("%s", errDoc.Error)
		}
		return fmt.Errorf("agent HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	if respOut != nil && len(raw) > 0 {
		return json.Unmarshal(raw, respOut)
	}
	return nil
}

func (s *Service) StreamInstanceLogs(ctx context.Context, nodeID, appID, instID, tail string, follow bool, w http.ResponseWriter) error {
	cli, err := s.Hub.ClientFor(nodeID)
	if err != nil {
		return err
	}
	qs := url.Values{}
	if tail != "" {
		qs.Set("tail", tail)
	}
	if !follow {
		qs.Set("follow", "false")
	} else {
		qs.Set("follow", "true")
	}
	target := fmt.Sprintf("http://agent/agent/v1/apps/%s/instances/%s/logs?%s",
		url.PathEscape(appID), url.PathEscape(instID), qs.Encode())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return err
	}
	resp, err := cli.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		b, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("agent log stream error (%d): %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	if flusher != nil {
		flusher.Flush()
	}

	buf := make([]byte, 4096)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return werr
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
		if rerr != nil {
			if rerr == io.EOF || ctx.Err() != nil {
				return nil
			}
			return rerr
		}
	}
}

func (s *Service) RunInstanceAction(
	ctx context.Context,
	nodeID, appID, instID, action string,
	req protocol.ActionRequest,
	operator *store.User,
	ipAddr string,
	syncExec bool,
) (*store.Task, error) {
	payloadBytes, _ := json.Marshal(req)
	task, err := s.Store.CreateTask(store.Task{
		NodeID:      nodeID,
		AppID:       appID,
		InstanceID:  instID,
		Action:      action,
		Status:      "running",
		PayloadJSON: string(payloadBytes),
		OperatorID:  operator.ID,
	})
	if err != nil {
		return nil, err
	}

	_ = s.Store.WriteAuditLog(store.AuditLog{
		OperatorID:   operator.ID,
		OperatorName: operator.Username,
		Action:       "app." + action,
		TargetType:   "instance",
		TargetID:     fmt.Sprintf("%s/%s#%s", nodeID, appID, instID),
		DetailJSON:   string(payloadBytes),
		IPAddr:       ipAddr,
	})

	instanceKey := fmt.Sprintf("%s/%s#%s", nodeID, appID, instID)

	run := func(runCtx context.Context) error {
		var resp protocol.ActionResponse
		agentPath := fmt.Sprintf("/agent/v1/apps/%s/instances/%s/%s",
			url.PathEscape(appID), url.PathEscape(instID), url.PathEscape(action))
		callErr := s.ProxyJSON(runCtx, nodeID, http.MethodPost, agentPath, req, &resp)
		resBytes, _ := json.Marshal(resp)
		if callErr != nil {
			if runCtx.Err() == context.Canceled {
				_ = s.Store.FinishTask(task.ID, "cancelled", string(resBytes), "cancelled by newer action")
				return callErr
			}
			_ = s.Store.FinishTask(task.ID, "failed", string(resBytes), callErr.Error())
			s.SyncNodeApps(context.Background(), nodeID)
			return callErr
		}
		_ = s.Store.FinishTask(task.ID, "succeeded", string(resBytes), "")
		s.SyncNodeApps(context.Background(), nodeID)
		return nil
	}

	if syncExec {
		if err := run(ctx); err != nil {
			updated, _ := s.Store.GetTask(task.ID)
			return updated, err
		}
		return s.Store.GetTask(task.ID)
	}

	bgCtx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	s.inflightMu.Lock()
	if s.inflight == nil {
		s.inflight = make(map[string]inflightAction)
	}
	if prev, ok := s.inflight[instanceKey]; ok {
		prev.cancel()
	}
	s.inflight[instanceKey] = inflightAction{taskID: task.ID, cancel: cancel}
	s.inflightMu.Unlock()

	go func() {
		defer func() {
			cancel()
			s.inflightMu.Lock()
			if cur, ok := s.inflight[instanceKey]; ok && cur.taskID == task.ID {
				delete(s.inflight, instanceKey)
			}
			s.inflightMu.Unlock()
		}()
		_ = run(bgCtx)
	}()
	return task, nil
}

// AppSecretEnvKeys returns the credential env keys declared by an app's last known manifest.
func (s *Service) AppSecretEnvKeys(nodeID, appID string) []string {
	snap, ok := s.Hub.Snapshot(nodeID)
	if !ok {
		return nil
	}
	for _, app := range snap.Apps {
		if app.ID == appID {
			return app.SecretEnvKeys()
		}
	}
	return nil
}

func (s *Service) SyncNodeApps(ctx context.Context, nodeID string) {
	syncCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var apps []protocol.AppSummary
	if err := s.ProxyJSON(syncCtx, nodeID, http.MethodGet, "/agent/v1/apps", nil, &apps); err != nil {
		return
	}
	s.Hub.UpdateSnapshotApps(nodeID, apps)
}

func (s *Service) ListTemplates() ([]protocol.TemplateInfo, error) {
	fsys := serverassets.TemplatesFS()
	entries, err := fs.ReadDir(fsys, "templates")
	if err != nil {
		return nil, err
	}
	var out []protocol.TemplateInfo
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		base := path.Join("templates", e.Name())
		metaBytes, err := fs.ReadFile(fsys, path.Join(base, "template.yaml"))
		if err != nil {
			continue
		}
		var info protocol.TemplateInfo
		if err := yaml.Unmarshal(metaBytes, &info); err != nil {
			continue
		}
		if b, err := fs.ReadFile(fsys, path.Join(base, "service.yaml")); err == nil {
			info.ServiceYAML = string(b)
		}
		if b, err := fs.ReadFile(fsys, path.Join(base, "compose.yaml")); err == nil {
			info.ComposeYAML = string(b)
		}
		if b, err := fs.ReadFile(fsys, path.Join(base, ".env.example")); err == nil {
			info.EnvExample = string(b)
		}
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}
