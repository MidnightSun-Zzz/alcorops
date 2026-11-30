# Accelerator Configuration Reference

The node daemon auto-detects, in order: Hygon DCU (`hy-smi`), NVIDIA GPU (`nvidia-smi`), Huawei Ascend NPU (`npu-smi`), Cambricon MLU (`cnmon`), AMD ROCm (`rocm-smi`), Moore Threads MUSA (`mthreads-gmi`), then CPU. Force a choice with `ALCOROPS_ACCELERATOR=dcu|nvidia|ascend|mlu|rocm|musa|cpu` in the daemon environment. Built-in templates exist only for DCU, NVIDIA, and CPU; `service.yaml` `accelerator.type` currently documents `dcu | nvidia | cpu`.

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
2. In `hooks/pre-start.sh`, resolve PCI bus via `hy-smi -d "$SVC_DEVICES" --showbus` and echo `KEY=VALUE` lines (`CARD_NODE=...`, `RENDER_NODE=...`) to stdout. `alcorops-agent` executes the hook and injects the printed variables into `docker compose`.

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

## 3. Other Detected Accelerators (no built-in template)

Start from `templates/custom-http/`, keep `SVC_DEVICES` as the single source of truth, and pass it to the vendor's visibility variable. Inspect with the vendor tool first:

| Vendor | Inspect | Typical visibility env / devices |
| --- | --- | --- |
| Huawei Ascend NPU | `npu-smi info` | `ASCEND_VISIBLE_DEVICES`, `/dev/davinci*`, `/dev/davinci_manager`, `/dev/devmm_svm`, `/dev/hisi_hdc` |
| Cambricon MLU | `cnmon` | `MLU_VISIBLE_DEVICES`, `/dev/cambricon_*` |
| AMD ROCm | `rocm-smi` | `HIP_VISIBLE_DEVICES`, `/dev/kfd`, `/dev/dri` |
| Moore Threads MUSA | `mthreads-gmi` | `MTHREADS_VISIBLE_DEVICES` (mthreads container runtime) |

Confirm image-specific requirements with the user before deploying; these are starting points, not validated templates.

## 4. CPU-Only Services (`accelerator.type: cpu`, `allocation: none`)

- Set `SVC_DEVICES=` (empty) and label `alcorops.accelerator: "cpu"`, `alcorops.devices: ""`.
- Always bound CPU threads and memory (`cpus`, `mem_limit`, `OMP_NUM_THREADS`, `MKL_NUM_THREADS`) to avoid starving GPU/DCU host feeders.
