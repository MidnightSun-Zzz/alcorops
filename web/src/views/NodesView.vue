<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import {
  CheckCircle2,
  Copy,
  Loader2,
  Pencil,
  Plus,
  ShieldCheck,
  Terminal,
  Trash2,
  UploadCloud,
  X,
  XCircle,
} from 'lucide-vue-next'
import * as api from '@/api/client'
import type { BootstrapStep, NodeOverview, Task } from '@/api/types'
import { useClusterStore } from '@/stores/cluster'
import { useToastStore } from '@/stores/toast'
import { accelFullLabel, copyText, mibToGiB } from '@/utils/format'
import AppShell from '@/components/AppShell.vue'
import ConfirmDialog from '@/components/ConfirmDialog.vue'

const cluster = useClusterStore()
const toast = useToastStore()

const loading = ref(false)
const nodesList = ref<NodeOverview[]>([])
const nodeBusy = ref(false)

// Register Node
const createNodeOpen = ref(false)
const newNode = reactive({
  id: '',
  display_name: '',
  ssh_host: '',
  ssh_port: 22,
  ssh_user: 'root',
  apps_root: '/data/ai/apps',
  models_root: '/data/ai/models',
  bench_root: '/data/ai/bench',
})
const createdTokenInfo = ref<{ nodeId: string; token: string } | null>(null)

// Edit Node
const editNodeTarget = ref<NodeOverview | null>(null)
const editForm = reactive({
  display_name: '',
  ssh_host: '',
  ssh_port: 22,
  ssh_user: 'root',
  apps_root: '',
  models_root: '',
  bench_root: '',
  status: 'offline',
})

// Delete Node
const deleteNodeTarget = ref<NodeOverview | null>(null)

// Bootstrap & Manual Guide
const bootstrapOpen = ref(false)
const bootstrapTargetNode = ref<NodeOverview | null>(null)
const bootstrapForm = reactive({
  ssh_host: '',
  ssh_port: 22,
  ssh_user: 'root',
  auth_method: 'key' as 'key' | 'password',
  private_key: '',
  passphrase: '',
  password: '',
  server_ws_url: '',
  agent_token: '',
  rotate_token: true,
  apps_root: '/data/ai/apps',
  models_root: '/data/ai/models',
  bench_root: '/data/ai/bench',
  use_sudo: false,
})
const bootstrapBusy = ref(false)
const bootstrapError = ref('')
const bootstrapTask = ref<Task | null>(null)
let bootstrapPollTimer: number | null = null

const manualGuideNode = ref<NodeOverview | null>(null)
const manualGuideArch = ref<'amd64' | 'arm64'>('amd64')

async function loadNodes() {
  loading.value = true
  try {
    nodesList.value = await api.listNodes()
  } catch (err) {
    toast.push('error', '加载节点列表失败', err instanceof Error ? err.message : String(err))
  } finally {
    loading.value = false
  }
}

async function handleCreateNode() {
  if (!newNode.id.trim() || !newNode.ssh_host.trim()) {
    toast.push('warn', '请填写节点 ID 与 SSH 地址')
    return
  }
  nodeBusy.value = true
  try {
    const resp = await api.createNode({
      id: newNode.id.trim(),
      display_name: newNode.display_name.trim() || newNode.id.trim(),
      ssh_host: newNode.ssh_host.trim(),
      ssh_port: Number(newNode.ssh_port) || 22,
      ssh_user: newNode.ssh_user.trim() || 'root',
      apps_root: newNode.apps_root.trim() || '/data/ai/apps',
      models_root: newNode.models_root.trim() || '/data/ai/models',
      bench_root: newNode.bench_root.trim() || '/data/ai/bench',
    })
    createdTokenInfo.value = { nodeId: resp.node.id, token: resp.agent_token }
    createNodeOpen.value = false
    newNode.id = ''
    newNode.display_name = ''
    newNode.ssh_host = ''
    newNode.ssh_port = 22
    newNode.ssh_user = 'root'
    toast.push('success', `节点 ${resp.node.id} 已注册`)
    await loadNodes()
    await cluster.refreshNow(false)
  } catch (err) {
    toast.push('error', '注册节点失败', err instanceof Error ? err.message : String(err))
  } finally {
    nodeBusy.value = false
  }
}

function openEditModal(no: NodeOverview) {
  editNodeTarget.value = no
  editForm.display_name = no.node.display_name || no.node.id
  editForm.ssh_host = no.node.ssh_host
  editForm.ssh_port = no.node.ssh_port || 22
  editForm.ssh_user = no.node.ssh_user || 'root'
  editForm.apps_root = no.node.apps_root || '/data/ai/apps'
  editForm.models_root = no.node.models_root || '/data/ai/models'
  editForm.bench_root = no.node.bench_root || '/data/ai/bench'
  editForm.status = no.node.status
}

async function handleUpdateNode() {
  if (!editNodeTarget.value) return
  if (!editForm.ssh_host.trim()) {
    toast.push('warn', 'SSH 地址不能为空')
    return
  }
  nodeBusy.value = true
  try {
    await api.updateNode(editNodeTarget.value.node.id, {
      display_name: editForm.display_name.trim() || editNodeTarget.value.node.id,
      ssh_host: editForm.ssh_host.trim(),
      ssh_port: Number(editForm.ssh_port) || 22,
      ssh_user: editForm.ssh_user.trim() || 'root',
      apps_root: editForm.apps_root.trim(),
      models_root: editForm.models_root.trim(),
      bench_root: editForm.bench_root.trim(),
      status: editForm.status,
    })
    toast.push('success', `节点 ${editNodeTarget.value.node.id} 配置已更新`)
    editNodeTarget.value = null
    await loadNodes()
    await cluster.refreshNow(false)
  } catch (err) {
    toast.push('error', '更新节点失败', err instanceof Error ? err.message : String(err))
  } finally {
    nodeBusy.value = false
  }
}

async function handleToggleMaintenance(no: NodeOverview) {
  const nextStatus = no.node.status === 'maintenance' ? (no.online ? 'online' : 'offline') : 'maintenance'
  try {
    await api.updateNode(no.node.id, { status: nextStatus })
    toast.push('info', `节点 ${no.node.id} 状态已设为 ${nextStatus}`)
    await loadNodes()
    await cluster.refreshNow(false)
  } catch (err) {
    toast.push('error', '修改节点状态失败', err instanceof Error ? err.message : String(err))
  }
}

async function handleDeleteNode() {
  if (!deleteNodeTarget.value) return
  const target = deleteNodeTarget.value
  nodeBusy.value = true
  try {
    await api.deleteNode(target.node.id, target.online)
    toast.push('info', `已注销节点 ${target.node.id}`)
    deleteNodeTarget.value = null
    await loadNodes()
    await cluster.refreshNow(false)
  } catch (err) {
    toast.push('error', '删除节点失败', err instanceof Error ? err.message : String(err))
  } finally {
    nodeBusy.value = false
  }
}

async function copyToken(tok: string) {
  const ok = await copyText(tok)
  toast.push(ok ? 'success' : 'error', ok ? '已复制 Agent Token' : '复制失败')
}

function defaultServerWSURL(): string {
  const proto = window.location.protocol === 'https:' ? 'wss:' : 'ws:'
  return `${proto}//${window.location.host}/api/v1/agent/connect`
}

function stopBootstrapPoll() {
  if (bootstrapPollTimer !== null) {
    window.clearTimeout(bootstrapPollTimer)
    bootstrapPollTimer = null
  }
}

const bootstrapProgress = computed<{ steps: BootstrapStep[]; message: string }>(() => {
  if (!bootstrapTask.value?.result_json) {
    return { steps: [], message: '' }
  }
  try {
    const parsed = JSON.parse(bootstrapTask.value.result_json) as {
      steps?: BootstrapStep[]
      message?: string
    }
    return {
      steps: parsed.steps ?? [],
      message: parsed.message ?? '',
    }
  } catch {
    return { steps: [], message: '' }
  }
})

function openBootstrapModal(no: NodeOverview) {
  stopBootstrapPoll()
  bootstrapTargetNode.value = no
  bootstrapError.value = ''
  bootstrapTask.value = null
  bootstrapForm.ssh_host = no.node.ssh_host
  bootstrapForm.ssh_port = no.node.ssh_port || 22
  bootstrapForm.ssh_user = no.node.ssh_user || 'root'
  bootstrapForm.auth_method = 'key'
  bootstrapForm.private_key = ''
  bootstrapForm.passphrase = ''
  bootstrapForm.password = ''
  bootstrapForm.server_ws_url = defaultServerWSURL()
  const knownToken = createdTokenInfo.value?.nodeId === no.node.id ? createdTokenInfo.value.token : ''
  bootstrapForm.agent_token = knownToken
  bootstrapForm.rotate_token = !knownToken
  bootstrapForm.apps_root = no.node.apps_root || '/data/ai/apps'
  bootstrapForm.models_root = no.node.models_root || '/data/ai/models'
  bootstrapForm.bench_root = no.node.bench_root || '/data/ai/bench'
  bootstrapForm.use_sudo = bootstrapForm.ssh_user !== 'root'
  bootstrapOpen.value = true
}

function closeBootstrapModal() {
  if (bootstrapBusy.value) return
  stopBootstrapPoll()
  bootstrapOpen.value = false
  bootstrapForm.private_key = ''
  bootstrapForm.passphrase = ''
  bootstrapForm.password = ''
  bootstrapForm.agent_token = ''
}

async function handleBootstrapSubmit() {
  if (!bootstrapTargetNode.value) return
  bootstrapError.value = ''
  bootstrapBusy.value = true
  stopBootstrapPoll()
  try {
    const resp = await api.bootstrapNode(bootstrapTargetNode.value.node.id, {
      ssh_host: bootstrapForm.ssh_host.trim(),
      ssh_port: Number(bootstrapForm.ssh_port) || 22,
      ssh_user: bootstrapForm.ssh_user.trim() || 'root',
      auth_method: bootstrapForm.auth_method,
      private_key: bootstrapForm.auth_method === 'key' ? bootstrapForm.private_key : undefined,
      passphrase: bootstrapForm.auth_method === 'key' && bootstrapForm.passphrase ? bootstrapForm.passphrase : undefined,
      password: bootstrapForm.auth_method === 'password' ? bootstrapForm.password : undefined,
      server_ws_url: bootstrapForm.server_ws_url.trim(),
      agent_token: bootstrapForm.agent_token.trim() || undefined,
      rotate_token: bootstrapForm.rotate_token,
      apps_root: bootstrapForm.apps_root.trim(),
      models_root: bootstrapForm.models_root.trim(),
      bench_root: bootstrapForm.bench_root.trim(),
      use_sudo: bootstrapForm.use_sudo,
    })
    bootstrapTask.value = resp.task
    bootstrapForm.private_key = ''
    bootstrapForm.passphrase = ''
    bootstrapForm.password = ''

    const poll = async () => {
      try {
        const latest = await api.getTask(resp.task_id)
        bootstrapTask.value = latest
        if (latest.status === 'running' || latest.status === 'pending') {
          bootstrapPollTimer = window.setTimeout(poll, 1000)
          return
        }
        bootstrapBusy.value = false
        if (latest.status === 'succeeded') {
          toast.push('success', `节点 ${latest.node_id} 离线装机并上线成功`)
          await loadNodes()
          await cluster.refreshNow(false)
        } else {
          bootstrapError.value = latest.error_msg || '离线装机失败'
          toast.push('error', `节点 ${latest.node_id} 离线装机失败`, latest.error_msg)
        }
      } catch (err) {
        bootstrapBusy.value = false
        bootstrapError.value = err instanceof Error ? err.message : String(err)
      }
    }
    bootstrapPollTimer = window.setTimeout(poll, 800)
  } catch (err) {
    bootstrapBusy.value = false
    bootstrapError.value = err instanceof Error ? err.message : String(err)
  }
}

function manualInstallCommand(no: NodeOverview): string {
  const tok =
    createdTokenInfo.value?.nodeId === no.node.id
      ? createdTokenInfo.value.token
      : '<YOUR_AGENT_TOKEN>'
  const binName =
    manualGuideArch.value === 'arm64' ? 'alcorops-agent-linux-arm64' : 'alcorops-agent-linux-amd64'
  const target = `${no.node.ssh_user || 'root'}@${no.node.ssh_host}`
  const portFlag = no.node.ssh_port && no.node.ssh_port !== 22 ? ` -P ${no.node.ssh_port}` : ''
  const sshPortFlag = no.node.ssh_port && no.node.ssh_port !== 22 ? ` -p ${no.node.ssh_port}` : ''
  return [
    `# 1. 上传 Linux/${manualGuideArch.value.toUpperCase()} 离线二进制与安装脚本至目标节点：`,
    `scp${portFlag} dist/${binName} deploy/agent/install-agent.sh deploy/agent/alcorops-agent.service ${target}:/tmp/`,
    ``,
    `# 2. 在目标节点执行离线安装并启用 systemd 服务（已包含节点配置的目录参数）：`,
    `ssh${sshPortFlag} ${target} 'cd /tmp && ALCOROPS_SERVER_URL=${defaultServerWSURL()} ALCOROPS_NODE_ID=${no.node.id} ALCOROPS_AGENT_TOKEN=${tok} ALCOROPS_APPS_ROOT=${no.node.apps_root || '/data/ai/apps'} ALCOROPS_MODELS_ROOT=${no.node.models_root || '/data/ai/models'} ALCOROPS_BENCH_ROOT=${no.node.bench_root || '/data/ai/bench'} bash install-agent.sh ./${binName} && rm -f /tmp/alcorops-agent-linux-* /tmp/alcorops-agent /tmp/install-agent.sh /tmp/alcorops-agent.service'`,
  ].join('\n')
}

async function copyManualGuide(no: NodeOverview) {
  const ok = await copyText(manualInstallCommand(no))
  toast.push(ok ? 'success' : 'error', ok ? '已复制手工离线装机命令' : '复制失败')
}

function nodeStatusLabel(no: NodeOverview): string {
  if (no.node.status === 'maintenance') return 'maintenance'
  if (no.node.status === 'online' || no.online) return 'online'
  return 'offline'
}

function nodeStatusDotClass(no: NodeOverview): string {
  const status = nodeStatusLabel(no)
  if (status === 'maintenance') return 'bg-amber-400'
  if (status === 'online') return 'bg-emerald-400'
  return 'bg-red-400'
}

function nodeStatusBadgeClass(no: NodeOverview): string {
  const status = nodeStatusLabel(no)
  if (status === 'maintenance') return 'border-amber-500/35 bg-amber-500/12 text-amber-300'
  if (status === 'online') return 'border-emerald-500/35 bg-emerald-500/12 text-emerald-300'
  return 'border-red-500/35 bg-red-500/12 text-red-400'
}

onMounted(() => {
  cluster.startStream()
  if (!cluster.overview) {
    void cluster.refreshNow(false)
  }
  void loadNodes()
})

onBeforeUnmount(() => {
  stopBootstrapPoll()
  cluster.stopStream()
})
</script>

<template>
  <AppShell crumb-section="节点管理" @refresh="loadNodes">
    <div class="flex flex-wrap items-end justify-between gap-4">
      <div>
        <h1 class="text-[26px] font-semibold tracking-tight text-[var(--fg)]">算力节点管理</h1>
        <p class="mt-1 text-[13px] text-[var(--muted)]">
          注册、编辑与注销算力节点，支持异构加速卡自动识别（海光 DCU / NVIDIA GPU / 华为昇腾 NPU / 寒武纪 MLU / 摩尔线程 MUSA / CPU）与 SSH+SFTP 离线装机。
        </p>
      </div>

      <button
        type="button"
        class="inline-flex h-9 items-center gap-1.5 rounded-lg border border-white/15 bg-[var(--accent-fill)] px-3.5 text-xs font-semibold text-white hover:bg-[#1d72d3]"
        @click="createNodeOpen = true"
      >
        <Plus :size="14" />
        <span>注册新节点</span>
      </button>
    </div>

    <div
      v-if="createdTokenInfo"
      class="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-emerald-500/40 bg-emerald-500/10 p-4"
    >
      <div class="min-w-0 space-y-1">
        <p class="text-xs font-semibold text-emerald-300">
          节点 {{ createdTokenInfo.nodeId }} 的一次性 Agent Token（请立即保存，关闭后不再完整展示）
        </p>
        <code class="mono block break-all text-xs text-[var(--fg)]">{{ createdTokenInfo.token }}</code>
      </div>
      <div class="flex flex-wrap items-center gap-2">
        <button
          type="button"
          class="inline-flex h-8 items-center gap-1 rounded-lg border border-emerald-500/40 bg-black/30 px-3 text-xs font-medium text-emerald-200 hover:bg-black/50"
          @click="copyToken(createdTokenInfo.token)"
        >
          <Copy :size="13" />
          <span>复制 Token</span>
        </button>
        <button
          type="button"
          class="inline-flex h-8 items-center gap-1 rounded-lg border border-[#1565BF]/60 bg-[#1565BF]/25 px-3 text-xs font-medium text-white hover:bg-[#1565BF]/40"
          @click="
            (() => {
              const hit = nodesList.find((item) => item.node.id === createdTokenInfo?.nodeId)
              if (hit) openBootstrapModal(hit)
            })()
          "
        >
          <UploadCloud :size="13" />
          <span>立即一键离线装机</span>
        </button>
        <button
          type="button"
          class="grid h-8 w-8 place-items-center rounded-lg text-emerald-300 hover:bg-black/30"
          @click="createdTokenInfo = null"
        >
          <X :size="14" />
        </button>
      </div>
    </div>

    <div class="flex items-center justify-between">
      <span class="mono text-xs text-[var(--muted)]">共 {{ nodesList.length }} 台注册算力节点</span>
    </div>

    <div v-if="loading && nodesList.length === 0" class="rounded-2xl border border-[var(--border)] bg-[var(--surface)] p-8 text-center text-xs text-[var(--muted)]">
      加载节点列表…
    </div>

    <div v-else-if="nodesList.length === 0" class="rounded-2xl border border-dashed border-[var(--border)] bg-[var(--surface)] p-8 text-center text-xs text-[var(--muted)]">
      暂无注册算力节点，点击右上角「注册新节点」添加服务器。
    </div>

    <div v-else class="grid gap-3 md:grid-cols-2">
      <div
        v-for="no in nodesList"
        :key="no.node.id"
        class="space-y-3 rounded-2xl border border-[var(--border)] bg-[var(--surface)] p-4"
      >
        <div class="flex items-start justify-between gap-2">
          <div class="min-w-0">
            <div class="flex flex-wrap items-center gap-2">
              <span
                class="h-2 w-2 shrink-0 rounded-full"
                :class="nodeStatusDotClass(no)"
              />
              <span class="mono truncate text-[15px] font-semibold text-[var(--fg)]">
                {{ no.node.display_name || no.node.id }}
              </span>
              <span
                v-if="no.node.display_name && no.node.display_name !== no.node.id"
                class="mono rounded bg-[var(--surface-3)] px-1.5 py-0.5 text-[10.5px] text-[var(--muted)]"
              >
                {{ no.node.id }}
              </span>
              <span
                class="mono rounded border px-1.5 py-0.5 text-[10.5px]"
                :class="nodeStatusBadgeClass(no)"
              >
                {{ nodeStatusLabel(no) }}
              </span>
            </div>
            <p class="mono mt-1 truncate text-xs text-[var(--muted)]">
              {{ no.node.ssh_user }}@{{ no.node.ssh_host }}:{{ no.node.ssh_port }}
            </p>
          </div>

          <div class="flex shrink-0 items-center gap-1.5">
            <button
              type="button"
              class="inline-flex h-7 items-center gap-1 rounded-md border border-[var(--border)] px-2 text-[11.5px] text-[var(--fg-2)] hover:bg-[var(--surface-2)]"
              title="编辑节点信息"
              @click="openEditModal(no)"
            >
              <Pencil :size="11.5" />
              <span>编辑</span>
            </button>
            <button
              type="button"
              class="h-7 rounded-md border border-[var(--border)] px-2.5 text-[11.5px] text-[var(--fg-2)] hover:bg-[var(--surface-2)]"
              @click="handleToggleMaintenance(no)"
            >
              {{ no.node.status === 'maintenance' ? '恢复调度' : '设维护' }}
            </button>
            <button
              type="button"
              class="grid h-7 w-7 place-items-center rounded-md border border-red-500/35 text-red-400 hover:bg-red-500/12"
              :title="no.online ? '断开并注销节点' : '删除节点'"
              @click="deleteNodeTarget = no"
            >
              <Trash2 :size="13" />
            </button>
          </div>
        </div>

        <div class="mono grid grid-cols-2 gap-2 rounded-xl border border-[var(--border-soft)] bg-[var(--surface-2)] p-3 text-[11.5px] text-[var(--fg-2)]">
          <div>硬件：{{ accelFullLabel(no.hardware?.accelerator || no.node.accelerator) }} ×{{ no.hardware?.cards.length || no.node.gpu_count }}</div>
          <div>Agent：{{ no.node.agent_version || '-' }}</div>
          <div>显存：{{ mibToGiB(no.hardware?.total_vram_used_mib || 0) }} / {{ mibToGiB(no.hardware?.total_vram_total_mib || no.node.gpu_count * no.node.gpu_vram_mib, 0) }} GiB</div>
          <div>服务数：{{ no.apps?.length ?? 0 }}</div>
          <div class="col-span-2 truncate text-[10.5px] text-[var(--muted)]" :title="`${no.node.apps_root} | ${no.node.models_root} | ${no.node.bench_root}`">
            目录：{{ no.node.apps_root }} · {{ no.node.models_root }}
          </div>
        </div>

        <div class="flex flex-wrap items-center justify-end gap-2 border-t border-[var(--border-soft)] pt-2.5">
          <button
            type="button"
            class="inline-flex h-8 items-center gap-1.5 rounded-lg border border-[var(--border)] px-3 text-xs font-medium text-[var(--fg-2)] hover:bg-[var(--surface-2)]"
            @click="manualGuideNode = no"
          >
            <Terminal :size="13" />
            <span>手工安装指引</span>
          </button>
          <button
            type="button"
            class="inline-flex h-8 items-center gap-1.5 rounded-lg border border-[#1565BF]/55 bg-[#1565BF]/18 px-3 text-xs font-semibold text-[var(--accent-ink)] hover:bg-[#1565BF]/30"
            @click="openBootstrapModal(no)"
          >
            <UploadCloud :size="13" />
            <span>一键离线装机</span>
          </button>
        </div>
      </div>
    </div>

    <!-- Register Node Modal -->
    <Teleport to="body">
      <Transition name="modal-fade">
        <div
          v-if="createNodeOpen"
          class="fixed inset-0 z-[75] flex items-center justify-center bg-black/70 p-4"
          @click.self="createNodeOpen = false"
        >
          <form
            class="modal-panel w-full max-w-[460px] space-y-4 rounded-2xl border border-[var(--border)] bg-[var(--bg-elev)] p-5"
            @submit.prevent="handleCreateNode"
          >
            <div class="flex items-center justify-between">
              <h3 class="text-base font-semibold">注册新算力节点</h3>
              <button type="button" class="text-[var(--muted)] hover:text-[var(--fg)]" @click="createNodeOpen = false">
                <X :size="16" />
              </button>
            </div>
            <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
              <div class="space-y-1">
                <label class="block text-xs font-medium text-[var(--fg-2)]">节点 ID（唯一标识）</label>
                <input v-model="newNode.id" type="text" required placeholder="gpu-node-01" class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[#0B0B0E] px-3 text-xs" />
              </div>
              <div class="space-y-1">
                <label class="block text-xs font-medium text-[var(--fg-2)]">显示名称（可选）</label>
                <input v-model="newNode.display_name" type="text" placeholder="训练推理节点 01" class="h-9 w-full rounded-lg border border-[var(--border)] bg-[#0B0B0E] px-3 text-xs" />
              </div>
              <div class="space-y-1 sm:col-span-2">
                <label class="block text-xs font-medium text-[var(--fg-2)]">SSH 地址 / Host</label>
                <input v-model="newNode.ssh_host" type="text" required placeholder="10.0.0.10" class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[#0B0B0E] px-3 text-xs" />
              </div>
              <div class="space-y-1">
                <label class="block text-xs font-medium text-[var(--fg-2)]">SSH 用户</label>
                <input v-model="newNode.ssh_user" type="text" class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[#0B0B0E] px-3 text-xs" />
              </div>
              <div class="space-y-1">
                <label class="block text-xs font-medium text-[var(--fg-2)]">SSH 端口</label>
                <input v-model.number="newNode.ssh_port" type="number" class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[#0B0B0E] px-3 text-xs" />
              </div>
              <div class="space-y-1 sm:col-span-2">
                <label class="block text-xs font-medium text-[var(--fg-2)]">服务目录（apps_root）</label>
                <input v-model="newNode.apps_root" type="text" class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[#0B0B0E] px-3 text-xs" />
              </div>
            </div>
            <div class="flex justify-end gap-2 pt-2">
              <button type="button" class="h-9 rounded-lg border border-[var(--border)] px-3.5 text-xs" @click="createNodeOpen = false">取消</button>
              <button type="submit" class="h-9 rounded-lg bg-[var(--accent-fill)] px-4 text-xs font-semibold text-white" :disabled="nodeBusy">
                {{ nodeBusy ? '注册中…' : '注册并生成 Token' }}
              </button>
            </div>
          </form>
        </div>
      </Transition>
    </Teleport>

    <!-- Edit Node Modal -->
    <Teleport to="body">
      <Transition name="modal-fade">
        <div
          v-if="editNodeTarget"
          class="fixed inset-0 z-[75] flex items-center justify-center bg-black/70 p-4"
          @click.self="editNodeTarget = null"
        >
          <form
            class="modal-panel w-full max-w-[480px] space-y-4 rounded-2xl border border-[var(--border)] bg-[var(--bg-elev)] p-5"
            @submit.prevent="handleUpdateNode"
          >
            <div class="flex items-center justify-between">
              <h3 class="text-base font-semibold">编辑节点 · <span class="mono">{{ editNodeTarget.node.id }}</span></h3>
              <button type="button" class="text-[var(--muted)] hover:text-[var(--fg)]" @click="editNodeTarget = null">
                <X :size="16" />
              </button>
            </div>
            <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
              <div class="space-y-1 sm:col-span-2">
                <label class="block text-xs font-medium text-[var(--fg-2)]">显示名称</label>
                <input v-model="editForm.display_name" type="text" required class="h-9 w-full rounded-lg border border-[var(--border)] bg-[#0B0B0E] px-3 text-xs" />
              </div>
              <div class="space-y-1 sm:col-span-2">
                <label class="block text-xs font-medium text-[var(--fg-2)]">SSH 地址 / Host</label>
                <input v-model="editForm.ssh_host" type="text" required class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[#0B0B0E] px-3 text-xs" />
              </div>
              <div class="space-y-1">
                <label class="block text-xs font-medium text-[var(--fg-2)]">SSH 用户</label>
                <input v-model="editForm.ssh_user" type="text" required class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[#0B0B0E] px-3 text-xs" />
              </div>
              <div class="space-y-1">
                <label class="block text-xs font-medium text-[var(--fg-2)]">SSH 端口</label>
                <input v-model.number="editForm.ssh_port" type="number" min="1" max="65535" required class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[#0B0B0E] px-3 text-xs" />
              </div>
              <div class="space-y-1 sm:col-span-2">
                <label class="block text-xs font-medium text-[var(--fg-2)]">服务目录 (apps_root)</label>
                <input v-model="editForm.apps_root" type="text" required class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[#0B0B0E] px-3 text-xs" />
              </div>
              <div class="space-y-1">
                <label class="block text-xs font-medium text-[var(--fg-2)]">模型目录 (models_root)</label>
                <input v-model="editForm.models_root" type="text" required class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[#0B0B0E] px-3 text-xs" />
              </div>
              <div class="space-y-1">
                <label class="block text-xs font-medium text-[var(--fg-2)]">压测目录 (bench_root)</label>
                <input v-model="editForm.bench_root" type="text" required class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[#0B0B0E] px-3 text-xs" />
              </div>
            </div>
            <div class="flex justify-end gap-2 pt-2">
              <button type="button" class="h-9 rounded-lg border border-[var(--border)] px-3.5 text-xs" @click="editNodeTarget = null">取消</button>
              <button type="submit" class="h-9 rounded-lg bg-[var(--accent-fill)] px-4 text-xs font-semibold text-white" :disabled="nodeBusy">
                {{ nodeBusy ? '保存中…' : '保存修改' }}
              </button>
            </div>
          </form>
        </div>
      </Transition>
    </Teleport>

    <ConfirmDialog
      :open="Boolean(deleteNodeTarget)"
      :title="deleteNodeTarget?.online ? '确认断开并注销在线节点？' : '确认删除节点？'"
      :message="
        deleteNodeTarget?.online
          ? `节点 ${deleteNodeTarget.node.id} 当前在线。确认后将断开其 Agent 隧道连接并从控制面注销（不会停止节点上正在运行的模型容器）。`
          : `将从控制面注销节点 ${deleteNodeTarget?.node.id} 及其历史关联任务记录。`
      "
      confirm-text="确认删除"
      :danger="true"
      :busy="nodeBusy"
      @cancel="deleteNodeTarget = null"
      @confirm="handleDeleteNode"
    />

    <!-- SSH+SFTP Bootstrap Modal -->
    <Teleport to="body">
      <Transition name="modal-fade">
        <div
          v-if="bootstrapOpen && bootstrapTargetNode"
          class="fixed inset-0 z-[76] flex items-center justify-center bg-black/75 p-4 backdrop-blur-[2px]"
          role="dialog"
          aria-modal="true"
          @click.self="closeBootstrapModal"
        >
          <div class="modal-panel flex max-h-[92vh] w-full max-w-[640px] flex-col overflow-hidden rounded-2xl border border-[var(--border)] bg-[var(--bg-elev)] shadow-[0_24px_64px_rgba(0,0,0,0.75)]">
            <div class="flex items-start justify-between gap-4 border-b border-[var(--border-soft)] px-5 py-4">
              <div>
                <h3 class="text-base font-semibold text-[var(--fg)]">
                  SSH+SFTP 一键离线装机 · <span class="mono">{{ bootstrapTargetNode.node.id }}</span>
                </h3>
                <p class="mt-0.5 text-xs text-[var(--muted)]">
                  由控制面经 SFTP 离线推送 <span class="mono">alcorops-agent</span> 二进制、配置与 systemd 单元并验证上线。
                </p>
              </div>
              <button
                type="button"
                class="grid h-8 w-8 place-items-center rounded-lg text-[var(--muted)] hover:bg-[var(--surface-2)]"
                :disabled="bootstrapBusy"
                @click="closeBootstrapModal"
              >
                <X :size="16" />
              </button>
            </div>

            <form class="flex-1 space-y-4 overflow-y-auto p-5 text-xs" @submit.prevent="handleBootstrapSubmit">
              <div class="flex items-start gap-2.5 rounded-xl border border-emerald-500/35 bg-emerald-500/10 px-3.5 py-2.5 text-emerald-200">
                <ShieldCheck :size="16" class="mt-0.5 shrink-0 text-emerald-400" />
                <span>
                  自动识别目标节点架构（<span class="mono">x86_64</span> / <span class="mono">aarch64</span>）并推送对应架构的离线二进制。SSH 私钥、临时密码与 Agent Token 仅在控制面本次内存装机流程中使用，<strong>绝不写入磁盘、数据库或审计日志</strong>。
                </span>
              </div>

              <div
                v-if="bootstrapError"
                class="rounded-xl border border-red-500/45 bg-red-500/12 px-3.5 py-2.5 text-red-200 break-words"
              >
                {{ bootstrapError }}
              </div>

              <div class="grid grid-cols-1 gap-3 sm:grid-cols-3">
                <div class="space-y-1 sm:col-span-1">
                  <label class="block font-medium text-[var(--fg-2)]">SSH 地址</label>
                  <input v-model="bootstrapForm.ssh_host" type="text" required class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[#0B0B0E] px-3" />
                </div>
                <div class="space-y-1">
                  <label class="block font-medium text-[var(--fg-2)]">SSH 端口</label>
                  <input v-model.number="bootstrapForm.ssh_port" type="number" min="1" max="65535" required class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[#0B0B0E] px-3" />
                </div>
                <div class="space-y-1">
                  <label class="block font-medium text-[var(--fg-2)]">SSH 用户</label>
                  <input v-model="bootstrapForm.ssh_user" type="text" required class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[#0B0B0E] px-3" />
                </div>
              </div>

              <div class="space-y-2.5 rounded-xl border border-[var(--border)] bg-[var(--surface)] p-3.5">
                <div class="flex items-center justify-between">
                  <span class="font-semibold text-[var(--fg-2)]">SSH 认证方式</span>
                  <div class="flex gap-1.5">
                    <button
                      type="button"
                      class="h-7 rounded-md border px-2.5 text-[11.5px]"
                      :class="bootstrapForm.auth_method === 'key' ? 'border-[#1565BF] bg-[#1565BF]/20 text-[var(--accent-ink)]' : 'border-[var(--border)] text-[var(--muted)]'"
                      @click="bootstrapForm.auth_method = 'key'"
                    >
                      SSH 私钥
                    </button>
                    <button
                      type="button"
                      class="h-7 rounded-md border px-2.5 text-[11.5px]"
                      :class="bootstrapForm.auth_method === 'password' ? 'border-[#1565BF] bg-[#1565BF]/20 text-[var(--accent-ink)]' : 'border-[var(--border)] text-[var(--muted)]'"
                      @click="bootstrapForm.auth_method = 'password'"
                    >
                      临时密码
                    </button>
                  </div>
                </div>

                <template v-if="bootstrapForm.auth_method === 'key'">
                  <div class="space-y-1">
                    <label class="block text-[var(--muted)]">PEM 私钥内容（OpenSSH / RSA / Ed25519）</label>
                    <textarea
                      v-model="bootstrapForm.private_key"
                      rows="4"
                      placeholder="-----BEGIN OPENSSH PRIVATE KEY-----"
                      class="mono w-full rounded-lg border border-[var(--border)] bg-[#0B0B0E] p-2.5 text-[11.5px]"
                    />
                  </div>
                  <div class="space-y-1">
                    <label class="block text-[var(--muted)]">私钥口令（如无请留空）</label>
                    <input v-model="bootstrapForm.passphrase" type="password" class="mono h-8 w-full rounded-lg border border-[var(--border)] bg-[#0B0B0E] px-3" />
                  </div>
                </template>
                <template v-else>
                  <div class="space-y-1">
                    <label class="block text-[var(--muted)]">SSH 临时密码</label>
                    <input v-model="bootstrapForm.password" type="password" class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[#0B0B0E] px-3" />
                  </div>
                </template>
              </div>

              <div class="space-y-1">
                <label class="block font-medium text-[var(--fg-2)]">控制面 WebSocket 出站地址（ALCOROPS_SERVER_URL）</label>
                <input v-model="bootstrapForm.server_ws_url" type="text" required class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[#0B0B0E] px-3" />
              </div>

              <div class="grid grid-cols-1 gap-3 sm:grid-cols-3">
                <div class="space-y-1">
                  <label class="block text-[var(--muted)]">服务目录（APPS_ROOT）</label>
                  <input v-model="bootstrapForm.apps_root" type="text" required class="mono h-8 w-full rounded-lg border border-[var(--border)] bg-[#0B0B0E] px-2.5 text-[11.5px]" />
                </div>
                <div class="space-y-1">
                  <label class="block text-[var(--muted)]">模型目录（MODELS_ROOT）</label>
                  <input v-model="bootstrapForm.models_root" type="text" required class="mono h-8 w-full rounded-lg border border-[var(--border)] bg-[#0B0B0E] px-2.5 text-[11.5px]" />
                </div>
                <div class="space-y-1">
                  <label class="block text-[var(--muted)]">压测目录（BENCH_ROOT）</label>
                  <input v-model="bootstrapForm.bench_root" type="text" required class="mono h-8 w-full rounded-lg border border-[var(--border)] bg-[#0B0B0E] px-2.5 text-[11.5px]" />
                </div>
              </div>

              <div class="space-y-2 rounded-xl border border-[var(--border)] bg-[var(--surface)] p-3.5">
                <label class="flex items-center gap-2 cursor-pointer select-none text-[var(--fg-2)]">
                  <input v-model="bootstrapForm.rotate_token" type="checkbox" class="h-4 w-4 rounded border-[var(--border)] bg-[#0B0B0E]" />
                  <span>自动轮换并签发新 Agent Token（SSH 连通后再原子更新控制面哈希）</span>
                </label>
                <div v-if="!bootstrapForm.rotate_token" class="space-y-1">
                  <label class="block text-[var(--muted)]">已有 Agent Token</label>
                  <input v-model="bootstrapForm.agent_token" type="password" placeholder="粘贴注册时生成的 Agent Token" class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[#0B0B0E] px-3" />
                </div>
                <label class="flex items-center gap-2 cursor-pointer select-none text-[var(--muted)]">
                  <input v-model="bootstrapForm.use_sudo" type="checkbox" class="h-4 w-4 rounded border-[var(--border)] bg-[#0B0B0E]" />
                  <span>非 root 用户使用免密 <span class="mono">sudo -n</span> 安装 systemd 服务</span>
                </label>
              </div>

              <div v-if="bootstrapProgress.steps.length > 0" class="space-y-2 rounded-xl border border-[var(--border)] bg-[#0B0B0E] p-3.5">
                <div class="flex items-center justify-between">
                  <span class="font-semibold text-[var(--fg)]">装机进度</span>
                  <span class="mono text-[11px] text-[var(--muted)]">{{ bootstrapTask?.status }}</span>
                </div>
                <div class="space-y-1.5">
                  <div
                    v-for="st in bootstrapProgress.steps"
                    :key="st.name"
                    class="flex items-center justify-between gap-2 rounded-lg border border-[var(--border-soft)] bg-[var(--surface)] px-3 py-2"
                  >
                    <div class="flex items-center gap-2">
                      <CheckCircle2 v-if="st.status === 'done'" :size="14" class="text-emerald-400" />
                      <Loader2 v-else-if="st.status === 'running'" :size="14" class="animate-spin text-amber-300" />
                      <XCircle v-else-if="st.status === 'failed'" :size="14" class="text-red-400" />
                      <span v-else class="h-2.5 w-2.5 rounded-full border border-[var(--muted)]" />
                      <span class="font-medium text-[var(--fg-2)]">{{ st.label }}</span>
                    </div>
                    <span class="mono max-w-[240px] truncate text-[11px] text-[var(--muted)]" :title="st.detail">
                      {{ st.detail || st.status }}
                    </span>
                  </div>
                </div>
              </div>

              <div class="flex items-center justify-end gap-2 border-t border-[var(--border-soft)] pt-3">
                <button
                  type="button"
                  class="h-9 rounded-lg border border-[var(--border)] px-3.5 text-xs text-[var(--fg-2)] hover:bg-[var(--surface-2)]"
                  :disabled="bootstrapBusy"
                  @click="closeBootstrapModal"
                >
                  关闭
                </button>
                <button
                  type="submit"
                  class="inline-flex h-9 items-center gap-1.5 rounded-lg bg-[var(--accent-fill)] px-4 text-xs font-semibold text-white hover:bg-[#1d72d3] disabled:opacity-50"
                  :disabled="bootstrapBusy"
                >
                  <UploadCloud :size="14" />
                  <span>{{ bootstrapBusy ? '装机执行中…' : '开始离线装机' }}</span>
                </button>
              </div>
            </form>
          </div>
        </div>
      </Transition>
    </Teleport>

    <!-- Manual Install Guide Modal -->
    <Teleport to="body">
      <Transition name="modal-fade">
        <div
          v-if="manualGuideNode"
          class="fixed inset-0 z-[76] flex items-center justify-center bg-black/75 p-4 backdrop-blur-[2px]"
          role="dialog"
          aria-modal="true"
          @click.self="manualGuideNode = null"
        >
          <div class="modal-panel w-full max-w-[680px] space-y-4 rounded-2xl border border-[var(--border)] bg-[var(--bg-elev)] p-5 shadow-[0_24px_64px_rgba(0,0,0,0.75)]">
            <div class="flex items-start justify-between gap-4">
              <div>
                <h3 class="text-base font-semibold text-[var(--fg)]">
                  手工离线安装指引 · <span class="mono">{{ manualGuideNode.node.id }}</span>
                </h3>
                <p class="mt-0.5 text-xs text-[var(--muted)]">
                  当目标节点无法从控制面直连 SSH 时，可在运维机直接拷贝静态二进制并执行 <span class="mono">install-agent.sh</span>。
                </p>
              </div>
              <button type="button" class="text-[var(--muted)] hover:text-[var(--fg)]" @click="manualGuideNode = null">
                <X :size="16" />
              </button>
            </div>

            <div class="flex items-center gap-2">
              <span class="text-xs text-[var(--muted)]">目标节点架构：</span>
              <button
                type="button"
                class="mono h-7 rounded-md border px-2.5 text-[11.5px]"
                :class="manualGuideArch === 'amd64' ? 'border-[#1565BF] bg-[#1565BF]/20 text-[var(--accent-ink)]' : 'border-[var(--border)] text-[var(--muted)]'"
                @click="manualGuideArch = 'amd64'"
              >
                Linux AMD64 (x86_64)
              </button>
              <button
                type="button"
                class="mono h-7 rounded-md border px-2.5 text-[11.5px]"
                :class="manualGuideArch === 'arm64' ? 'border-[#1565BF] bg-[#1565BF]/20 text-[var(--accent-ink)]' : 'border-[var(--border)] text-[var(--muted)]'"
                @click="manualGuideArch = 'arm64'"
              >
                Linux ARM64 (aarch64)
              </button>
            </div>

            <pre class="mono max-h-72 overflow-auto rounded-xl border border-[var(--border)] bg-[#08080A] p-4 text-[11.5px] leading-relaxed text-[var(--fg-2)] whitespace-pre-wrap break-all">{{ manualInstallCommand(manualGuideNode) }}</pre>

            <div class="flex justify-end gap-2">
              <button
                type="button"
                class="h-9 rounded-lg border border-[var(--border)] px-3.5 text-xs text-[var(--fg-2)]"
                @click="manualGuideNode = null"
              >
                关闭
              </button>
              <button
                type="button"
                class="inline-flex h-9 items-center gap-1.5 rounded-lg bg-[var(--accent-fill)] px-4 text-xs font-semibold text-white hover:bg-[#1d72d3]"
                @click="copyManualGuide(manualGuideNode)"
              >
                <Copy :size="13" />
                <span>一键复制命令</span>
              </button>
            </div>
          </div>
        </div>
      </Transition>
    </Teleport>
  </AppShell>
</template>
