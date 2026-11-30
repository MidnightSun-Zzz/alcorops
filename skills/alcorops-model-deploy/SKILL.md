---
name: alcorops-model-deploy
description: Deploy, upgrade, scale, or validate offline AI model services (vLLM, SGLang, PaddleX/OCR, ASR, TTS, custom HTTP) on AlcorOps air-gapped Hygon DCU, NVIDIA GPU, or CPU servers under /data/ai/apps/. Use whenever adding a new model service, modifying cards/TP/multi-instance configs, performing snapshot upgrades/rollbacks, or running EvalScope offline concurrency benchmarks.
metadata:
  version: v0.1.0
---

# AlcorOps Offline Model Deployment Skill (v0.1.0)

Deploy and manage AI inference services strictly following the AlcorOps `/data/ai/apps/` standard so every service is immediately discoverable by the AlcorOps node daemon (节点代理, binary `alcorops-agent`) and the AlcorOps Web Workbench.

## Choosing an Execution Path

1. **Preferred — AlcorOps Web Workbench / API** (`/api/v1/...` on the control plane). The node daemon runs deploy preflight (app-id, offline image, model dir, port/card conflicts, multi-instance rules), saves `.revisions/` snapshots, and supports recreate, rollback, and archive. Use this whenever the control plane is reachable.
2. **Fallback — direct `docker compose` on the node** (commands below), only when the control plane is unavailable. You must then perform the checks yourself and snapshot manually.

## Hard Redlines (NEVER Violate)

1. **Air-gapped safety**: Always set `pull_policy: never` in `compose.yaml` and always pass `--pull never` to `docker compose up`. Never trigger online image pulls or HuggingFace/ModelScope downloads (`HF_HUB_OFFLINE=1`, `TRANSFORMERS_OFFLINE=1`, `MODELSCOPE_OFFLINE=1`, `DO_NOT_TRACK=1`).
2. **Never touch legacy directories**: Do not modify `/data/ai/services/` and never stop running production containers without explicit user confirmation. Never hand-edit or delete `/data/ai/apps/.archive/` or `.revisions/`; retire services via archive (Step 6), never `rm -rf`.
3. **Never write real secrets into templates or git repos**: Keep real API keys only in `/data/ai/apps/<app-id>/instances/<n>.env` with `chmod 600`.
4. **No per-service shell scripts**: Never create `manage.sh`, `start.sh`, `stop.sh`, or `status.sh` inside `/data/ai/apps/<app-id>/`. Only pure declarative files belong there (and `hooks/pre-start.sh` strictly for special hardware device resolution such as MinerU DRI nodes).

## Deployment Workflow

### Step 1: Inspect Target Node State (Read-Only)

Before creating or editing anything, inspect hardware, running containers, occupied ports, local offline images, and `/data/ai/models`:

```bash
# 1. Check accelerator cards (see references/accelerators.md for Ascend/MLU/ROCm/MUSA)
command -v hy-smi >/dev/null && hy-smi || nvidia-smi

# 2. Check existing managed apps (or GET /api/v1/apps?node=<node-id> and /api/v1/nodes/<node-id>/hardware)
ls /data/ai/apps

# 3. Check running containers and listening ports
docker ps --format 'table {{.Names}}\t{{.Status}}\t{{.Label "alcorops.devices"}}\t{{.Label "alcorops.port"}}'
ss -lntH

# 4. Check local offline images and model weight directories
docker images --format 'table {{.Repository}}:{{.Tag}}\t{{.Size}}'
ls -la /data/ai/models
```

Confirm with the user if target cards or ports are currently occupied.

### Step 2: Choose App ID, Topology & Template

Read [references/spec.md](references/spec.md) and [references/accelerators.md](references/accelerators.md) as needed.

- **Naming**: `<app-id>` must match `^[a-z0-9][a-z0-9-]{0,47}$`, MUST NOT embed `tp2`, `tp4`, or instance numbers, and must not already exist under `/data/ai/apps/` (preflight rejects duplicates).
- **Granularity**:
  - Distinct models → separate `/data/ai/apps/<app-id>/` directories.
  - Same model with multiple replicas (e.g., `tp2×2`) → **single directory** + single `compose.yaml` + `instances/1.env`, `instances/2.env`.
  - Tightly coupled stack (e.g., API + backend VLM sharing one entry port) → single directory with `topology: stack` and container roles `primary` + `sidecar`.
- **Templates** (bundled in `templates/` inside this skill package):
  - `templates/vllm-dcu/` — vLLM on Hygon DCU
  - `templates/vllm-nvidia/` — vLLM on NVIDIA GPU
  - `templates/sglang-dcu/` — SGLang on Hygon DCU
  - `templates/paddlex-dcu/` — PaddleX / PaddleOCR on Hygon DCU
  - `templates/custom-http/` — CPU / generic HTTP model service (also the starting point for Ascend NPU, Cambricon MLU, AMD ROCm, and Moore Threads MUSA, which have no built-in template yet)

### Step 3: Materialize `/data/ai/apps/<app-id>/`

Create the standard flat directory structure:

```text
/data/ai/apps/<app-id>/
├── service.yaml          # Required metadata manifest (schema_version: 1)
├── compose.yaml          # Required single-instance compose template
├── instances/
│   └── 1.env             # Required runtime env (chmod 600)
├── .env.example          # Recommended sanitized template
├── config/               # Optional static config files
└── hooks/pre-start.sh    # Optional hardware hook (prints KEY=VALUE lines)
```

Verify all 3 contracts before proceeding:
1. `service.yaml` defines `schema_version: 1`, `id`, `name`, `category`, `runtime`, `topology`, `multi_instance`, `accelerator`, `network`, `containers`, `lifecycle`, `configurable_envs`, and `api`.
2. `instances/<n>.env` uses standard `SVC_*` keys (`COMPOSE_PROJECT_NAME`, `SVC_INSTANCE_ID`, `SVC_VERSION`, `SVC_IMAGE` or `SVC_API_IMAGE`/`SVC_BACKEND_IMAGE`, `SVC_PORT`, `SVC_DEVICES`, `SVC_RESTART_POLICY`, etc.) and has permissions `chmod 600`.
   - For LLM services, keep `SVC_TP_SIZE` equal to the number of cards in `SVC_DEVICES`, and give each replica distinct `SVC_PORT` and `SVC_INTERNAL_PORT`.
   - Deploying 2+ instances requires `multi_instance: true`; with it enabled, `compose.yaml` must reference `${COMPOSE_PROJECT_NAME}` and the `network.port_env` variable (default `${SVC_PORT}`), and any `container_name` must be derived from `${COMPOSE_PROJECT_NAME}` (never hardcoded).
3. `compose.yaml` includes:
   - `pull_policy: never`
   - Offline env vars (`HF_HUB_OFFLINE=1`, `TRANSFORMERS_OFFLINE=1`, `MODELSCOPE_OFFLINE=1`, `DO_NOT_TRACK=1`)
   - Instance-isolated cache path (`${SVC_CACHE_ROOT}/instance-${SVC_INSTANCE_ID}`)
   - `logging` driver `json-file` (`max-size: 100m`, `max-file: "5"`)
   - Full `alcorops.*` labels (`alcorops.managed`, `alcorops.app.id`, `alcorops.instance.id`, `alcorops.service.role`, `alcorops.service.category`, `alcorops.service.version`, `alcorops.accelerator`, `alcorops.devices`, `alcorops.port`)
   - Working `healthcheck`

### Step 4: Offline Static Validation

Validate before starting any container:

Preferred: `POST /api/v1/nodes/<node-id>/preflight/deploy` with `app_id`, `service_yaml`, `compose_yaml`, and `instances` (one env map per instance). Fix every reported error before deploying.

Fallback (manual, on the node):

```bash
docker image inspect "<SVC_IMAGE>" >/dev/null
docker compose --project-name "<COMPOSE_PROJECT_NAME>" \
  --project-directory "/data/ai/apps/<app-id>" \
  --env-file "/data/ai/apps/<app-id>/instances/1.env" \
  -f "/data/ai/apps/<app-id>/compose.yaml" config --quiet
```

### Step 5: Start & Verify Health

Preferred: `POST /api/v1/nodes/<node-id>/apps` with the same payload plus `"start": true`, then poll `GET /api/v1/tasks/<task-id>`. Instance actions: `POST /api/v1/nodes/<node-id>/apps/<app-id>/instances/<n>/{start|stop|restart|recreate}`.

Fallback (direct docker compose, offline `--pull never`):

```bash
docker compose --project-name "<COMPOSE_PROJECT_NAME>" \
  --project-directory "/data/ai/apps/<app-id>" \
  --env-file "/data/ai/apps/<app-id>/instances/1.env" \
  -f "/data/ai/apps/<app-id>/compose.yaml" \
  up -d --no-recreate --pull never
```

Wait until container healthcheck reports `healthy`, then run an endpoint smoke test (e.g., `/health` or `/v1/models`). For OpenAI-compatible LLM services, optionally run an offline EvalScope smoke benchmark from the Web Workbench (Benchmarks) or `POST /api/v1/benchmarks`.

### Step 6: Upgrades, Scaling & Rollbacks

- **In-place upgrade**: Preferred `PATCH /api/v1/nodes/<node-id>/apps/<app-id>/instances/<n>/config` with `{"updates": {"SVC_VERSION": "...", "SVC_IMAGE": "..."}, "snapshot": true, "apply": true}`; the node daemon saves `.revisions/<label>-<YYYYMMDD-HHMMSS>/` and recreates the instance. Only `configurable_envs` keys and standard `SVC_*` keys are accepted. Fallback: copy `service.yaml`, `compose.yaml`, `instances/*.env`, `config/` into such a snapshot directory yourself, edit the env, then `up -d --force-recreate --remove-orphans --pull never`.
- **Rollback**: `GET .../apps/<app-id>/revisions`, check `POST .../apps/<app-id>/rollback/preflight`, then `POST .../apps/<app-id>/rollback` with `{"revision": "<name>"}`.
- **Retire a service**: `POST .../apps/<app-id>/archive` (optionally `"stop_running": true`) moves it to `/data/ai/apps/.archive/`; restore with `POST /api/v1/nodes/<node-id>/archives/<archive-id>/restore` (restored stopped). Never delete app directories by hand.
- **Scale out (`tp4×1` → `tp2×2`)**: Update `instances/1.env` (`SVC_DEVICES=2,3`, `SVC_TP_SIZE=2`) and create `instances/2.env` (`COMPOSE_PROJECT_NAME=<app-id>-2`, `SVC_INSTANCE_ID=2`, `SVC_DEVICES=4,5`, `SVC_TP_SIZE=2`, distinct `SVC_PORT` and `SVC_INTERNAL_PORT`).

## Reference Files

- [references/spec.md](references/spec.md) — Complete directory layout, `service.yaml` schema, `SVC_*` variables, `compose.yaml` rules, and `/data/ai/bench/` EvalScope spec.
- [references/accelerators.md](references/accelerators.md) — Hygon DCU, NVIDIA GPU, CPU, and other detected accelerator configuration details.
- `examples/` — Complete reference examples (multi-instance vLLM DCU, coupled PaddleX stack).
- `templates/` — Ready-to-copy parameterized templates (included in packaged zip).
