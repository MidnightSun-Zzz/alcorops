# AlcorOps Model Service Specification Reference

This reference is self-contained for air-gapped deployment on AlcorOps compute nodes.

## 1. Host Directory Layout (`/data/ai/`)

```text
/data/ai/
├── apps/                       # Managed long-running inference services (flat 1-level)
│   ├── <app-id>/
│   │   ├── service.yaml        # Required: service metadata manifest
│   │   ├── compose.yaml        # Required: single-instance compose template
│   │   ├── instances/          # Required: per-instance .env files (chmod 600)
│   │   │   ├── 1.env
│   │   │   └── 2.env           # Optional for multi_instance: true
│   │   ├── .env.example        # Recommended: sanitized template
│   │   ├── config/             # Optional: mounted static config files
│   │   ├── hooks/pre-start.sh  # Optional: dynamic env resolver (stdout KEY=VALUE)
│   │   ├── build/              # Optional: offline Dockerfile / app source
│   │   └── .revisions/         # Auto-maintained config snapshots for rollback
│   └── .archive/               # Retired services moved here by the archive action (do not edit)
├── bench/                      # EvalScope offline concurrency benchmark runner
├── models/                     # Read-only model weights (shared by apps & bench)
├── cache/                      # Runtime caches (isolated per app & instance)
├── logs/                       # Host-mounted app logs
└── work/                       # Temporary working directories
```

## 2. Contract 1: `service.yaml` Schema (`schema_version: 1`)

```yaml
schema_version: 1
id: my-llm-service              # ^[a-z0-9][a-z0-9-]{0,47}$ (no tp2/tp4/instance suffix)
name: My LLM Service (vLLM)     # Display name
category: llm                   # llm | embedding | reranker | ocr | asr | tts | document | custom
runtime: vllm                   # vllm | sglang | paddlex | funasr | mineru | paddlespeech | ollama | custom
topology: single                # single | stack
multi_instance: true            # true allows instances/2.env, 3.env... (compose must use ${COMPOSE_PROJECT_NAME} and ${<port_env>})

accelerator:
  type: dcu                     # dcu | nvidia | cpu
  allocation: env               # env | dri-device | none

network:
  mode: host                    # host | bridge
  port_env: SVC_PORT            # Env key holding primary listening port
  health_path: /health          # HTTP healthcheck path
  health_auth_env: SVC_API_KEY  # Env key for Bearer auth, or "" if unauthenticated

containers:
  - suffix: ""                  # Container name = ${COMPOSE_PROJECT_NAME}${suffix}
    compose_service: app
    role: primary               # primary | sidecar

lifecycle:
  startup_timeout: 900          # Max seconds to wait for container healthcheck
  stop_grace_period: 120        # Graceful stop period in seconds
  pre_start_hook: ""            # Relative path, e.g. hooks/pre-start.sh

configurable_envs:              # Whitelist editable via Web UI / alcorops-agent
  - { key: SVC_VERSION,           label: 版本号,       type: string }
  - { key: SVC_IMAGE,             label: 镜像,         type: image }
  - { key: SVC_PORT,              label: 服务端口,     type: port }
  - { key: SVC_DEVICES,           label: 占用加速卡,   type: devices }
  - { key: SVC_TP_SIZE,           label: 张量并行度,   type: int }
  - { key: SVC_MAX_MODEL_LEN,     label: 上下文长度,   type: int }
  - { key: SVC_GPU_MEM_UTIL,      label: 显存利用率,   type: float }
  - { key: SVC_RESTART_POLICY,    label: 开机自启,     type: enum, options: ["no", "unless-stopped"] }
  - { key: SVC_SERVED_MODEL_NAME, label: 对外模型名,   type: string }
  - { key: SVC_EXTRA_ARGS,        label: 额外启动参数, type: string }

api:
  protocol: openai-chat         # openai-chat | openai-embedding | openai-rerank | custom-http
  served_model_env: SVC_SERVED_MODEL_NAME
  api_key_env: SVC_API_KEY
```

## 3. Contract 2: Standard `instances/<n>.env` Variables

File permissions MUST be `0600`. The node daemon (`alcorops-agent`) and `alcorops-server` mask keys whose names contain `KEY`, `SECRET`, `PASS`, or `TOKEN`, plus any key named by `api.api_key_env` or `network.health_auth_env` in `service.yaml`.

| Variable | Required | Purpose |
| --- | --- | --- |
| `COMPOSE_PROJECT_NAME` | Yes | Unique Docker Compose project name (e.g. `vllm-qwen-1` or `bge-m3`) |
| `SVC_INSTANCE_ID` | Yes | Instance number (`1`, `2`, ...) |
| `SVC_VERSION` | Recommended | Deployment version tag (displayed in UI & used in `.revisions/`) |
| `SVC_IMAGE` | Yes (single) | Local offline image (for stacks use `SVC_API_IMAGE` / `SVC_BACKEND_IMAGE`) |
| `SVC_PORT` | Yes | Primary host listening port |
| `SVC_INTERNAL_PORT` | As needed | Internal distributed port (must differ across instances) |
| `SVC_DEVICES` | Yes (empty for CPU) | Comma-separated physical card indices (e.g. `0,1` or `2,3,4,5`) |
| `SVC_RESTART_POLICY` | Yes | `unless-stopped` or `no` |
| `SVC_STARTUP_TIMEOUT` | No | Overrides `lifecycle.startup_timeout` |
| `SVC_MODEL_HOST_DIR` | As needed | Host model weights path under `/data/ai/models/...` |
| `SVC_CACHE_ROOT` | Recommended | Host cache root (compose mounts `${SVC_CACHE_ROOT}/instance-${SVC_INSTANCE_ID}`) |
| `SVC_SERVED_MODEL_NAME` | As needed | External served model ID |
| `SVC_API_KEY` | As needed | API Bearer token (never commit real values) |
| `SVC_TP_SIZE` | LLM | Tensor parallelism size (keep equal to count of `SVC_DEVICES`) |
| `SVC_MAX_MODEL_LEN` | LLM | Max sequence/context length |
| `SVC_GPU_MEM_UTIL` | LLM | Target VRAM utilization fraction (e.g. `0.90`) |
| `SVC_EXTRA_ARGS` | Optional | Additional runtime CLI flags |

## 4. Contract 3: `compose.yaml` Rules

1. **Zero hardcoded dynamic params**: Image, port, devices, TP, restart policy must come from `${SVC_*}`.
2. **Offline enforcement**:
   - `pull_policy: never` on every service.
   - `HF_HUB_OFFLINE: "1"`, `TRANSFORMERS_OFFLINE: "1"`, `MODELSCOPE_OFFLINE: "1"`, `DO_NOT_TRACK: "1"`.
3. **Logging rotation**:
   ```yaml
   logging:
     driver: json-file
     options:
       max-size: 100m
       max-file: "5"
   ```
4. **Standard AlcorOps labels** (required on every container for drift detection & card attribution):
   ```yaml
   labels:
     alcorops.managed: "true"
     alcorops.app.id: "<app-id>"
     alcorops.instance.id: "${SVC_INSTANCE_ID:-1}"
     alcorops.service.role: "primary"        # primary | sidecar
     alcorops.service.category: "llm"
     alcorops.service.version: "${SVC_VERSION}"
     alcorops.accelerator: "dcu"             # dcu | nvidia | cpu
     alcorops.devices: "${SVC_DEVICES}"
     alcorops.port: "${SVC_PORT}"
   ```
5. **Multi-instance rules** (enforced by deploy preflight when `multi_instance: true` or 2+ instances): reference `${COMPOSE_PROJECT_NAME}` and the `network.port_env` variable, and never hardcode `container_name` (derive it from `${COMPOSE_PROJECT_NAME}`).
6. **Config drift detection**: When a running container's `alcorops.devices`, `alcorops.port`, `alcorops.service.version`, or image differs from `instances/<n>.env`, `alcorops-agent` flags drift until the instance is recreated (`docker compose --pull never up -d --force-recreate --remove-orphans`).

## 5. Offline EvalScope Benchmarking (`/data/ai/bench/`)

Benchmarks are decoupled from `/data/ai/apps/` because they are transient jobs rather than resident services.
- Mounts `/data/ai/models:/models:ro` so any app with `SVC_MODEL_HOST_DIR` inside `/data/ai/models` gets automatic tokenizer mapping.
- Non-invasive: never stops or modifies running model containers.
- Launch from the Web Workbench (Benchmarks) or `POST /api/v1/benchmarks`; presets via `GET /api/v1/benchmarks/presets`.
