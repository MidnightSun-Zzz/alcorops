<div align="center">

<img src=".github/assets/wordmark-dark.svg" width="320" alt="AlcorOps">

**面向算力集群的 AI 模型服务管理平台**

一个 Web 控制台，统一纳管多台 NVIDIA GPU / 海光 DCU / CPU 服务器上的模型服务

<p>
  <img alt="Release" src="https://img.shields.io/badge/release-V0.1.3.261203B-20182F?style=flat-square">
  <img alt="Node agent" src="https://img.shields.io/badge/节点代理-v0.1.1-7042B3?style=flat-square">
  <img alt="Skill" src="https://img.shields.io/badge/deploy_skill-v0.1.0-7042B3?style=flat-square">
  <br>
  <img alt="Go" src="https://img.shields.io/badge/Go-1.26.2+-4A4159?style=flat-square&logo=go&logoColor=white">
  <img alt="Vue" src="https://img.shields.io/badge/Vue-3-4A4159?style=flat-square&logo=vuedotjs&logoColor=white">
  <img alt="SQLite" src="https://img.shields.io/badge/SQLite-embedded-4A4159?style=flat-square&logo=sqlite&logoColor=white">
  <img alt="Docker" src="https://img.shields.io/badge/Docker_Compose-4A4159?style=flat-square&logo=docker&logoColor=white">
  <img alt="Arch" src="https://img.shields.io/badge/arch-amd64%20%7C%20arm64-4A4159?style=flat-square">
</p>

[功能](#功能) · [架构](#架构) · [快速开始](#快速开始) · [构建与版本](#构建与版本) · [部署控制台](#部署控制台) · [接入节点](#接入算力节点) · [部署 skill](#部署-skill)

</div>

---

## 功能

| 能力 | 说明 |
| --- | --- |
| **一键部署** | 部署向导内置 vLLM、SGLang、PaddleX、custom-http 模板，部署前自动检查镜像、模型目录、端口和显卡冲突 |
| **快照与回滚** | 每次改配置自动保存 `.revisions/` 快照，可一键回滚；不再使用的服务可归档、可恢复 |
| **多实例** | 同一服务按卡数横向扩展多个实例，自动校验实例间的端口和显卡分配 |
| **多种加速卡** | NVIDIA GPU、海光 DCU、CPU；自动识别昇腾、寒武纪、ROCm、摩尔线程 |
| **性能压测** | 内置 EvalScope 并发压测，只向目标实例发压，不影响其他在线服务 |
| **节点纳管** | 通过 SSH（支持跳板机）一键装机和升级节点代理，混合 amd64 / arm64 集群开箱即用 |
| **安全可控** | 全程 `pull_policy: never`，只使用本地镜像；敏感字段脱敏，节点密码加密保存 |
| **AI 部署规范** | 附带部署 skill，AI 助手可按同一套规范生成并部署服务 |

## 架构

<p align="center">
  <img src=".github/assets/architecture.svg" width="100%" alt="AlcorOps 架构：浏览器和 AI 助手访问控制台，控制台通过 WebSocket 管理每台算力节点上的节点代理，节点代理用 docker compose 运行模型服务">
</p>

| 组件 | 角色 | 运行位置 |
| --- | --- | --- |
| **`alcorops-server`** 控制台 | 决定做什么：界面、API、节点 / 服务 / 任务 / 审计数据，通过 SSH 装机和升级 | 控制台主机，Docker 容器 |
| **`alcorops-agent`** 节点代理 | 在机器上真正去做：加速卡检测、心跳、`docker compose`、pre-start hook、快照、压测 | 每台算力服务器，systemd 服务 |
| **`alcorops-model-deploy`** 部署 skill | 部署规范与服务模板，供 AI 助手使用；控制台的部署向导用的也是这套模板 | AI 助手的 skills 目录 |

<details>
<summary><b>目录结构</b></summary>

```text
.
├── cmd/
│   ├── server/              # 控制台入口
│   └── agent/               # 节点代理入口
├── internal/
│   ├── server/              # HTTP API、SQLite 存储、节点装机与升级
│   ├── agent/               # 加速卡检测、服务管理、Docker、压测
│   └── shared/              # manifest、协议、隧道、版本号
├── web/                     # Vue 3 + TypeScript 前端
├── templates/               # 服务模板（service.yaml / compose.yaml / .env.example）
├── skills/
│   └── alcorops-model-deploy/   # 部署 skill
└── deploy/
    ├── server/              # Dockerfile、compose.yaml、SQLite 备份脚本
    └── agent/               # systemd 服务、手工安装脚本
```

节点上的目录约定：

```text
/data/ai/
├── apps/<app-id>/      # 模型服务：service.yaml + compose.yaml + instances/<n>.env
├── models/             # 模型权重（只读共享）
└── bench/              # EvalScope 压测
```

完整规范见 [`references/spec.md`](skills/alcorops-model-deploy/references/spec.md)。

</details>

## 快速开始

> 需要 **Go 1.26.2+**、**Node 22**、**pnpm 10**。

```bash
make web-install

# 终端 1：控制台
go run ./cmd/server -listen 127.0.0.1:8080

# 终端 2：前端开发服务器 → http://localhost:5173
make web-dev
```

> [!TIP]
> 首次启动且未设置 `ALCOROPS_ADMIN_PASS` 时，会为 `admin` 生成随机初始密码，保存在 `data/initial-admin-password`。登录改密后删除该文件即可。

提交前运行：

```bash
make vet test web-typecheck
```

## 构建与版本

| 命令 | 产物（`dist/`） |
| --- | --- |
| `make build-linux` | AMD64 控制台（内嵌前端）+ 节点代理 |
| `make build-linux-arm64` | ARM64 控制台 + 节点代理 |
| `make docker-save-amd64` | 镜像包 `alcorops-server-image.tar.gz` |
| `make docker-save-arm64` | 镜像包 `alcorops-server-image-arm64.tar.gz` |
| `make package-skill` | `alcorops-model-deploy-<SKILL_VERSION>.zip` |

Docker 镜像同时内置 AMD64 和 ARM64 两种节点代理，混合架构集群无需额外准备。

**版本号**

| 变量 | 对象 | 格式 | 当前值 |
| --- | --- | --- | --- |
| `APP_VERSION` | 控制台 | `V主.次.子.YYMMDD阶段`，默认取 `git describe` | `V0.1.3.261203B` |
| `AGENT_VERSION` | 节点代理 | semver | `v0.1.1` |
| `SKILL_VERSION` | 部署 skill | semver | `v0.1.0` |

```bash
make docker-save-amd64 APP_VERSION=V0.1.3.261203B DOCKER_TAG=alcorops:V0.1.3.261203B
```

> [!IMPORTANT]
> 控制台只在 `AGENT_VERSION` **变大**时才提示节点升级。修改节点代理代码后，必须同时调高 `AGENT_VERSION`。

## 部署控制台

在控制台主机（需 Docker 与 Compose）上：

```bash
mkdir -p /data/alcorops && cd /data/alcorops
gunzip -c alcorops-server-image.tar.gz | docker load

cp <仓库>/deploy/server/compose.yaml .
cp <仓库>/deploy/server/.env.example .env && chmod 600 .env
# 编辑 .env：ALCOROPS_SERVER_IMAGE、ALCOROPS_PORT、ALCOROPS_JWT_SECRET

docker compose up -d
curl -fsS http://127.0.0.1:<端口>/healthz
```

<details>
<summary><b>配置、数据与升级说明</b></summary>

- **管理员密码**：`ALCOROPS_ADMIN_PASS` 只在首次启动、还没有管理员账号时使用。页面上改密后可从 `.env` 删除。
- **数据目录**（默认 `/data/alcorops/data`）：

  | 文件 | 用途 |
  | --- | --- |
  | `alcorops.db` | 全部业务数据 |
  | `secret.key` | 节点密码的加密密钥 |
  | `ssh/` | 控制台登录节点的 SSH 密钥 |

  三者要一起备份。可用 `deploy/server/backup-sqlite.sh backup <db> <目录>` 在线备份数据库。
- **升级**：加载新镜像 → 修改 `.env` 中的 `ALCOROPS_SERVER_IMAGE` → `docker compose up -d`。控制台重启期间节点短暂显示离线，模型服务不受影响。
- **HTTPS**：建议在控制台前加反向代理，节点代理改用 WSS 回连；需允许 `/api/v1/stream/` 等长连接。

</details>

## 接入算力节点

1. **添加节点**：在「节点」页填写地址和用户。填 root 密码，或点「复制控制面公钥」并加到节点的 `/root/.ssh/authorized_keys`；有跳板机时一并填写。
2. **安装节点代理**：保存后点安装，控制台通过 SSH 推送节点代理并注册 systemd 服务。
3. **无法 SSH 时**：使用「手工安装指引」，在节点上执行页面给出的命令（脚本为 [`deploy/agent/install-agent.sh`](deploy/agent/install-agent.sh)）。

<details>
<summary><b>节点上的排查命令</b></summary>

```bash
systemctl status alcorops-agent          # 运行状态
journalctl -u alcorops-agent -f          # 实时日志
/usr/local/bin/alcorops-agent -version   # 版本
```

| 路径 | 内容 |
| --- | --- |
| `/usr/local/bin/alcorops-agent` | 程序本体（升级时旧版本备份为 `.bak`） |
| `/etc/alcorops-agent/agent.env` | 控制台地址、节点 ID、Token（权限 600） |

</details>

## 部署 skill

从控制台侧边栏的下载入口获取（手机端在顶部栏），或使用 `make package-skill` 生成的压缩包，解压到 AI 助手的 skills 目录。

AI 助手会按规范生成服务文件，并优先通过控制台 API 部署；控制台不可用时，在节点上直接使用 `docker compose`。

<div align="center">
<sub>AlcorOps · V0.1.3.261203B</sub>
</div>
