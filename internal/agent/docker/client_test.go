package docker

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/client"
	"github.com/docker/docker/pkg/stdcopy"
)

func TestInspectAllSkipsNotFoundAndFailsOnServerError(t *testing.T) {
	var secondStatus atomic.Int32
	secondStatus.Store(http.StatusNotFound)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1.41/containers/json":
			_ = json.NewEncoder(w).Encode([]types.Container{
				{ID: "c1", Names: []string{"/svc-1"}},
				{ID: "c2", Names: []string{"/svc-2"}},
			})
		case "/v1.41/containers/c1/json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Id":    "c1",
				"Name":  "/svc-1",
				"State": map[string]any{"Status": "running", "Running": true},
			})
		case "/v1.41/containers/c2/json":
			code := int(secondStatus.Load())
			w.WriteHeader(code)
			if code == http.StatusNotFound {
				_ = json.NewEncoder(w).Encode(map[string]string{"message": "No such container: c2"})
			} else {
				_ = json.NewEncoder(w).Encode(map[string]string{"message": "inspect internal error"})
			}
		default:
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]string{"message": "not found"})
		}
	}))
	defer srv.Close()

	sdkCli, err := client.NewClientWithOpts(client.WithHost(srv.URL), client.WithVersion("1.41"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sdkCli.Close() }()
	cli := NewClientFromDocker(sdkCli)

	// 1. 404 on second container is tolerated (container disappeared between list and inspect)
	got, err := cli.InspectAll(context.Background())
	if err != nil {
		t.Fatalf("expected InspectAll to skip 404 container, got error: %v", err)
	}
	if len(got) != 1 || got["svc-1"].ID != "c1" {
		t.Fatalf("expected only svc-1 in map, got %+v", got)
	}

	// 2. 500 on second container must propagate error instead of skipping
	secondStatus.Store(http.StatusInternalServerError)
	if _, err := cli.InspectAll(context.Background()); err == nil {
		t.Fatal("expected InspectAll to fail when ContainerInspect returns 500")
	}
}

func TestSplitDockerLogTimestamp(t *testing.T) {
	cases := []struct {
		raw      string
		wantTS   string
		wantLine string
	}{
		{
			raw:      "2026-11-30T08:33:05.123456789Z KeyError: '/mp-u_uo67ze'",
			wantTS:   "2026-11-30T08:33:05.123456789Z",
			wantLine: "KeyError: '/mp-u_uo67ze'",
		},
		{
			raw:      "2026-11-30T08:33:05Z   indented traceback line",
			wantTS:   "2026-11-30T08:33:05Z",
			wantLine: "  indented traceback line",
		},
		{
			raw:      "2026-11-30T08:33:05.123456789Z ",
			wantTS:   "2026-11-30T08:33:05.123456789Z",
			wantLine: "",
		},
		{
			raw:      "2026-11-30T08:33:05.123456789Z",
			wantTS:   "2026-11-30T08:33:05.123456789Z",
			wantLine: "",
		},
		{
			raw:      "plain line without timestamp",
			wantTS:   "",
			wantLine: "plain line without timestamp",
		},
	}

	for _, tc := range cases {
		gotTS, gotLine := splitDockerLogTimestamp(tc.raw)
		if gotTS != tc.wantTS || gotLine != tc.wantLine {
			t.Errorf("splitDockerLogTimestamp(%q) = (%q, %q), want (%q, %q)", tc.raw, gotTS, gotLine, tc.wantTS, tc.wantLine)
		}
	}
}

func writeDockerLogFrame(buf *bytes.Buffer, stream stdcopy.StdType, msg string) {
	hdr := make([]byte, 8)
	hdr[0] = byte(stream)
	binary.BigEndian.PutUint32(hdr[4:], uint32(len(msg)))
	buf.Write(hdr)
	buf.WriteString(msg)
}

func TestStreamLogsParsesDockerTimestamps(t *testing.T) {
	var sawTimestamps atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1.41/containers/svc-mux/json":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Id":     "c-mux",
				"Name":   "/svc-mux",
				"Config": map[string]any{"Tty": false},
				"State":  map[string]any{"Status": "exited"},
			})
		case "/v1.41/containers/svc-mux/logs":
			if r.URL.Query().Get("timestamps") == "1" {
				sawTimestamps.Store(true)
			}
			var payload bytes.Buffer
			writeDockerLogFrame(&payload, stdcopy.Stdout, "2026-11-30T08:33:04.100000000Z GET /health 200\n")
			writeDockerLogFrame(&payload, stdcopy.Stderr, "2026-11-30T08:33:05.200000000Z   KeyError: '/mp-1'\n")
			w.Header().Set("Content-Type", "application/vnd.docker.raw-stream")
			_, _ = w.Write(payload.Bytes())
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	sdkCli, err := client.NewClientWithOpts(client.WithHost(srv.URL), client.WithVersion("1.41"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sdkCli.Close() }()
	cli := NewClientFromDocker(sdkCli)

	type rec struct{ stream, ts, line string }
	var mu sync.Mutex
	var got []rec

	if err := cli.StreamLogs(context.Background(), "svc-mux", "200", false, func(stream, ts, line string) {
		mu.Lock()
		got = append(got, rec{stream: stream, ts: ts, line: line})
		mu.Unlock()
	}); err != nil {
		t.Fatalf("StreamLogs failed: %v", err)
	}
	if !sawTimestamps.Load() {
		t.Fatal("expected ContainerLogs request to set timestamps=1")
	}
	if len(got) != 2 {
		t.Fatalf("expected 2 lines, got %+v", got)
	}
	byStream := map[string]rec{}
	for _, r := range got {
		byStream[r.stream] = r
	}
	if r := byStream["stdout"]; r.ts != "2026-11-30T08:33:04.100000000Z" || r.line != "GET /health 200" {
		t.Fatalf("unexpected stdout record: %+v", r)
	}
	if r := byStream["stderr"]; r.ts != "2026-11-30T08:33:05.200000000Z" || r.line != "  KeyError: '/mp-1'" {
		t.Fatalf("unexpected stderr record: %+v", r)
	}
}
