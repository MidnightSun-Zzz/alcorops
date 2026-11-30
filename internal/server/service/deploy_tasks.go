package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/alcorops/alcorops/internal/server/store"
	"github.com/alcorops/alcorops/internal/shared/protocol"
)

func plannedDeployInstanceIDs(req protocol.DeployAppRequest) []string {
	instEnvs := req.Instances
	if len(instEnvs) == 0 {
		instEnvs = []map[string]string{req.Env}
	}
	ids := make([]string, 0, len(instEnvs))
	for i, env := range instEnvs {
		id := strings.TrimSpace(env["SVC_INSTANCE_ID"])
		if id == "" {
			id = strconv.Itoa(i + 1)
		}
		ids = append(ids, id)
	}
	return ids
}

func encodeAppTaskProgress(p protocol.AppTaskProgress) string {
	b, _ := json.Marshal(p)
	return string(b)
}

func (s *Service) RunDeployAppTask(
	nodeID string,
	req protocol.DeployAppRequest,
	operator *store.User,
	ipAddr string,
) (*store.Task, error) {
	if strings.TrimSpace(req.AppID) == "" {
		return nil, fmt.Errorf("app_id is required")
	}
	if !s.Hub.IsOnline(nodeID) {
		return nil, fmt.Errorf("node %q is offline", nodeID)
	}

	instIDs := plannedDeployInstanceIDs(req)
	instProgress := make([]protocol.TaskInstanceProgress, 0, len(instIDs))
	for _, instID := range instIDs {
		instProgress = append(instProgress, protocol.TaskInstanceProgress{
			InstanceID: instID,
			Ref:        req.AppID + "#" + instID,
			Status:     "pending",
			Detail:     "等待校验并写入配置",
		})
	}

	progress := protocol.AppTaskProgress{
		Phase:     "preparing",
		Message:   "正在执行离线校验并写入服务配置…",
		Instances: instProgress,
	}

	payloadBytes, _ := json.Marshal(map[string]any{
		"template_id":     req.TemplateID,
		"start":           req.Start,
		"instances_count": len(instIDs),
		"stop_conflicts":  req.StopConflicts,
	})
	task, err := s.Store.CreateTask(store.Task{
		NodeID:      nodeID,
		AppID:       req.AppID,
		InstanceID:  "",
		Action:      "deploy",
		Status:      "running",
		PayloadJSON: string(payloadBytes),
		ResultJSON:  encodeAppTaskProgress(progress),
		OperatorID:  operator.ID,
	})
	if err != nil {
		return nil, err
	}

	_ = s.Store.WriteAuditLog(store.AuditLog{
		OperatorID:   operator.ID,
		OperatorName: operator.Username,
		Action:       "app.deploy",
		TargetType:   "app",
		TargetID:     nodeID + "/" + req.AppID,
		DetailJSON:   string(payloadBytes),
		IPAddr:       ipAddr,
	})

	go func(taskID string, nID string, deployReq protocol.DeployAppRequest, ids []string, prog protocol.AppTaskProgress) {
		bgCtx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
		defer cancel()

		writeReq := deployReq
		writeReq.Start = false
		var writeResp protocol.ActionResponse
		if err := s.ProxyJSON(bgCtx, nID, http.MethodPost, "/agent/v1/apps", writeReq, &writeResp); err != nil {
			prog.Phase = "failed"
			prog.Message = err.Error()
			for i := range prog.Instances {
				prog.Instances[i].Status = "failed"
				prog.Instances[i].Error = err.Error()
			}
			_ = s.Store.FinishTask(taskID, "failed", encodeAppTaskProgress(prog), err.Error())
			s.SyncNodeApps(context.Background(), nID)
			return
		}

		for i := range prog.Instances {
			prog.Instances[i].Status = "config_written"
			prog.Instances[i].Detail = "已通过离线校验并写入配置"
		}

		if !deployReq.Start {
			prog.Phase = "succeeded"
			prog.Message = writeResp.Message
			_ = s.Store.FinishTask(taskID, "succeeded", encodeAppTaskProgress(prog), "")
			s.SyncNodeApps(context.Background(), nID)
			return
		}

		prog.Phase = "starting"
		prog.Message = fmt.Sprintf("配置已写入，正在依次启动 %d 个实例…", len(ids))
		_ = s.Store.UpdateTaskProgress(taskID, encodeAppTaskProgress(prog))
		s.SyncNodeApps(context.Background(), nID)

		readyCount := 0
		for i, instID := range ids {
			prog.Instances[i].Status = "starting"
			prog.Instances[i].Detail = "正在启动容器并等待健康检查…"
			_ = s.Store.UpdateTaskProgress(taskID, encodeAppTaskProgress(prog))

			var startResp protocol.ActionResponse
			agentPath := fmt.Sprintf("/agent/v1/apps/%s/instances/%s/start",
				url.PathEscape(deployReq.AppID), url.PathEscape(instID))
			startErr := s.ProxyJSON(bgCtx, nID, http.MethodPost, agentPath, protocol.ActionRequest{
				NoWait:        deployReq.NoWait,
				StopConflicts: deployReq.StopConflicts,
			}, &startResp)
			s.SyncNodeApps(context.Background(), nID)

			if startErr != nil {
				prog.Instances[i].Status = "failed"
				prog.Instances[i].Detail = "启动失败"
				prog.Instances[i].Error = startErr.Error()
				for j := i + 1; j < len(prog.Instances); j++ {
					prog.Instances[j].Status = "skipped"
					prog.Instances[j].Detail = "因前序实例启动失败未自动启动，可单独补启"
				}
				prog.Phase = "failed"
				prog.Message = fmt.Sprintf("%d/%d 实例已就绪，实例 #%s 启动失败", readyCount, len(ids), instID)
				_ = s.Store.FinishTask(taskID, "failed", encodeAppTaskProgress(prog), startErr.Error())
				return
			}

			readyCount++
			prog.Instances[i].Status = "ready"
			if deployReq.NoWait {
				prog.Instances[i].Detail = "启动指令已下发"
			} else {
				prog.Instances[i].Detail = "容器运行且健康就绪"
			}
			prog.Instances[i].StoppedConflicts = startResp.StoppedConflicts
			_ = s.Store.UpdateTaskProgress(taskID, encodeAppTaskProgress(prog))
		}

		prog.Phase = "succeeded"
		prog.Message = fmt.Sprintf("全部 %d 个实例部署并就绪", len(ids))
		_ = s.Store.FinishTask(taskID, "succeeded", encodeAppTaskProgress(prog), "")
	}(task.ID, nodeID, req, instIDs, progress)

	return task, nil
}

func (s *Service) RunRollbackTask(
	nodeID, appID string,
	req protocol.RollbackRequest,
	operator *store.User,
	ipAddr string,
) (*store.Task, error) {
	if strings.TrimSpace(req.Revision) == "" {
		return nil, fmt.Errorf("revision is required")
	}
	if !s.Hub.IsOnline(nodeID) {
		return nil, fmt.Errorf("node %q is offline", nodeID)
	}

	progress := protocol.AppTaskProgress{
		Phase:     "preparing",
		Revision:  req.Revision,
		Message:   fmt.Sprintf("正在清理多余实例并恢复快照 %s 配置…", req.Revision),
		Instances: []protocol.TaskInstanceProgress{},
	}

	payloadBytes, _ := json.Marshal(req)
	task, err := s.Store.CreateTask(store.Task{
		NodeID:      nodeID,
		AppID:       appID,
		InstanceID:  "",
		Action:      "rollback",
		Status:      "running",
		PayloadJSON: string(payloadBytes),
		ResultJSON:  encodeAppTaskProgress(progress),
		OperatorID:  operator.ID,
	})
	if err != nil {
		return nil, err
	}

	_ = s.Store.WriteAuditLog(store.AuditLog{
		OperatorID:   operator.ID,
		OperatorName: operator.Username,
		Action:       "app.rollback",
		TargetType:   "app",
		TargetID:     fmt.Sprintf("%s/%s", nodeID, appID),
		DetailJSON:   fmt.Sprintf(`{"revision":%q}`, req.Revision),
		IPAddr:       ipAddr,
	})

	go func(taskID, nID, aID string, rbReq protocol.RollbackRequest, prog protocol.AppTaskProgress) {
		bgCtx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
		defer cancel()

		var rbResp protocol.ActionResponse
		agentPath := fmt.Sprintf("/agent/v1/apps/%s/rollback", url.PathEscape(aID))
		if err := s.ProxyJSON(bgCtx, nID, http.MethodPost, agentPath, protocol.RollbackRequest{
			Revision:     rbReq.Revision,
			NoWait:       rbReq.NoWait,
			SkipRecreate: true,
		}, &rbResp); err != nil {
			prog.Phase = "failed"
			prog.Message = err.Error()
			_ = s.Store.FinishTask(taskID, "failed", encodeAppTaskProgress(prog), err.Error())
			s.SyncNodeApps(context.Background(), nID)
			return
		}

		prog.SnapshotTag = rbResp.SnapshotTag
		prog.StoppedInstances = rbResp.StoppedInstances
		prog.Instances = make([]protocol.TaskInstanceProgress, 0, len(rbResp.RestoredInstances))
		for _, instID := range rbResp.RestoredInstances {
			prog.Instances = append(prog.Instances, protocol.TaskInstanceProgress{
				InstanceID: instID,
				Ref:        aID + "#" + instID,
				Status:     "config_written",
				Detail:     "已恢复快照配置，等待重建容器",
			})
		}
		prog.Phase = "starting"
		prog.Message = fmt.Sprintf("配置已恢复至 %s，正在重建 %d 个实例…", rbReq.Revision, len(rbResp.RestoredInstances))
		_ = s.Store.UpdateTaskProgress(taskID, encodeAppTaskProgress(prog))
		s.SyncNodeApps(context.Background(), nID)

		readyCount := 0
		for i, instID := range rbResp.RestoredInstances {
			prog.Instances[i].Status = "starting"
			prog.Instances[i].Detail = "正在重建容器并等待服务就绪…"
			_ = s.Store.UpdateTaskProgress(taskID, encodeAppTaskProgress(prog))

			var recResp protocol.ActionResponse
			recPath := fmt.Sprintf("/agent/v1/apps/%s/instances/%s/recreate", url.PathEscape(aID), url.PathEscape(instID))
			recErr := s.ProxyJSON(bgCtx, nID, http.MethodPost, recPath, protocol.ActionRequest{
				Snapshot: false,
				NoWait:   rbReq.NoWait,
			}, &recResp)
			s.SyncNodeApps(context.Background(), nID)

			if recErr != nil {
				prog.Instances[i].Status = "failed"
				prog.Instances[i].Detail = "重建失败"
				prog.Instances[i].Error = recErr.Error()
				for j := i + 1; j < len(prog.Instances); j++ {
					prog.Instances[j].Status = "skipped"
					prog.Instances[j].Detail = "因前序实例重建失败未自动重建，可单独补启"
				}
				prog.Phase = "failed"
				prog.Message = fmt.Sprintf("%d/%d 实例已就绪，实例 #%s 重建失败（已保留回滚前快照 %s）", readyCount, len(rbResp.RestoredInstances), instID, rbResp.SnapshotTag)
				_ = s.Store.FinishTask(taskID, "failed", encodeAppTaskProgress(prog), recErr.Error())
				return
			}

			readyCount++
			prog.Instances[i].Status = "ready"
			if rbReq.NoWait {
				prog.Instances[i].Detail = "重建指令已下发"
			} else {
				prog.Instances[i].Detail = "容器重建并健康就绪"
			}
			_ = s.Store.UpdateTaskProgress(taskID, encodeAppTaskProgress(prog))
		}

		prog.Phase = "succeeded"
		prog.Message = fmt.Sprintf("已回滚 %s 至 %s（%d 个实例就绪）", aID, rbReq.Revision, readyCount)
		_ = s.Store.FinishTask(taskID, "succeeded", encodeAppTaskProgress(prog), "")
	}(task.ID, nodeID, appID, req, progress)

	return task, nil
}
