package docker

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/client"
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
