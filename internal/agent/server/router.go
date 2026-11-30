package server

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/alcorops/alcorops/internal/agent/apps"
	"github.com/alcorops/alcorops/internal/agent/bench"
	"github.com/alcorops/alcorops/internal/shared/protocol"
	"github.com/alcorops/alcorops/internal/shared/version"
)

func NewRouter(mgr *apps.Manager, benchRunner *bench.Runner) http.Handler {
	return NewRouterWithUpgrader(mgr, benchRunner, nil)
}

// NewRouterWithUpgrader mounts the agent HTTP routes using the supplied SelfUpgrader.
func NewRouterWithUpgrader(mgr *apps.Manager, benchRunner *bench.Runner, upgrader *SelfUpgrader) http.Handler {
	r := chi.NewRouter()

	r.Get("/agent/v1/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{
			"status":  "ok",
			"version": version.Version,
		})
	})

	if upgrader != nil {
		r.Post("/agent/v1/self-upgrade", upgrader.HandleSelfUpgrade)
		r.Post("/agent/v1/self-upgrade/commit", upgrader.HandleUpgradeCommit)
	}

	r.Get("/agent/v1/hardware", func(w http.ResponseWriter, r *http.Request) {
		snap, err := mgr.HardwareWithOwners(r.Context())
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, snap)
	})

	r.Get("/agent/v1/models", func(w http.ResponseWriter, r *http.Request) {
		list, err := mgr.ListModels()
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, list)
	})

	r.Get("/agent/v1/images", func(w http.ResponseWriter, r *http.Request) {
		if mgr.Docker == nil {
			writeJSON(w, http.StatusOK, []protocol.DockerImageInfo{})
			return
		}
		list, err := mgr.Docker.ListImages(r.Context())
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, list)
	})

	r.Get("/agent/v1/apps", func(w http.ResponseWriter, r *http.Request) {
		list, err := mgr.DiscoverApps(r.Context())
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, list)
	})

	r.Post("/agent/v1/preflight/deploy", func(w http.ResponseWriter, r *http.Request) {
		var req protocol.DeployAppRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, mgr.PreflightDeploy(r.Context(), req))
	})

	r.Post("/agent/v1/apps", func(w http.ResponseWriter, r *http.Request) {
		var req protocol.DeployAppRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		resp, err := mgr.DeployApp(r.Context(), req)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusCreated, resp)
	})

	r.Patch("/agent/v1/apps/{appID}/settings", func(w http.ResponseWriter, r *http.Request) {
		var req protocol.UpdateAppSettingsRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		resp, err := mgr.UpdateAppSettings(r.Context(), chi.URLParam(r, "appID"), req)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, resp)
	})

	r.Get("/agent/v1/apps/{appID}/instances/{instID}/validate", func(w http.ResponseWriter, r *http.Request) {
		res := mgr.ValidateInstance(r.Context(), chi.URLParam(r, "appID"), chi.URLParam(r, "instID"))
		writeJSON(w, http.StatusOK, res)
	})

	r.Post("/agent/v1/apps/{appID}/instances/{instID}/preflight", func(w http.ResponseWriter, r *http.Request) {
		var req protocol.InstancePreflightRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		res := mgr.PreflightInstance(r.Context(), chi.URLParam(r, "appID"), chi.URLParam(r, "instID"), req)
		writeJSON(w, http.StatusOK, res)
	})

	r.Post("/agent/v1/apps/{appID}/instances/{instID}/{action}", func(w http.ResponseWriter, r *http.Request) {
		appID := chi.URLParam(r, "appID")
		instID := chi.URLParam(r, "instID")
		action := chi.URLParam(r, "action")
		var req protocol.ActionRequest
		_ = json.NewDecoder(r.Body).Decode(&req)

		var (
			resp protocol.ActionResponse
			err  error
		)
		switch action {
		case "start":
			resp, err = mgr.Start(r.Context(), appID, instID, req)
		case "stop":
			resp, err = mgr.Stop(r.Context(), appID, instID, req)
		case "restart":
			resp, err = mgr.Restart(r.Context(), appID, instID, req)
		case "recreate":
			resp, err = mgr.Recreate(r.Context(), appID, instID, req)
		default:
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, resp)
	})

	r.Patch("/agent/v1/apps/{appID}/instances/{instID}/config", func(w http.ResponseWriter, r *http.Request) {
		var req protocol.UpdateConfigRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		resp, err := mgr.UpdateConfig(r.Context(), chi.URLParam(r, "appID"), chi.URLParam(r, "instID"), req)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, resp)
	})

	r.Post("/agent/v1/apps/{appID}/instances", func(w http.ResponseWriter, r *http.Request) {
		var req protocol.CreateInstanceRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		resp, err := mgr.CreateInstance(r.Context(), chi.URLParam(r, "appID"), req)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusCreated, resp)
	})

	r.Delete("/agent/v1/apps/{appID}/instances/{instID}", func(w http.ResponseWriter, r *http.Request) {
		if err := mgr.DeleteInstance(r.Context(), chi.URLParam(r, "appID"), chi.URLParam(r, "instID")); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	})

	r.Get("/agent/v1/apps/{appID}/instances/{instID}/logs", func(w http.ResponseWriter, r *http.Request) {
		tail := r.URL.Query().Get("tail")
		if tail == "" {
			tail = "200"
		}
		follow := r.URL.Query().Get("follow") != "false"
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		w.Header().Set("X-Accel-Buffering", "no")
		flusher, _ := w.(http.Flusher)
		if flusher != nil {
			flusher.Flush()
		}
		_ = mgr.StreamInstanceLogs(r.Context(), chi.URLParam(r, "appID"), chi.URLParam(r, "instID"), tail, follow, w, flusher)
	})

	r.Get("/agent/v1/apps/{appID}/revisions", func(w http.ResponseWriter, r *http.Request) {
		list, err := mgr.ListRevisions(chi.URLParam(r, "appID"))
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, list)
	})

	r.Post("/agent/v1/apps/{appID}/rollback/preflight", func(w http.ResponseWriter, r *http.Request) {
		var req protocol.RollbackRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		res := mgr.PreflightRollback(r.Context(), chi.URLParam(r, "appID"), req)
		writeJSON(w, http.StatusOK, res)
	})

	r.Post("/agent/v1/apps/{appID}/rollback", func(w http.ResponseWriter, r *http.Request) {
		var req protocol.RollbackRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		resp, err := mgr.Rollback(r.Context(), chi.URLParam(r, "appID"), req)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, resp)
	})

	r.Get("/agent/v1/archives", func(w http.ResponseWriter, r *http.Request) {
		list, err := mgr.ListArchives()
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, list)
	})

	r.Post("/agent/v1/apps/{appID}/archive", func(w http.ResponseWriter, r *http.Request) {
		var req protocol.ArchiveAppRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		resp, err := mgr.ArchiveApp(r.Context(), chi.URLParam(r, "appID"), req)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, resp)
	})

	r.Post("/agent/v1/archives/{archiveID}/restore", func(w http.ResponseWriter, r *http.Request) {
		resp, err := mgr.RestoreArchive(r.Context(), chi.URLParam(r, "archiveID"))
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, resp)
	})

	if benchRunner != nil {
		r.Get("/agent/v1/bench/presets", func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusOK, benchRunner.PresetsInfo(r.Context()))
		})

		r.Post("/agent/v1/bench/runs", func(w http.ResponseWriter, r *http.Request) {
			var req protocol.AgentBenchStartRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				writeErr(w, http.StatusBadRequest, err)
				return
			}
			resp, err := benchRunner.Start(r.Context(), req)
			if err != nil {
				if errors.Is(err, bench.ErrBusy) {
					writeErr(w, http.StatusConflict, err)
					return
				}
				writeErr(w, http.StatusBadRequest, err)
				return
			}
			writeJSON(w, http.StatusAccepted, resp)
		})

		r.Get("/agent/v1/bench/runs/{runID}", func(w http.ResponseWriter, r *http.Request) {
			detail, err := benchRunner.GetRun(chi.URLParam(r, "runID"))
			if err != nil {
				if errors.Is(err, bench.ErrNotFound) {
					writeErr(w, http.StatusNotFound, err)
					return
				}
				writeErr(w, http.StatusInternalServerError, err)
				return
			}
			writeJSON(w, http.StatusOK, detail)
		})

		r.Get("/agent/v1/bench/runs/{runID}/stream", func(w http.ResponseWriter, r *http.Request) {
			runID := chi.URLParam(r, "runID")
			if _, err := benchRunner.GetRun(runID); err != nil {
				if errors.Is(err, bench.ErrNotFound) {
					writeErr(w, http.StatusNotFound, err)
					return
				}
				writeErr(w, http.StatusInternalServerError, err)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("Cache-Control", "no-cache")
			w.Header().Set("Connection", "keep-alive")
			w.Header().Set("X-Accel-Buffering", "no")
			flusher, _ := w.(http.Flusher)
			if flusher != nil {
				flusher.Flush()
			}
			_ = benchRunner.Stream(r.Context(), runID, w, flusher)
		})

		r.Post("/agent/v1/bench/runs/{runID}/cancel", func(w http.ResponseWriter, r *http.Request) {
			if err := benchRunner.Cancel(chi.URLParam(r, "runID")); err != nil {
				if errors.Is(err, bench.ErrNotFound) {
					writeErr(w, http.StatusNotFound, err)
					return
				}
				writeErr(w, http.StatusBadRequest, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		})
	}

	return r
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]string{"error": err.Error()})
}
