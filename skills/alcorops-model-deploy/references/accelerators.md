# Accelerator Configuration Reference (Hygon DCU / NVIDIA GPU / CPU)

## 1. Hygon DCU (ROCm / DTK, e.g., Kylin V10)

### Hardware Inspection
```bash
hy-smi                                                   # Summary table (Temp, AvgPwr, PwrCap, VRAM%, HCU%)
hy-smi --showmeminfo vram                                # Exact VRAM Used / Total MiB per HCU
hy-smi --showtemp --showuse --showpower --showmeminfo vram --json
```

### Standard Container Device Passthrough (`allocation: env`)
```yaml
privileged: true
user: root
devices:
  - /dev/kfd
  - /dev/dri
  - /dev/mkfd
group_add:
  - video
cap_add:
  - SYS_PTRACE
security_opt:
  - seccomp=unconfined
ulimits:
  memlock:
    soft: -1
    hard: -1
volumes:
  - /opt/hyhal:/opt/hyhal:ro
environment:
  HIP_VISIBLE_DEVICES: "${SVC_DEVICES}"
```

Notes:
- Some SGLang DCU images also read `CARDS: "${SVC_DEVICES}"` and require `ipc: host` + `cap_add: [IPC_LOCK, SYS_PTRACE]`.
- Large MoE/LLM models often need `shm_size: 128g` or `200g`.

### Special DRI Device Passthrough (`allocation: dri-device`, e.g., MinerU)
When an engine requires explicit `/dev/dri/cardX` and `/dev/dri/renderDX` device nodes instead of exposing all `/dev/dri`:
1. Set `accelerator.allocation: dri-device` and `lifecycle.pre_start_hook: hooks/pre-start.sh` in `service.yaml`.
2. In `hooks/pre-start.sh`, resolve PCI bus via `hy-smi -d "$SVC_DEVICES" --showbus` and echo `KEY=VALUE` lines (`CARD_NODE=...`, `RENDER_NODE=...`) to stdout. Both `alcorops-agent` and `svcctl` execute the hook and inject the printed variables into `docker compose`.

## 2. NVIDIA GPU (CUDA + NVIDIA Container Toolkit)

### Hardware Inspection
```bash
nvidia-smi --query-gpu=index,name,temperature.gpu,power.draw,power.limit,memory.used,memory.total,utilization.gpu --format=csv,noheader,nounits
```

### Standard Container Configuration (`allocation: env`)
```yaml
runtime: nvidia
ipc: host
shm_size: 64g
environment:
  NVIDIA_VISIBLE_DEVICES: "${SVC_DEVICES}"
  NVIDIA_DRIVER_CAPABILITIES: "compute,utility"
```
(Or use Compose `deploy.resources.reservations.devices` with `driver: nvidia` and `device_ids` if preferred on the target Docker version, keeping `SVC_DEVICES` as the single source of truth.)

## 3. CPU-Only Services (`accelerator.type: cpu`, `allocation: none`)

- Set `SVC_DEVICES=` (empty) and label `alcorops.accelerator: "cpu"`, `alcorops.devices: ""`.
- Always bound CPU threads and memory (`cpus`, `mem_limit`, `OMP_NUM_THREADS`, `MKL_NUM_THREADS`) to avoid starving GPU/DCU host feeders.
