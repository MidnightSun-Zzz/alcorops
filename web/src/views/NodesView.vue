<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import {
  ArrowUpCircle,
  CheckCircle2,
  Copy,
  KeyRound,
  Loader2,
  PackageMinus,
  Pencil,
  Plus,
  RotateCcw,
  ShieldCheck,
  Terminal,
  Trash2,
  UploadCloud,
  WifiOff,
  X,
  XCircle,
} from 'lucide-vue-next'
import * as api from '@/api/client'
import type { AgentSSHOperation, BootstrapStep, NodeOverview, Task } from '@/api/types'
import { useClusterStore } from '@/stores/cluster'
import { useToastStore } from '@/stores/toast'
import { accelFullLabel, copyText, formatDateTime, mibToGiB } from '@/utils/format'
import {
  getNodeStatusMeta,
  nodeCounts,
  nodeOfflineDuration,
  sortNodesByAttention,
} from '@/utils/nodeStatus'
import AppShell from '@/components/AppShell.vue'
import ConfirmDialog from '@/components/ConfirmDialog.vue'

const cluster = useClusterStore()
const toast = useToastStore()

const loading = ref(false)
const nodesList = ref<NodeOverview[]>([])
const nodeBusy = ref(false)

// Register Node
const createNodeOpen = ref(false)
const createJumpOpen = ref(false)
const createError = ref('')
function emptyNewNode() {
  return {
    id: '',
    display_name: '',
    ssh_host: '',
    ssh_port: 22,
    ssh_user: 'root',
    password: '',
    jump_host: '',
    jump_port: 22,
    jump_user: 'root',
    jump_password: '',
    apps_root: '/data/ai/apps',
    models_root: '/data/ai/models',
    bench_root: '/data/ai/bench',
  }
}
const newNode = reactive(emptyNewNode())

// Edit Node
const editNodeTarget = ref<NodeOverview | null>(null)
const editError = ref('')
const editForm = reactive({
  display_name: '',
  ssh_host: '',
  ssh_port: 22,
  ssh_user: 'root',
  password: '',
  jump_host: '',
  jump_port: 22,
  jump_user: 'root',
  jump_password: '',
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
const bootstrapOperation = ref<AgentSSHOperation>('install')
const operationLabels: Record<AgentSSHOperation, string> = {
  install: '安装节点代理',
  reinstall: '重新安装节点代理',
  uninstall: '卸载节点代理',
}
const bootstrapLabel = computed(() => operationLabels[bootstrapOperation.value])
const bootstrapServerWSURL = ref('')
const bootstrapBusy = ref(false)
const bootstrapError = ref('')
const bootstrapTask = ref<Task | null>(null)
let bootstrapPollTimer: number | null = null

// In-Band Tunnel Agent Upgrade
const upgradeOpen = ref(false)
const upgradeTargetNode = ref<NodeOverview | null>(null)
const upgradeBusy = ref(false)
const upgradeError = ref('')
const upgradeTask = ref<Task | null>(null)
let upgradePollTimer: number | null = null

const manualGuideNode = ref<NodeOverview | null>(null)
const manualGuideArch = ref<'amd64' | 'arm64'>('amd64')
const manualGuideToken = ref('')

function hasInstalledAgent(no: NodeOverview): boolean {
  return !no.node.agent_uninstalled
}

function agentStatusLabel(no: NodeOverview): string {
  if (no.node.agent_uninstalled) return no.node.last_seen_at ? '已卸载' : '未安装'
  return no.node.agent_version || '待接入'
}

function canTunnelUpgrade(no: NodeOverview): boolean {
  return !!(no.tunnel_upgrade && no.agent_update_available)
}

function startUpgrade(no: NodeOverview) {
  if (canTunnelUpgrade(no)) {
    openUpgradeModal(no)
  } else {
    openBootstrapModal(no, 'reinstall')
  }
}

const agentActionIcons = {
  upgrade: ArrowUpCircle,
  guide: Terminal,
  install: UploadCloud,
  reinstall: RotateCcw,
  uninstall: PackageMinus,
}

type NodeAgentAction = keyof typeof agentActionIcons

function agentActions(no: NodeOverview): NodeAgentAction[] {
  if (!hasInstalledAgent(no)) return ['install', 'guide']
  const actions: NodeAgentAction[] = []
  if (no.agent_upgrade_available && no.agent_target_version) {
    actions.push('upgrade')
  }
  actions.push('reinstall', 'uninstall')
  return actions
}

function agentActionDisabled(action: NodeAgentAction, no: NodeOverview): boolean {
  if (no.node.ssh_verified) return false
  if (action === 'upgrade') return !canTunnelUpgrade(no)
  return action === 'install' || action === 'reinstall' || action === 'uninstall'
}

function agentActionHint(action: NodeAgentAction, no: NodeOverview): string {
  if (agentActionDisabled(action, no)) return '节点未连接，请先编辑节点'
  if (action === 'upgrade') return `升级节点代理 · 可更新至 ${no.agent_target_version}`
  if (action === 'guide') return '手工安装指引'
  return operationLabels[action]
}

function runAgentAction(no: NodeOverview, action: NodeAgentAction) {
  if (agentActionDisabled(action, no)) return
  if (action === 'guide') {
    void openManualGuide(no)
  } else if (action === 'upgrade') {
    startUpgrade(no)
  } else {
    openBootstrapModal(no, action)
  }
}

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

function errorText(err: unknown): string {
  return err instanceof Error ? err.message : String(err)
}

function openCreateModal() {
  Object.assign(newNode, emptyNewNode())
  createJumpOpen.value = false
  createError.value = ''
  createNodeOpen.value = true
}

function closeCreateModal() {
  if (nodeBusy.value) return
  createNodeOpen.value = false
  newNode.password = ''
  newNode.jump_password = ''
}

async function handleCreateNode() {
  const useJump = createJumpOpen.value && newNode.jump_host.trim() !== ''
  createError.value = ''
  nodeBusy.value = true
  try {
    const resp = await api.createNode({
      id: newNode.id.trim(),
      display_name: newNode.display_name.trim() || newNode.id.trim(),
      ssh_host: newNode.ssh_host.trim(),
      ssh_port: Number(newNode.ssh_port) || 22,
      ssh_user: newNode.ssh_user.trim() || 'root',
      password: newNode.password || undefined,
      jump_host: useJump ? newNode.jump_host.trim() : undefined,
      jump_port: useJump ? Number(newNode.jump_port) || 22 : undefined,
      jump_user: useJump ? newNode.jump_user.trim() || 'root' : undefined,
      jump_password: useJump ? newNode.jump_password || undefined : undefined,
      apps_root: newNode.apps_root.trim() || '/data/ai/apps',
      models_root: newNode.models_root.trim() || '/data/ai/models',
      bench_root: newNode.bench_root.trim() || '/data/ai/bench',
    })
    createNodeOpen.value = false
    Object.assign(newNode, emptyNewNode())
    toast.push('success', `节点 ${resp.node.id} 已连接并保存`)
    await loadNodes()
    await cluster.refreshNow(false)
  } catch (err) {
    createError.value = errorText(err)
  } finally {
    nodeBusy.value = false
  }
}

let controlPublicKey = ''
async function copyControlPublicKey() {
  try {
    if (!controlPublicKey) controlPublicKey = (await api.getSSHPublicKey()).public_key
    const ok = await copyText(controlPublicKey)
    toast.push(ok ? 'success' : 'error', ok ? '已复制控制面公钥' : '复制失败')
  } catch (err) {
    toast.push('error', '获取控制面公钥失败', errorText(err))
  }
}

function openEditModal(no: NodeOverview) {
  editNodeTarget.value = no
  editError.value = ''
  editForm.password = ''
  editForm.jump_password = ''
  editForm.display_name = no.node.display_name || no.node.id
  editForm.ssh_host = no.node.ssh_host
  editForm.ssh_port = no.node.ssh_port || 22
  editForm.ssh_user = no.node.ssh_user || 'root'
  editForm.jump_host = no.node.jump_host || ''
  editForm.jump_port = no.node.jump_port || 22
  editForm.jump_user = no.node.jump_user || 'root'
  editForm.apps_root = no.node.apps_root || '/data/ai/apps'
  editForm.models_root = no.node.models_root || '/data/ai/models'
  editForm.bench_root = no.node.bench_root || '/data/ai/bench'
  editForm.status = no.node.status
}

async function handleUpdateNode() {
  if (!editNodeTarget.value) return
  const jumpHost = editForm.jump_host.trim()
  editError.value = ''
  nodeBusy.value = true
  try {
    await api.updateNode(editNodeTarget.value.node.id, {
      display_name: editForm.display_name.trim() || editNodeTarget.value.node.id,
      ssh_host: editForm.ssh_host.trim(),
      ssh_port: Number(editForm.ssh_port) || 22,
      ssh_user: editForm.ssh_user.trim() || 'root',
      password: editForm.password || undefined,
      jump_host: jumpHost,
      jump_port: Number(editForm.jump_port) || 22,
      jump_user: jumpHost ? editForm.jump_user.trim() || 'root' : '',
      jump_password: jumpHost ? editForm.jump_password || undefined : undefined,
      apps_root: editForm.apps_root.trim(),
      models_root: editForm.models_root.trim(),
      bench_root: editForm.bench_root.trim(),
      status: editForm.status,
    })
    toast.push('success', `节点 ${editNodeTarget.value.node.id} 已保存`)
    editNodeTarget.value = null
    await loadNodes()
    await cluster.refreshNow(false)
  } catch (err) {
    editError.value = errorText(err)
  } finally {
    nodeBusy.value = false
  }
}

function closeEditModal() {
  if (nodeBusy.value) return
  editNodeTarget.value = null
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
    await api.deleteNode(target.node.id)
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

function openBootstrapModal(no: NodeOverview, operation: AgentSSHOperation) {
  bootstrapOperation.value = operation
  stopBootstrapPoll()
  bootstrapTargetNode.value = no
  bootstrapError.value = ''
  bootstrapTask.value = null
  bootstrapServerWSURL.value = defaultServerWSURL()
  bootstrapOpen.value = true
}

function closeBootstrapModal() {
  if (bootstrapBusy.value) return
  stopBootstrapPoll()
  bootstrapOpen.value = false
}

async function handleBootstrapSubmit() {
  if (!bootstrapTargetNode.value) return
  bootstrapError.value = ''
  bootstrapBusy.value = true
  stopBootstrapPoll()
  try {
    const uninstall = bootstrapOperation.value === 'uninstall'
    const resp = await api.bootstrapNode(bootstrapTargetNode.value.node.id, {
      operation: bootstrapOperation.value,
      server_ws_url: uninstall ? undefined : bootstrapServerWSURL.value.trim(),
    })
    bootstrapTask.value = resp.task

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
          toast.push('success', `节点 ${latest.node_id} 已完成${bootstrapLabel.value}`)
          await loadNodes()
          await cluster.refreshNow(false)
        } else {
          bootstrapError.value = latest.error_msg || `${bootstrapLabel.value}失败`
        }
      } catch (err) {
        bootstrapBusy.value = false
        bootstrapError.value = errorText(err)
      }
    }
    bootstrapPollTimer = window.setTimeout(poll, 800)
  } catch (err) {
    bootstrapBusy.value = false
    bootstrapError.value = errorText(err)
  }
}

const bootstrapDone = computed(() => bootstrapTask.value?.status === 'succeeded')

function nodeTarget(no: NodeOverview): string {
  const n = no.node
  const target = `${n.ssh_user || 'root'}@${n.ssh_host}:${n.ssh_port || 22}`
  if (!n.jump_host) return target
  return `${target}（经 ${n.jump_user || n.ssh_user || 'root'}@${n.jump_host}:${n.jump_port || 22}）`
}

function stopUpgradePoll() {
  if (upgradePollTimer !== null) {
    window.clearTimeout(upgradePollTimer)
    upgradePollTimer = null
  }
}

const upgradeProgress = computed<{ steps: BootstrapStep[]; message: string }>(() => {
  if (!upgradeTask.value?.result_json) {
    return { steps: [], message: '' }
  }
  try {
    const parsed = JSON.parse(upgradeTask.value.result_json) as {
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

function openUpgradeModal(no: NodeOverview) {
  stopUpgradePoll()
  upgradeTargetNode.value = no
  upgradeError.value = ''
  upgradeTask.value = null
  upgradeOpen.value = true
}

function closeUpgradeModal() {
  if (upgradeBusy.value) return
  stopUpgradePoll()
  upgradeOpen.value = false
}

async function handleUpgradeSubmit() {
  if (!upgradeTargetNode.value) return
  upgradeError.value = ''
  upgradeBusy.value = true
  stopUpgradePoll()
  try {
    const resp = await api.upgradeNodeAgent(upgradeTargetNode.value.node.id)
    upgradeTask.value = resp.task

    const poll = async () => {
      try {
        const latest = await api.getTask(resp.task_id)
        upgradeTask.value = latest
        if (latest.status === 'running' || latest.status === 'pending') {
          upgradePollTimer = window.setTimeout(poll, 1000)
          return
        }
        upgradeBusy.value = false
        if (latest.status === 'succeeded') {
          toast.push('success', `节点 ${latest.node_id} 免 SSH 升级成功`)
          await loadNodes()
          await cluster.refreshNow(false)
        } else {
          upgradeError.value = latest.error_msg || '免 SSH 升级失败'
          toast.push('error', `节点 ${latest.node_id} 升级失败`, latest.error_msg)
        }
      } catch (err) {
        upgradeBusy.value = false
        upgradeError.value = err instanceof Error ? err.message : String(err)
      }
    }
    upgradePollTimer = window.setTimeout(poll, 800)
  } catch (err) {
    upgradeBusy.value = false
    upgradeError.value = err instanceof Error ? err.message : String(err)
  }
}

async function openManualGuide(no: NodeOverview) {
  manualGuideToken.value = ''
  manualGuideNode.value = no
  try {
    manualGuideToken.value = (await api.issueAgentToken(no.node.id)).agent_token
  } catch (err) {
    toast.push('error', '生成节点代理 Token 失败', errorText(err))
  }
}

function manualInstallCommand(no: NodeOverview): string {
  const tok = manualGuideToken.value || '<YOUR_AGENT_TOKEN>'
  const binName =
    manualGuideArch.value === 'arm64' ? 'alcorops-agent-linux-arm64' : 'alcorops-agent-linux-amd64'
  const target = `${no.node.ssh_user || 'root'}@${no.node.ssh_host}`
  const portFlag = no.node.ssh_port && no.node.ssh_port !== 22 ? ` -P ${no.node.ssh_port}` : ''
  const sshPortFlag = no.node.ssh_port && no.node.ssh_port !== 22 ? ` -p ${no.node.ssh_port}` : ''
  const jumpHost = (no.node.jump_host || '').trim()
  const jumpPort = no.node.jump_port && no.node.jump_port !== 22 ? `:${no.node.jump_port}` : ''
  const jumpSpec = jumpHost ? `${no.node.jump_user || no.node.ssh_user || 'root'}@${jumpHost}${jumpPort}` : ''
  const scpJumpFlag = jumpSpec ? ` -o ProxyJump=${jumpSpec}` : ''
  const sshJumpFlag = jumpSpec ? ` -J ${jumpSpec}` : ''
  return [
    `# 1. 上传 Linux/${manualGuideArch.value.toUpperCase()} 离线二进制与安装脚本至目标节点：`,
    `scp${portFlag}${scpJumpFlag} dist/${binName} deploy/agent/install-agent.sh deploy/agent/alcorops-agent.service ${target}:/tmp/`,
    ``,
    `# 2. 在目标节点执行离线安装并启用 systemd 服务（已包含节点配置的目录参数）：`,
    `ssh${sshPortFlag}${sshJumpFlag} ${target} 'cd /tmp && ALCOROPS_SERVER_URL=${defaultServerWSURL()} ALCOROPS_NODE_ID=${no.node.id} ALCOROPS_AGENT_TOKEN=${tok} ALCOROPS_APPS_ROOT=${no.node.apps_root || '/data/ai/apps'} ALCOROPS_MODELS_ROOT=${no.node.models_root || '/data/ai/models'} ALCOROPS_BENCH_ROOT=${no.node.bench_root || '/data/ai/bench'} bash install-agent.sh ./${binName} && rm -f /tmp/alcorops-agent-linux-* /tmp/alcorops-agent /tmp/install-agent.sh /tmp/alcorops-agent.service'`,
  ].join('\n')
}

async function copyManualGuide(no: NodeOverview) {
  const ok = await copyText(manualInstallCommand(no))
  toast.push(ok ? 'success' : 'error', ok ? '已复制手工离线装机命令' : '复制失败')
}

const sortedNodes = computed<NodeOverview[]>(() => sortNodesByAttention(nodesList.value))
const summary = computed(() => nodeCounts(nodesList.value))

watch(() => cluster.overview?.nodes, (nodes) => {
  if (nodes) nodesList.value = nodes
})

onMounted(() => {
  cluster.startStream()
  if (!cluster.overview) {
    void cluster.refreshNow(false)
  }
  void loadNodes()
})

onBeforeUnmount(() => {
  stopBootstrapPoll()
  stopUpgradePoll()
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
        class="inline-flex h-9 items-center gap-1.5 rounded-lg border border-white/15 bg-[var(--accent-fill)] px-3.5 text-xs font-semibold text-white hover:bg-[#8253C7]"
        @click="openCreateModal"
      >
        <Plus :size="14" />
        <span>注册新节点</span>
      </button>
    </div>

    <div class="flex flex-wrap items-center gap-x-3 gap-y-1.5">
      <span class="mono text-xs text-[var(--muted)]">共 {{ summary.total }} 台注册算力节点</span>
      <template v-if="summary.total > 0">
        <span class="mono inline-flex items-center gap-1.5 rounded-full border border-emerald-500/30 bg-emerald-500/10 px-2 py-0.5 text-[11px] text-emerald-300">
          <span class="h-1.5 w-1.5 rounded-full bg-emerald-400" />
          {{ summary.online }} 在线
        </span>
        <span
          v-if="summary.offline > 0"
          class="mono inline-flex items-center gap-1 rounded-full border border-red-500/45 bg-red-500/14 px-2 py-0.5 text-[11px] font-semibold text-red-300"
        >
          <WifiOff :size="11" aria-hidden="true" />
          {{ summary.offline }} 离线
        </span>
        <span
          v-if="summary.maintenance > 0"
          class="mono inline-flex items-center gap-1.5 rounded-full border border-amber-500/35 bg-amber-500/10 px-2 py-0.5 text-[11px] text-amber-300"
        >
          <span class="h-1.5 w-1.5 rounded-full bg-amber-400" />
          {{ summary.maintenance }} 维护中
        </span>
        <span
          v-if="summary.uninstalled > 0"
          class="mono inline-flex items-center gap-1.5 rounded-full border border-[var(--border)] bg-[var(--surface-2)] px-2 py-0.5 text-[11px] text-[var(--muted)]"
        >
          {{ summary.uninstalled }} 待接入/已卸载
        </span>
      </template>
    </div>

    <div v-if="loading && nodesList.length === 0" class="rounded-2xl border border-[var(--border)] bg-[var(--surface)] p-8 text-center text-xs text-[var(--muted)]">
      加载节点列表…
    </div>

    <div v-else-if="nodesList.length === 0" class="rounded-2xl border border-dashed border-[var(--border)] bg-[var(--surface)] p-8 text-center text-xs text-[var(--muted)]">
      暂无注册算力节点，点击右上角「注册新节点」添加服务器。
    </div>

    <div v-else class="grid gap-3 md:grid-cols-2">
      <div
        v-for="no in sortedNodes"
        :key="no.node.id"
        class="flex min-w-0 flex-col gap-3 rounded-2xl border bg-[var(--surface)] p-4 transition-colors"
        :class="
          getNodeStatusMeta(no).isAlert
            ? 'border-red-500/45 border-l-[3px] border-l-red-500'
            : getNodeStatusMeta(no).kind === 'maintenance'
              ? 'border-amber-500/40 border-l-[3px] border-l-amber-500'
              : 'border-[var(--border)]'
        "
      >
        <div class="flex items-start justify-between gap-2">
          <div class="min-w-0">
            <div class="flex flex-wrap items-center gap-2">
              <WifiOff
                v-if="getNodeStatusMeta(no).kind === 'offline'"
                :size="14"
                class="shrink-0 text-red-400"
                aria-hidden="true"
              />
              <span
                v-else
                class="h-2 w-2 shrink-0 rounded-full"
                :class="getNodeStatusMeta(no).dotClass"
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
                class="mono inline-flex items-center gap-1 rounded border px-1.5 py-0.5 text-[10.5px]"
                :class="getNodeStatusMeta(no).badgeClass"
              >
                {{ getNodeStatusMeta(no).label }}
              </span>
            </div>
            <p class="mono mt-1 truncate text-xs text-[var(--muted)]">
              {{ no.node.ssh_user }}@{{ no.node.ssh_host }}:{{ no.node.ssh_port }}
              <span v-if="no.node.jump_host" class="text-[var(--accent-ink)]">
                (经 {{ no.node.jump_user || no.node.ssh_user }}@{{ no.node.jump_host }}:{{ no.node.jump_port || 22 }})
              </span>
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
              class="grid h-7 w-7 place-items-center rounded-md border border-red-500/35 text-red-400 hover:bg-red-500/12 disabled:cursor-not-allowed disabled:opacity-40"
              aria-label="删除节点"
              :disabled="no.online || !no.node.agent_uninstalled"
              :title="no.node.agent_uninstalled && !no.online ? '删除节点' : '请先卸载节点代理'"
              @click="deleteNodeTarget = no"
            >
              <Trash2 :size="13" />
            </button>
          </div>
        </div>

        <div
          class="mono flex min-w-0 flex-wrap gap-x-4 gap-y-2 rounded-xl border p-3 text-[11.5px]"
          :class="
            getNodeStatusMeta(no).isAlert
              ? 'border-dashed border-red-500/30 bg-red-500/[0.04] text-[var(--muted)]'
              : 'border-[var(--border)] bg-[var(--surface)] text-[var(--fg-2)]'
          "
        >
          <div>硬件：{{ accelFullLabel(no.hardware?.accelerator || no.node.accelerator) }} ×{{ no.hardware?.cards.length || no.node.gpu_count || 0 }}</div>
          <div>
            显存：{{ mibToGiB(no.hardware?.total_vram_used_mib || 0) }} / {{ mibToGiB(no.hardware?.total_vram_total_mib || 0) }} GiB
            <span v-if="!no.online && hasInstalledAgent(no) && no.hardware" class="text-[10px]">(缓存)</span>
          </div>
          <div>服务数：{{ no.apps?.length ?? 0 }}</div>
          <div class="min-w-0 basis-full truncate text-[10.5px] text-[var(--muted)]" :title="`${no.node.apps_root} | ${no.node.models_root} | ${no.node.bench_root}`">
            目录：{{ no.node.apps_root }} · {{ no.node.models_root }}
          </div>
        </div>

        <div class="mt-auto flex flex-wrap items-end justify-between gap-x-3 gap-y-2 border-t border-[var(--border-soft)] pt-2.5">
          <div role="group" aria-label="节点代理操作" class="flex flex-wrap gap-1.5">
            <button
              v-for="action in agentActions(no)"
              :key="action"
              type="button"
              :aria-label="agentActionHint(action, no)"
              :aria-disabled="agentActionDisabled(action, no)"
              class="group relative inline-grid size-8 place-items-center rounded-lg border transition-colors"
              :class="{
                'cursor-not-allowed opacity-40': agentActionDisabled(action, no),
                'border-[#7042B3]/55 bg-[#7042B3]/18 text-[var(--accent-ink)] hover:bg-[#7042B3]/30': action === 'upgrade' || action === 'install',
                'border-red-500/45 bg-red-500/12 text-red-300 hover:bg-red-500/22': action === 'reinstall' && getNodeStatusMeta(no).isAlert && !agentActionDisabled(action, no),
                'border-[var(--border)] text-[var(--fg-2)] hover:bg-[var(--surface-2)]': action === 'guide' || (action === 'reinstall' && (!getNodeStatusMeta(no).isAlert || agentActionDisabled(action, no))),
                'border-[var(--border)] text-[var(--fg-2)] hover:border-red-500/35 hover:bg-red-500/10 hover:text-red-300': action === 'uninstall',
              }"
              @click="runAgentAction(no, action)"
            >
              <component :is="agentActionIcons[action]" :size="15" aria-hidden="true" />
              <span
                v-if="action === 'upgrade'"
                aria-hidden="true"
                class="absolute right-1 top-1 size-1.5 rounded-full bg-[var(--accent-ink)]"
              />
              <span
                aria-hidden="true"
                class="pointer-events-none invisible absolute bottom-full left-0 z-10 mb-1.5 w-max max-w-56 whitespace-normal rounded-md border border-[var(--border)] bg-[var(--surface-3)] px-2 py-1 text-left text-xs leading-snug text-[var(--fg)] group-hover:visible group-focus-visible:visible"
              >
                {{ agentActionHint(action, no) }}
              </span>
            </button>
          </div>
          <div class="mono ml-auto min-w-0 text-right text-[11.5px] text-[var(--fg-2)]">
            <div class="break-all">
              节点代理 {{ agentStatusLabel(no) }}
            </div>
            <div
              v-if="!no.online && hasInstalledAgent(no) && nodeOfflineDuration(no, cluster.nowMs)"
              class="text-[10.5px]"
              :class="getNodeStatusMeta(no).isAlert ? 'font-medium text-red-300' : 'text-amber-300'"
            >
              已离线 {{ nodeOfflineDuration(no, cluster.nowMs) }}
            </div>
            <div v-if="!no.online && hasInstalledAgent(no)" class="text-[10px] text-[var(--muted)]">
              {{ no.node.last_seen_at ? `上次上报 ${formatDateTime(no.node.last_seen_at)}` : '尚未收到心跳' }}
            </div>
          </div>
        </div>
      </div>
    </div>

    <!-- Register Node Modal -->
    <Teleport to="body">
      <Transition name="modal-fade">
        <div
          v-if="createNodeOpen"
          class="fixed inset-0 z-[75] flex items-center justify-center bg-[var(--scrim)] p-4"
          @click.self="closeCreateModal"
        >
          <form
            class="modal-panel w-full max-w-[480px] space-y-4 rounded-2xl border border-[var(--border)] bg-[var(--bg-elev)] p-5"
            @submit.prevent="handleCreateNode"
          >
            <div class="flex items-center justify-between">
              <h3 class="text-base font-semibold">注册新算力节点</h3>
              <button type="button" class="text-[var(--muted)] hover:text-[var(--fg)]" @click="closeCreateModal">
                <X :size="16" />
              </button>
            </div>
            <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
              <div class="space-y-1">
                <label class="block text-xs font-medium text-[var(--fg-2)]">节点 ID</label>
                <input v-model="newNode.id" type="text" required placeholder="gpu-node-01" class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[var(--field)] px-3 text-xs" />
              </div>
              <div class="space-y-1">
                <label class="block text-xs font-medium text-[var(--fg-2)]">显示名称</label>
                <input v-model="newNode.display_name" type="text" placeholder="可选" class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[var(--field)] px-3 text-xs" />
              </div>
              <div class="space-y-1 sm:col-span-2">
                <label class="block text-xs font-medium text-[var(--fg-2)]">SSH 地址</label>
                <input v-model="newNode.ssh_host" type="text" required placeholder="10.0.0.10" class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[var(--field)] px-3 text-xs" />
              </div>
              <div class="space-y-1">
                <label class="block text-xs font-medium text-[var(--fg-2)]">SSH 用户</label>
                <input v-model="newNode.ssh_user" type="text" required class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[var(--field)] px-3 text-xs" />
              </div>
              <div class="space-y-1">
                <label class="block text-xs font-medium text-[var(--fg-2)]">SSH 端口</label>
                <input v-model.number="newNode.ssh_port" type="number" min="1" max="65535" class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[var(--field)] px-3 text-xs" />
              </div>
              <div class="space-y-1 sm:col-span-2">
                <label class="block text-xs font-medium text-[var(--fg-2)]">SSH 密码</label>
                <input v-model="newNode.password" type="password" autocomplete="new-password" placeholder="可选，免密登录留空" class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[var(--field)] px-3 text-xs" />
              </div>
              <div class="sm:col-span-2 rounded-xl border border-[var(--border)] bg-[var(--surface)] p-3 space-y-2.5">
                <button
                  type="button"
                  class="flex w-full items-center justify-between text-left text-xs font-medium text-[var(--fg-2)]"
                  @click="createJumpOpen = !createJumpOpen"
                >
                  <span>跳板机（可选）</span>
                  <span class="mono text-[11px] text-[var(--muted)]">{{ createJumpOpen ? '收起' : '展开' }}</span>
                </button>
                <div v-if="createJumpOpen" class="grid grid-cols-1 gap-2.5 sm:grid-cols-3 pt-1">
                  <div class="space-y-1">
                    <label class="block text-[11px] text-[var(--muted)]">地址</label>
                    <input v-model="newNode.jump_host" type="text" class="mono h-8 w-full rounded-lg border border-[var(--border)] bg-[var(--field)] px-2.5 text-xs" />
                  </div>
                  <div class="space-y-1">
                    <label class="block text-[11px] text-[var(--muted)]">端口</label>
                    <input v-model.number="newNode.jump_port" type="number" min="1" max="65535" class="mono h-8 w-full rounded-lg border border-[var(--border)] bg-[var(--field)] px-2.5 text-xs" />
                  </div>
                  <div class="space-y-1">
                    <label class="block text-[11px] text-[var(--muted)]">用户</label>
                    <input v-model="newNode.jump_user" type="text" class="mono h-8 w-full rounded-lg border border-[var(--border)] bg-[var(--field)] px-2.5 text-xs" />
                  </div>
                  <div class="space-y-1 sm:col-span-3">
                    <label class="block text-[11px] text-[var(--muted)]">密码</label>
                    <input v-model="newNode.jump_password" type="password" autocomplete="new-password" placeholder="可选" class="mono h-8 w-full rounded-lg border border-[var(--border)] bg-[var(--field)] px-2.5 text-xs" />
                  </div>
                </div>
              </div>
              <div class="space-y-1 sm:col-span-2">
                <label class="block text-xs font-medium text-[var(--fg-2)]">服务目录</label>
                <input v-model="newNode.apps_root" type="text" class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[var(--field)] px-3 text-xs" />
              </div>
            </div>
            <div v-if="createError" class="rounded-lg border border-red-500/45 bg-red-500/12 px-3 py-2 text-xs text-red-200 break-words">
              {{ createError }}
            </div>
            <div class="flex items-center justify-between gap-2 pt-2">
              <button
                type="button"
                class="inline-flex h-8 items-center gap-1 rounded-lg px-2 text-[11.5px] text-[var(--muted)] hover:bg-[var(--surface-2)] hover:text-[var(--fg-2)]"
                @click="copyControlPublicKey"
              >
                <KeyRound :size="13" />
                <span>复制控制面公钥</span>
              </button>
              <div class="flex gap-2">
                <button type="button" class="h-9 rounded-lg border border-[var(--border)] px-3.5 text-xs" :disabled="nodeBusy" @click="closeCreateModal">取消</button>
                <button type="submit" class="h-9 rounded-lg bg-[var(--accent-fill)] px-4 text-xs font-semibold text-white disabled:opacity-50" :disabled="nodeBusy">
                  {{ nodeBusy ? '连接中…' : '连接并保存' }}
                </button>
              </div>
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
          class="fixed inset-0 z-[75] flex items-center justify-center bg-[var(--scrim)] p-4"
          @click.self="closeEditModal"
        >
          <form
            class="modal-panel w-full max-w-[480px] space-y-4 rounded-2xl border border-[var(--border)] bg-[var(--bg-elev)] p-5"
            @submit.prevent="handleUpdateNode"
          >
            <div class="flex items-center justify-between">
              <h3 class="text-base font-semibold">编辑节点 · <span class="mono">{{ editNodeTarget.node.id }}</span></h3>
              <button type="button" class="text-[var(--muted)] hover:text-[var(--fg)]" @click="closeEditModal">
                <X :size="16" />
              </button>
            </div>
            <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
              <div class="space-y-1 sm:col-span-2">
                <label class="block text-xs font-medium text-[var(--fg-2)]">显示名称</label>
                <input v-model="editForm.display_name" type="text" required class="h-9 w-full rounded-lg border border-[var(--border)] bg-[var(--field)] px-3 text-xs" />
              </div>
              <div class="space-y-1 sm:col-span-2">
                <label class="block text-xs font-medium text-[var(--fg-2)]">SSH 地址</label>
                <input v-model="editForm.ssh_host" type="text" required class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[var(--field)] px-3 text-xs" />
              </div>
              <div class="space-y-1">
                <label class="block text-xs font-medium text-[var(--fg-2)]">SSH 用户</label>
                <input v-model="editForm.ssh_user" type="text" required class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[var(--field)] px-3 text-xs" />
              </div>
              <div class="space-y-1">
                <label class="block text-xs font-medium text-[var(--fg-2)]">SSH 端口</label>
                <input v-model.number="editForm.ssh_port" type="number" min="1" max="65535" required class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[var(--field)] px-3 text-xs" />
              </div>
              <div class="space-y-1 sm:col-span-2">
                <label class="block text-xs font-medium text-[var(--fg-2)]">SSH 密码</label>
                <input v-model="editForm.password" type="password" autocomplete="new-password" :placeholder="editNodeTarget.node.has_password ? '已保存，留空不修改' : '可选，免密登录留空'" class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[var(--field)] px-3 text-xs" />
              </div>
              <div class="sm:col-span-2 rounded-xl border border-[var(--border)] bg-[var(--surface)] p-3 space-y-2">
                <div class="text-xs font-medium text-[var(--fg-2)]">跳板机（可选）</div>
                <div class="grid grid-cols-1 gap-2.5 sm:grid-cols-3">
                  <div class="space-y-1">
                    <label class="block text-[11px] text-[var(--muted)]">地址</label>
                    <input v-model="editForm.jump_host" type="text" class="mono h-8 w-full rounded-lg border border-[var(--border)] bg-[var(--field)] px-2.5 text-xs" />
                  </div>
                  <div class="space-y-1">
                    <label class="block text-[11px] text-[var(--muted)]">端口</label>
                    <input v-model.number="editForm.jump_port" type="number" min="1" max="65535" class="mono h-8 w-full rounded-lg border border-[var(--border)] bg-[var(--field)] px-2.5 text-xs" />
                  </div>
                  <div class="space-y-1">
                    <label class="block text-[11px] text-[var(--muted)]">用户</label>
                    <input v-model="editForm.jump_user" type="text" class="mono h-8 w-full rounded-lg border border-[var(--border)] bg-[var(--field)] px-2.5 text-xs" />
                  </div>
                  <div v-if="editForm.jump_host.trim()" class="space-y-1 sm:col-span-3">
                    <label class="block text-[11px] text-[var(--muted)]">密码</label>
                    <input v-model="editForm.jump_password" type="password" autocomplete="new-password" :placeholder="editNodeTarget.node.jump_has_password ? '已保存，留空不修改' : '可选'" class="mono h-8 w-full rounded-lg border border-[var(--border)] bg-[var(--field)] px-2.5 text-xs" />
                  </div>
                </div>
              </div>
              <div class="space-y-1 sm:col-span-2">
                <label class="block text-xs font-medium text-[var(--fg-2)]">服务目录</label>
                <input v-model="editForm.apps_root" type="text" required class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[var(--field)] px-3 text-xs" />
              </div>
              <div class="space-y-1">
                <label class="block text-xs font-medium text-[var(--fg-2)]">模型目录</label>
                <input v-model="editForm.models_root" type="text" required class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[var(--field)] px-3 text-xs" />
              </div>
              <div class="space-y-1">
                <label class="block text-xs font-medium text-[var(--fg-2)]">压测目录</label>
                <input v-model="editForm.bench_root" type="text" required class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[var(--field)] px-3 text-xs" />
              </div>
            </div>
            <div v-if="editError" class="rounded-lg border border-red-500/45 bg-red-500/12 px-3 py-2 text-xs text-red-200 break-words">
              {{ editError }}
            </div>
            <div class="flex justify-end gap-2 pt-2">
              <button type="button" class="h-9 rounded-lg border border-[var(--border)] px-3.5 text-xs" :disabled="nodeBusy" @click="closeEditModal">取消</button>
              <button type="submit" class="h-9 rounded-lg bg-[var(--accent-fill)] px-4 text-xs font-semibold text-white disabled:opacity-50" :disabled="nodeBusy">
                {{ nodeBusy ? '保存中…' : '保存' }}
              </button>
            </div>
          </form>
        </div>
      </Transition>
    </Teleport>

    <ConfirmDialog
      :open="Boolean(deleteNodeTarget)"
      title="确认删除节点？"
      :message="`将从控制面注销节点 ${deleteNodeTarget?.node.id} 及其关联任务记录。`"
      confirm-text="确认删除"
      :danger="true"
      :busy="nodeBusy"
      @cancel="deleteNodeTarget = null"
      @confirm="handleDeleteNode"
    />

    <!-- Agent Install / Uninstall Modal -->
    <Teleport to="body">
      <Transition name="modal-fade">
        <div
          v-if="bootstrapOpen && bootstrapTargetNode"
          class="fixed inset-0 z-[76] flex items-center justify-center bg-[var(--scrim)] p-4 backdrop-blur-[2px]"
          role="dialog"
          aria-modal="true"
          @click.self="closeBootstrapModal"
        >
          <form
            class="modal-panel w-full max-w-[520px] space-y-4 rounded-2xl border border-[var(--border)] bg-[var(--bg-elev)] p-5 text-xs shadow-[0_24px_64px_var(--shadow-lg)]"
            @submit.prevent="handleBootstrapSubmit"
          >
            <div class="flex items-start justify-between gap-4">
              <div class="min-w-0">
                <h3 class="text-base font-semibold text-[var(--fg)]">
                  {{ bootstrapLabel }} · <span class="mono">{{ bootstrapTargetNode.node.id }}</span>
                </h3>
                <p class="mono mt-0.5 truncate text-[11.5px] text-[var(--muted)]">{{ nodeTarget(bootstrapTargetNode) }}</p>
              </div>
              <button
                type="button"
                class="grid h-8 w-8 shrink-0 place-items-center rounded-lg text-[var(--muted)] hover:bg-[var(--surface-2)]"
                :disabled="bootstrapBusy"
                @click="closeBootstrapModal"
              >
                <X :size="16" />
              </button>
            </div>

            <p v-if="bootstrapOperation === 'uninstall'" class="text-[var(--fg-2)]">
              将停止并移除节点代理，推理容器与数据目录保留。
            </p>
            <div v-else class="space-y-1">
              <label class="block text-xs font-medium text-[var(--fg-2)]">控制面地址</label>
              <input v-model="bootstrapServerWSURL" type="text" required :disabled="bootstrapBusy || bootstrapDone" class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[var(--field)] px-3 text-xs" />
            </div>

            <div v-if="bootstrapProgress.steps.length > 0" class="space-y-1.5 rounded-xl border border-[var(--border)] bg-[var(--field)] p-3">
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

            <div v-if="bootstrapError" class="rounded-lg border border-red-500/45 bg-red-500/12 px-3 py-2 text-red-200 break-words">
              {{ bootstrapError }}
            </div>

            <div class="flex items-center justify-end gap-2 pt-1">
              <button
                type="button"
                class="h-9 rounded-lg border border-[var(--border)] px-3.5 text-xs text-[var(--fg-2)] hover:bg-[var(--surface-2)]"
                :disabled="bootstrapBusy"
                @click="closeBootstrapModal"
              >
                {{ bootstrapDone ? '完成' : '取消' }}
              </button>
              <button
                v-if="!bootstrapDone"
                type="submit"
                class="inline-flex h-9 items-center gap-1.5 rounded-lg px-4 text-xs font-semibold text-white disabled:opacity-50"
                :class="bootstrapOperation === 'uninstall' ? 'bg-red-700 hover:bg-red-600' : 'bg-[var(--accent-fill)] hover:bg-[#8253C7]'"
                :disabled="bootstrapBusy"
              >
                <Trash2 v-if="bootstrapOperation === 'uninstall'" :size="14" />
                <UploadCloud v-else :size="14" />
                <span>{{ bootstrapBusy ? '执行中…' : bootstrapError ? '重试' : bootstrapLabel }}</span>
              </button>
            </div>
          </form>
        </div>
      </Transition>
    </Teleport>

    <!-- Manual Install Guide Modal -->
    <Teleport to="body">
      <Transition name="modal-fade">
        <div
          v-if="manualGuideNode"
          class="fixed inset-0 z-[76] flex items-center justify-center bg-[var(--scrim)] p-4 backdrop-blur-[2px]"
          role="dialog"
          aria-modal="true"
          @click.self="manualGuideNode = null"
        >
          <div class="modal-panel w-full max-w-[680px] space-y-4 rounded-2xl border border-[var(--border)] bg-[var(--bg-elev)] p-5 shadow-[0_24px_64px_var(--shadow-lg)]">
            <div class="flex items-start justify-between gap-4">
              <div>
                <h3 class="text-base font-semibold text-[var(--fg)]">
                  手工安装 · <span class="mono">{{ manualGuideNode.node.id }}</span>
                </h3>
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
                :class="manualGuideArch === 'amd64' ? 'border-[#7042B3] bg-[#7042B3]/20 text-[var(--accent-ink)]' : 'border-[var(--border)] text-[var(--muted)]'"
                @click="manualGuideArch = 'amd64'"
              >
                Linux AMD64 (x86_64)
              </button>
              <button
                type="button"
                class="mono h-7 rounded-md border px-2.5 text-[11.5px]"
                :class="manualGuideArch === 'arm64' ? 'border-[#7042B3] bg-[#7042B3]/20 text-[var(--accent-ink)]' : 'border-[var(--border)] text-[var(--muted)]'"
                @click="manualGuideArch = 'arm64'"
              >
                Linux ARM64 (aarch64)
              </button>
            </div>

            <pre class="mono max-h-72 overflow-auto rounded-xl border border-[var(--border)] bg-[var(--code)] p-4 text-[11.5px] leading-relaxed text-[var(--fg-2)] whitespace-pre-wrap break-all">{{ manualInstallCommand(manualGuideNode) }}</pre>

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
                class="inline-flex h-9 items-center gap-1.5 rounded-lg bg-[var(--accent-fill)] px-4 text-xs font-semibold text-white hover:bg-[#8253C7]"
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

    <!-- In-Band Tunnel Agent Upgrade Modal -->
    <Teleport to="body">
      <Transition name="modal-fade">
        <div
          v-if="upgradeOpen && upgradeTargetNode"
          class="fixed inset-0 z-[76] flex items-center justify-center bg-[var(--scrim)] p-4 backdrop-blur-[2px]"
          role="dialog"
          aria-modal="true"
          @click.self="closeUpgradeModal"
        >
          <div class="modal-panel w-full max-w-[540px] space-y-4 rounded-2xl border border-[var(--border)] bg-[var(--bg-elev)] p-5 shadow-[0_24px_64px_var(--shadow-lg)] text-xs">
            <div class="flex items-start justify-between gap-4 border-b border-[var(--border-soft)] pb-3">
              <div>
                <h3 class="text-base font-semibold text-[var(--fg)]">
                  免 SSH 隧道升级节点代理 · <span class="mono">{{ upgradeTargetNode.node.id }}</span>
                </h3>
                <p class="mt-0.5 text-[var(--muted)]">
                  通过现有 WebSocket/Yamux 隧道直接下发新版二进制并校验重启，无需 SSH 跳板机与凭证。
                </p>
              </div>
              <button
                type="button"
                class="grid h-8 w-8 place-items-center rounded-lg text-[var(--muted)] hover:bg-[var(--surface-2)]"
                :disabled="upgradeBusy"
                @click="closeUpgradeModal"
              >
                <X :size="16" />
              </button>
            </div>

            <div class="mono grid grid-cols-2 gap-2.5 rounded-xl border border-[var(--border)] bg-[var(--surface)] p-3.5 text-[11.5px]">
              <div>目标架构：{{ upgradeTargetNode.arch || '-' }}</div>
              <div>当前版本：{{ upgradeTargetNode.node.agent_version || '-' }}</div>
              <div class="col-span-2">目标版本：{{ upgradeTargetNode.agent_target_version || '-' }}</div>
            </div>

            <div class="flex items-start gap-2 rounded-xl border border-emerald-500/35 bg-emerald-500/10 px-3.5 py-2.5 text-emerald-200">
              <ShieldCheck :size="15" class="mt-0.5 shrink-0 text-emerald-400" />
              <span>
                节点代理重启后会验证回连。验证超时会自动恢复上一版本。
              </span>
            </div>

            <div
              v-if="upgradeError"
              class="rounded-xl border border-red-500/45 bg-red-500/12 px-3.5 py-2.5 text-red-200 break-words"
            >
              {{ upgradeError }}
            </div>

            <div v-if="upgradeProgress.steps.length > 0" class="space-y-2 rounded-xl border border-[var(--border)] bg-[var(--field)] p-3.5">
              <div class="flex items-center justify-between">
                <span class="font-semibold text-[var(--fg)]">升级进度</span>
                <span class="mono text-[11px] text-[var(--muted)]">{{ upgradeTask?.status }}</span>
              </div>
              <div class="space-y-1.5">
                <div
                  v-for="st in upgradeProgress.steps"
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
                  <span class="mono max-w-[220px] truncate text-[11px] text-[var(--muted)]" :title="st.detail">
                    {{ st.detail || st.status }}
                  </span>
                </div>
              </div>
            </div>

            <div class="flex items-center justify-end gap-2 border-t border-[var(--border-soft)] pt-3">
              <button
                type="button"
                class="h-9 rounded-lg border border-[var(--border)] px-3.5 text-xs text-[var(--fg-2)] hover:bg-[var(--surface-2)]"
                :disabled="upgradeBusy"
                @click="closeUpgradeModal"
              >
                关闭
              </button>
              <button
                type="button"
                class="inline-flex h-9 items-center gap-1.5 rounded-lg bg-[var(--accent-fill)] px-4 text-xs font-semibold text-white hover:bg-[#8253C7] disabled:opacity-50"
                :disabled="upgradeBusy"
                @click="handleUpgradeSubmit"
              >
                <ArrowUpCircle :size="14" />
                <span>{{ upgradeBusy ? '升级中…' : '开始隧道升级' }}</span>
              </button>
            </div>
          </div>
        </div>
      </Transition>
    </Teleport>
  </AppShell>
</template>
