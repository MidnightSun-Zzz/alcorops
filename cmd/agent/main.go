package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"runtime"
	"syscall"
	"time"

	"github.com/gorilla/websocket"

	"github.com/alcorops/alcorops/internal/agent/accel"
	"github.com/alcorops/alcorops/internal/agent/apps"
	"github.com/alcorops/alcorops/internal/agent/bench"
	agentdocker "github.com/alcorops/alcorops/internal/agent/docker"
	agentserver "github.com/alcorops/alcorops/internal/agent/server"
	"github.com/alcorops/alcorops/internal/shared/protocol"
	"github.com/alcorops/alcorops/internal/shared/tunnel"
	"github.com/alcorops/alcorops/internal/shared/version"
)

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func main() {
	defaultHost, _ := os.Hostname()
	serverURL := flag.String("server", envOr("ALCOROPS_SERVER_URL", "ws://127.0.0.1:8080/api/v1/agent/connect"), "Control plane WebSocket URL")
	nodeID := flag.String("node-id", envOr("ALCOROPS_NODE_ID", defaultHost), "Node ID registered in control plane")
	token := flag.String("token", envOr("ALCOROPS_AGENT_TOKEN", ""), "Agent bearer authentication token")
	appsRoot := flag.String("apps-root", envOr("ALCOROPS_APPS_ROOT", "/data/ai/apps"), "Managed apps root directory")
	modelsRoot := flag.String("models-root", envOr("ALCOROPS_MODELS_ROOT", "/data/ai/models"), "Model weights root directory")
	benchRoot := flag.String("bench-root", envOr("ALCOROPS_BENCH_ROOT", "/data/ai/bench"), "EvalScope benchmark root directory")
	hbInterval := flag.Duration("heartbeat-interval", 5*time.Second, "Heartbeat interval")
	showVersion := flag.Bool("version", false, "Print version and exit")
	flag.Parse()

	if *showVersion {
		fmt.Println(version.Version)
		return
	}

	if *token == "" {
		log.Fatal("agent token is required (--token or ALCOROPS_AGENT_TOKEN)")
	}

	dockerCli, err := agentdocker.NewClient()
	if err != nil {
		log.Fatalf("failed to initialize docker client: %v", err)
	}
	defer dockerCli.Close()

	prober := accel.AutoDetect()
	mgr := apps.NewManager(*appsRoot, *modelsRoot, dockerCli, prober)
	benchRunner := bench.NewRunner(*benchRoot, mgr)
	var upgrader *agentserver.SelfUpgrader
	if endpoint, err := url.Parse(*serverURL); err == nil && endpoint.Scheme == "wss" && agentserver.SupportsManagedUpgrade() {
		upgrader = agentserver.NewSelfUpgrader()
	}
	router := agentserver.NewRouterWithUpgrader(mgr, benchRunner, upgrader)
	upgradeID := ""
	if upgrader != nil {
		upgradeID = upgrader.StartupUpgradeID()
	}

	log.Printf("alcorops-agent %s starting (node_id=%s, accel=%s, apps=%s, server=%s)",
		version.Version, *nodeID, prober.Type(), *appsRoot, *serverURL)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	backoff := time.Second
	for {
		if ctx.Err() != nil {
			log.Println("alcorops-agent shutting down")
			return
		}
		err := runSession(ctx, *serverURL, *nodeID, *token, *benchRoot, *hbInterval, mgr, router, upgrader != nil, upgradeID)
		if ctx.Err() != nil {
			log.Println("alcorops-agent stopped")
			return
		}
		log.Printf("tunnel disconnected: %v (reconnecting in %s)", err, backoff)
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		if backoff < 15*time.Second {
			backoff *= 2
			if backoff > 15*time.Second {
				backoff = 15 * time.Second
			}
		}
	}
}

func runSession(
	ctx context.Context,
	serverURL, nodeID, token, benchRoot string,
	hbInterval time.Duration,
	mgr *apps.Manager,
	router http.Handler,
	canUpgrade bool, upgradeID string,
) error {
	header := http.Header{}
	header.Set("Authorization", "Bearer "+token)
	header.Set("X-Node-ID", nodeID)
	header.Set("X-Agent-Version", version.Version)

	dialer := websocket.Dialer{
		HandshakeTimeout: 15 * time.Second,
	}
	wsConn, resp, err := dialer.DialContext(ctx, serverURL, header)
	if err != nil {
		if resp != nil {
			log.Printf("websocket dial rejected with HTTP %d", resp.StatusCode)
		}
		return err
	}

	sess, err := tunnel.NewServerSession(wsConn)
	if err != nil {
		_ = wsConn.Close()
		return err
	}
	defer sess.Close()

	log.Printf("connected to control plane %s as node %s", serverURL, nodeID)

	sessCtx, cancelSess := context.WithCancel(ctx)
	defer cancelSess()

	go func() {
		<-sessCtx.Done()
		_ = sess.Close()
	}()

	// Periodic heartbeat loop back to control plane over the same yamux session
	hbClient := tunnel.NewHTTPClient(sess, 10*time.Second)
	go func() {
		sendHeartbeat(sessCtx, hbClient, nodeID, benchRoot, mgr, canUpgrade, upgradeID)
		ticker := time.NewTicker(hbInterval)
		defer ticker.Stop()
		for {
			select {
			case <-sessCtx.Done():
				return
			case <-ticker.C:
				sendHeartbeat(sessCtx, hbClient, nodeID, benchRoot, mgr, canUpgrade, upgradeID)
			}
		}
	}()

	httpSrv := &http.Server{Handler: router}
	return httpSrv.Serve(sess)
}

func sendHeartbeat(ctx context.Context, cli *http.Client, nodeID, benchRoot string, mgr *apps.Manager, canUpgrade bool, upgradeID string) {
	hbCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()

	host, _ := os.Hostname()
	hw, appList, hwErr, appErr := mgr.CollectHeartbeat(hbCtx)
	if hwErr != nil {
		log.Printf("heartbeat hardware probe error: %v", hwErr)
	}
	if appErr != nil {
		log.Printf("heartbeat app discovery error: %v", appErr)
	}
	for i := range appList {
		appList[i].NodeID = nodeID
	}

	payload := protocol.HeartbeatPayload{
		NodeID:         nodeID,
		AgentVersion:   version.Version,
		AgentBuildTime: version.BuildTime,
		TunnelUpgrade:  canUpgrade,
		UpgradeID:      upgradeID,
		Arch:           runtime.GOARCH,
		Hostname:       host,
		AppsRoot:       mgr.AppsRoot,
		ModelsRoot:     mgr.ModelsRoot,
		BenchRoot:      benchRoot,
		Timestamp:      time.Now().UTC(),
		Hardware:       hw,
		Apps:           appList,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return
	}
	req, err := http.NewRequestWithContext(hbCtx, http.MethodPost, "http://control-plane/internal/heartbeat", bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := cli.Do(req)
	if err != nil {
		log.Printf("heartbeat send error: %v", err)
		return
	}
	_ = resp.Body.Close()
}
