#!/usr/bin/env bash
set -euo pipefail

# Offline installer for alcorops-agent on Linux compute nodes (Hygon DCU / NVIDIA GPU / CPU).
# Usage:
#   ALCOROPS_SERVER_URL=ws://<ops-host>:8080/api/v1/agent/connect \
#   ALCOROPS_NODE_ID=gpu-node-01 \
#   ALCOROPS_AGENT_TOKEN=<token> \
#   bash install-agent.sh ./alcorops-agent

BIN_SRC="${1:-./alcorops-agent}"
if [ ! -f "$BIN_SRC" ]; then
  echo "ERROR: alcorops-agent binary not found at $BIN_SRC" >&2
  exit 1
fi

: "${ALCOROPS_SERVER_URL:?ALCOROPS_SERVER_URL is required (e.g. ws://<ops-host>:8080/api/v1/agent/connect)}"
: "${ALCOROPS_NODE_ID:?ALCOROPS_NODE_ID is required (e.g. gpu-node-01)}"
: "${ALCOROPS_AGENT_TOKEN:?ALCOROPS_AGENT_TOKEN is required}"

ALCOROPS_APPS_ROOT="${ALCOROPS_APPS_ROOT:-/data/ai/apps}"
ALCOROPS_MODELS_ROOT="${ALCOROPS_MODELS_ROOT:-/data/ai/models}"
ALCOROPS_BENCH_ROOT="${ALCOROPS_BENCH_ROOT:-/data/ai/bench}"

if ! docker compose version >/dev/null 2>&1; then
  echo "WARN: 'docker compose' plugin not found in PATH; install docker-compose-plugin before deploying services." >&2
fi

if [ -f /usr/local/bin/alcorops-agent ]; then
  cp -f /usr/local/bin/alcorops-agent /usr/local/bin/alcorops-agent.bak
fi
if [ -f /etc/alcorops-agent/agent.env ]; then
  cp -f /etc/alcorops-agent/agent.env /etc/alcorops-agent/agent.env.bak
fi

install -m 0755 "$BIN_SRC" /usr/local/bin/alcorops-agent
mkdir -p /etc/alcorops-agent
cat > /etc/alcorops-agent/agent.env <<EOF
ALCOROPS_SERVER_URL=${ALCOROPS_SERVER_URL}
ALCOROPS_NODE_ID=${ALCOROPS_NODE_ID}
ALCOROPS_AGENT_TOKEN=${ALCOROPS_AGENT_TOKEN}
ALCOROPS_APPS_ROOT=${ALCOROPS_APPS_ROOT}
ALCOROPS_MODELS_ROOT=${ALCOROPS_MODELS_ROOT}
ALCOROPS_BENCH_ROOT=${ALCOROPS_BENCH_ROOT}
EOF
chmod 0600 /etc/alcorops-agent/agent.env

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
if [ -f "${SCRIPT_DIR}/alcorops-agent.service" ]; then
  install -m 0644 "${SCRIPT_DIR}/alcorops-agent.service" /etc/systemd/system/alcorops-agent.service
else
  cat > /etc/systemd/system/alcorops-agent.service <<'UNIT'
[Unit]
Description=AlcorOps Model Manager Node Agent
After=network-online.target docker.service
Wants=network-online.target

[Service]
Type=simple
EnvironmentFile=/etc/alcorops-agent/agent.env
ExecStart=/usr/local/bin/alcorops-agent
Restart=always
RestartSec=3
LimitNOFILE=65536

[Install]
WantedBy=multi-user.target
UNIT
fi

systemctl daemon-reload
systemctl enable --now alcorops-agent.service
systemctl restart alcorops-agent.service
systemctl status --no-pager alcorops-agent.service
