package tunnel

import (
	"context"
	"io"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/hashicorp/yamux"
)

// WSNetConn adapts a gorilla/websocket.Conn to net.Conn so yamux can multiplex streams over it.
type WSNetConn struct {
	ws      *websocket.Conn
	readMu  sync.Mutex
	writeMu sync.Mutex
	reader  io.Reader
}

func NewWSNetConn(ws *websocket.Conn) *WSNetConn {
	return &WSNetConn{ws: ws}
}

func (c *WSNetConn) Read(p []byte) (int, error) {
	c.readMu.Lock()
	defer c.readMu.Unlock()

	for {
		if c.reader == nil {
			msgType, r, err := c.ws.NextReader()
			if err != nil {
				return 0, err
			}
			if msgType != websocket.BinaryMessage && msgType != websocket.TextMessage {
				continue
			}
			c.reader = r
		}
		n, err := c.reader.Read(p)
		if err == io.EOF {
			c.reader = nil
			if n > 0 {
				return n, nil
			}
			continue
		}
		return n, err
	}
}

func (c *WSNetConn) Write(p []byte) (int, error) {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	w, err := c.ws.NextWriter(websocket.BinaryMessage)
	if err != nil {
		return 0, err
	}
	n, err := w.Write(p)
	closeErr := w.Close()
	if err != nil {
		return n, err
	}
	if closeErr != nil {
		return n, closeErr
	}
	return n, nil
}

func (c *WSNetConn) Close() error {
	return c.ws.Close()
}

func (c *WSNetConn) LocalAddr() net.Addr {
	return c.ws.LocalAddr()
}

func (c *WSNetConn) RemoteAddr() net.Addr {
	return c.ws.RemoteAddr()
}

func (c *WSNetConn) SetDeadline(t time.Time) error {
	if err := c.ws.SetReadDeadline(t); err != nil {
		return err
	}
	return c.ws.SetWriteDeadline(t)
}

func (c *WSNetConn) SetReadDeadline(t time.Time) error {
	return c.ws.SetReadDeadline(t)
}

func (c *WSNetConn) SetWriteDeadline(t time.Time) error {
	return c.ws.SetWriteDeadline(t)
}

// DefaultYamuxConfig returns a yamux config tuned for long-lived WAN/LAN agent tunnels
// including SSE streams and long model-loading requests.
func DefaultYamuxConfig() *yamux.Config {
	cfg := yamux.DefaultConfig()
	cfg.EnableKeepAlive = true
	cfg.KeepAliveInterval = 20 * time.Second
	cfg.ConnectionWriteTimeout = 30 * time.Second
	cfg.StreamCloseTimeout = 2 * time.Minute
	cfg.LogOutput = io.Discard
	return cfg
}

// NewServerSession wraps a WebSocket connection as a yamux server (used by alcorops-agent).
func NewServerSession(ws *websocket.Conn) (*yamux.Session, error) {
	return yamux.Server(NewWSNetConn(ws), DefaultYamuxConfig())
}

// NewClientSession wraps a WebSocket connection as a yamux client (used by alcorops-server).
func NewClientSession(ws *websocket.Conn) (*yamux.Session, error) {
	return yamux.Client(NewWSNetConn(ws), DefaultYamuxConfig())
}

// NewHTTPClient creates an *http.Client that dials streams over an existing yamux.Session.
func NewHTTPClient(session *yamux.Session, timeout time.Duration) *http.Client {
	tr := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return session.Open()
		},
		DisableKeepAlives:     false,
		MaxIdleConns:          16,
		IdleConnTimeout:       60 * time.Second,
		ExpectContinueTimeout: 2 * time.Second,
	}
	return &http.Client{
		Transport: tr,
		Timeout:   timeout,
	}
}
