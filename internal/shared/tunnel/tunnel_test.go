package tunnel

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestYamuxBidirectionalRESTAndSSE(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	serverSessionCh := make(chan *http.Client, 1)
	heartbeatCh := make(chan string, 1)

	wsServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		sess, err := NewClientSession(ws)
		if err != nil {
			_ = ws.Close()
			return
		}
		mux := http.NewServeMux()
		mux.HandleFunc("/internal/heartbeat", func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			heartbeatCh <- string(body)
			w.WriteHeader(http.StatusOK)
		})
		go func() {
			_ = http.Serve(sess, mux)
		}()
		serverSessionCh <- NewHTTPClient(sess, 0)
	}))
	defer wsServer.Close()

	wsURL := "ws" + strings.TrimPrefix(wsServer.URL, "http")
	wsConn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial ws: %v", err)
	}
	agentSess, err := NewServerSession(wsConn)
	if err != nil {
		t.Fatalf("agent yamux session: %v", err)
	}
	defer agentSess.Close()

	agentMux := http.NewServeMux()
	agentMux.HandleFunc("/agent/v1/ping", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"pong":true}`))
	})
	agentMux.HandleFunc("/agent/v1/sse", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher := w.(http.Flusher)
		for i := 1; i <= 3; i++ {
			_, _ = fmt.Fprintf(w, "data: line-%d\n\n", i)
			flusher.Flush()
		}
	})
	go func() {
		_ = http.Serve(agentSess, agentMux)
	}()

	// 1. Agent -> Server heartbeat over reverse yamux stream
	agentClient := NewHTTPClient(agentSess, 5*time.Second)
	resp, err := agentClient.Post("http://control-plane/internal/heartbeat", "application/json", strings.NewReader(`{"node":"scgpu"}`))
	if err != nil {
		t.Fatalf("agent heartbeat post: %v", err)
	}
	_ = resp.Body.Close()

	select {
	case hb := <-heartbeatCh:
		if hb != `{"node":"scgpu"}` {
			t.Fatalf("unexpected heartbeat body: %s", hb)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for heartbeat")
	}

	// 2. Server -> Agent REST + SSE over forward yamux stream
	var serverClient *http.Client
	select {
	case serverClient = <-serverSessionCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for server client")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://agent/agent/v1/ping", nil)
	pingResp, err := serverClient.Do(req)
	if err != nil {
		t.Fatalf("ping over yamux: %v", err)
	}
	pingBody, _ := io.ReadAll(pingResp.Body)
	_ = pingResp.Body.Close()
	if string(pingBody) != `{"pong":true}` {
		t.Fatalf("unexpected ping body: %s", string(pingBody))
	}

	sseReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://agent/agent/v1/sse", nil)
	sseResp, err := serverClient.Do(sseReq)
	if err != nil {
		t.Fatalf("sse over yamux: %v", err)
	}
	defer sseResp.Body.Close()
	var lines []string
	sc := bufio.NewScanner(sseResp.Body)
	for sc.Scan() {
		if strings.HasPrefix(sc.Text(), "data: ") {
			lines = append(lines, sc.Text())
		}
	}
	if len(lines) != 3 || lines[2] != "data: line-3" {
		t.Fatalf("unexpected sse lines: %#v", lines)
	}
}
