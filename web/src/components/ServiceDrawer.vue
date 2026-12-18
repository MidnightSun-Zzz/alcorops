<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import {
  Activity,
  AlertTriangle,
  Archive,
  Copy,
  History,
  Layers,
  Loader2,
  OctagonX,
  Play,
  Plus,
  RotateCcw,
  RotateCw,
  Settings2,
  ShieldCheck,
  Square,
  WifiOff,
  Wrench,
  X,
  XCircle,
} from 'lucide-vue-next'
import * as api from '@/api/client'
import type {
  AppSummary,
  InstanceActionType,
  InstanceSummary,
  RevisionInfo,
  RollbackPreflightResponse,
} from '@/api/types'
import { useAuthStore } from '@/stores/auth'
import { useClusterStore } from '@/stores/cluster'
import { useToastStore } from '@/stores/toast'
import { copyText, formatDateTime, formatDeviceLabel, healthMeta, instanceStatusMeta } from '@/utils/format'
import { getNodeStatusMeta, nodeLastSeenLabel, OFFLINE_ACTION_HINT } from '@/utils/nodeStatus'
import LogViewer from './LogViewer.vue'

const props = defineProps<{
  open: boolean
  nodeId: string
  appId: string
  instanceId: string
}>()

const emit = defineEmits<{
  close: []
  openConfig: [payload: { nodeId: string; app: AppSummary; instance: InstanceSummary }]
  openAddInstance: [payload: { nodeId: string; app: AppSummary }]
  confirmAction: [payload: { nodeId: string; app: AppSummary; instance: InstanceSummary; action: InstanceActionType; force?: boolean }]
}>()

const router = useRouter()
const auth = useAuthStore()
const cluster = useClusterStore()
const toast = useToastStore()

const activeTab = ref<'overview' | 'revisions'>('overview')
const showMaskedEnv = ref(false)
const revisions = ref<RevisionInfo[]>([])
const loadingRevisions = ref(false)
const rollbackTarget = ref<string | null>(null)
const rollbackPreflight = ref<RollbackPreflightResponse | null>(null)
const rollbackPreflightLoading = ref(false)
const rollbackPreflightError = ref('')
const rollingBack = ref(false)
const archiveOpen = ref(false)
const archiveStopRunning = ref(true)
const archiveNote = ref('')
const archiving = ref(false)
const togglingMulti = ref(false)
const settingsError = ref('')

const liveTarget = computed(() => cluster.findInstance(props.nodeId, props.appId, props.instanceId))
const nodeOverview = computed(() => liveTarget.value?.node ?? cluster.getNode(props.nodeId) ?? null)
const nodeOnline = computed(() => Boolean(nodeOverview.value?.online))
const nodeMeta = computed(() => (nodeOverview.value ? getNodeStatusMeta(nodeOverview.value) : null))
const app = computed(() => liveTarget.value?.app ?? null)
const instance = computed(() => liveTarget.value?.instance ?? null)

const hasDrift = computed(() =>
  (instance.value?.drift ?? []).some((d) => d !== 'legacy-container'),
)

const isLegacy = computed(() => Boolean(instance.value && !instance.value.managed && instance.value.status === 'running'))

const containerNames = computed(() => (instance.value?.containers ?? []).map((c) => c.name))

const opsCommands = computed(() => {
  if (!instance.value || !app.value) return []
  const primary = instance.value.containers?.[0]?.name || instance.value.project
  const cmds: { label: string; cmd: string }[] = [
    { label: '查看实时日志', cmd: `docker logs -f --tail 200 ${primary}` },
    { label: '容器状态检查', cmd: `docker compose -p ${instance.value.project} ps` },
  ]
  if (instance.value.port && app.value.network?.health_path) {
    cmds.push({
      label: '健康检查 curl',
      cmd: `curl -fsS http://127.0.0.1:${instance.value.port}${app.value.network.health_path}`,
    })
  }
  return cmds
})

const envEntries = computed(() => {
  const raw = instance.value?.env_masked ?? {}
  return Object.entries(raw).sort(([a], [b]) => a.localeCompare(b))
})

async function copyCmd(label: string, cmd: string) {
  const ok = await copyText(cmd)
  toast.push(ok ? 'success' : 'error', ok ? `已复制：${label}` : '复制失败')
}

async function fetchRevisions() {
  if (!props.nodeId || !props.appId || !nodeOnline.value) {
    loadingRevisions.value = false
    return
  }
  loadingRevisions.value = true
  try {
    revisions.value = await api.listRevisions(props.nodeId, props.appId)
  } catch (err) {
    toast.push('error', '加载历史快照失败', err instanceof Error ? err.message : String(err))
  } finally {
    loadingRevisions.value = false
  }
}

async function openRollbackModal(tag: string) {
  if (!nodeOnline.value) return
  rollbackTarget.value = tag
  rollbackPreflight.value = null
  rollbackPreflightError.value = ''
  rollbackPreflightLoading.value = true
  try {
    rollbackPreflight.value = await api.preflightRollback(props.nodeId, props.appId, { revision: tag })
  } catch (err) {
    rollbackPreflightError.value = err instanceof Error ? err.message : String(err)
  } finally {
    rollbackPreflightLoading.value = false
  }
}

function closeRollbackModal() {
  if (rollingBack.value) return
  rollbackTarget.value = null
  rollbackPreflight.value = null
  rollbackPreflightError.value = ''
}

async function executeRollback() {
  if (!rollbackTarget.value) return
  rollingBack.value = true
  try {
    const task = await api.rollbackAppAsync(props.nodeId, props.appId, {
      revision: rollbackTarget.value,
      no_wait: false,
    })
    cluster.trackTask(task)
    toast.push('info', `已提交回滚任务 ${props.appId}`, `目标快照 ${rollbackTarget.value}，正在任务中心追踪实例恢复进度`)
    rollbackTarget.value = null
    rollbackPreflight.value = null
    emit('close')
    void router.push({ path: '/tasks', query: { task: task.id } })
  } catch (err) {
    toast.push('error', '回滚失败', err instanceof Error ? err.message : String(err))
  } finally {
    rollingBack.value = false
  }
}

function viewAppTasks() {
  emit('close')
  void router.push({ path: '/tasks', query: { q: props.appId } })
}

const appRunningInstances = computed(() =>
  (app.value?.instances ?? []).filter((i) => i.status === 'running'),
)

const appHasLegacyRunning = computed(() =>
  appRunningInstances.value.some((i) => !i.managed),
)

function openArchiveModal() {
  if (!nodeOnline.value) return
  archiveStopRunning.value = appRunningInstances.value.length > 0
  archiveNote.value = ''
  archiveOpen.value = true
}

function closeArchiveModal() {
  if (archiving.value) return
  archiveOpen.value = false
}

async function executeArchive() {
  if (!app.value) return
  archiving.value = true
  try {
    const res = await api.archiveApp(props.nodeId, props.appId, {
      stop_running: archiveStopRunning.value,
      note: archiveNote.value.trim(),
    })
    toast.push('success', `服务 ${props.appId} 已归档`, `归档编号: ${res.archive_id}`)
    archiveOpen.value = false
    emit('close')
    await cluster.refreshNow(false)
  } catch (err) {
    toast.push('error', '归档服务失败', err instanceof Error ? err.message : String(err))
  } finally {
    archiving.value = false
  }
}

const isStopped = computed(() => {
  const st = instance.value?.status
  return st === 'exited' || st === 'not-created' || st === 'stopped'
})

function handleAction(action: InstanceActionType, force = false) {
  if (!app.value || !instance.value || !nodeOnline.value) return
  if (action === 'start' || action === 'stop' || action === 'recreate') {
    emit('confirmAction', { nodeId: props.nodeId, app: app.value, instance: instance.value, action, force })
    return
  }
  void cluster.triggerInstanceAction(props.nodeId, app.value.id, instance.value.instance_id, action)
}

async function handleToggleMultiInstance() {
  if (!app.value || togglingMulti.value || !nodeOnline.value) return
  settingsError.value = ''
  togglingMulti.value = true
  const nextVal = !app.value.multi_instance
  try {
    const resp = await api.updateAppSettings(props.nodeId, app.value.id, {
      multi_instance: nextVal,
    })
    toast.push(
      'success',
      resp.multi_instance ? `已开启 ${app.value.id} 多实例模式` : `已关闭 ${app.value.id} 多实例模式`,
      resp.multi_instance ? '现已解锁「+ 新增实例」扩容入口' : '',
    )
    await cluster.refreshNow(false)
  } catch (err) {
    const msg = err instanceof Error ? err.message : String(err)
    settingsError.value = msg
    toast.push('error', '切换多实例模式失败', msg, 6000)
  } finally {
    togglingMulti.value = false
  }
}

function onKeydown(e: KeyboardEvent) {
  if (e.key === 'Escape' && props.open && !rollbackTarget.value && !archiveOpen.value) {
    emit('close')
  }
}

watch(
  () => [props.open, props.nodeId, props.appId, props.instanceId],
  ([isOpen]) => {
    if (isOpen) {
      activeTab.value = 'overview'
      settingsError.value = ''
      window.addEventListener('keydown', onKeydown)
      document.body.style.overflow = 'hidden'
      if (nodeOnline.value) {
        void fetchRevisions()
      } else {
        revisions.value = []
      }
    } else {
      window.removeEventListener('keydown', onKeydown)
      document.body.style.overflow = ''
    }
  },
)

watch(nodeOnline, (online, prev) => {
  if (online && !prev && props.open) {
    void fetchRevisions()
  }
})

watch(activeTab, (tab) => {
  if (tab === 'revisions' && props.open) {
    void fetchRevisions()
  }
})

onBeforeUnmount(() => {
  window.removeEventListener('keydown', onKeydown)
  document.body.style.overflow = ''
})
</script>

<template>
  <Teleport to="body">
    <Transition name="drawer-scrim">
      <div
        v-if="open"
        class="fixed inset-0 z-50 bg-[var(--scrim)] backdrop-blur-[1px]"
        @click="emit('close')"
      />
    </Transition>

    <Transition name="drawer-slide">
      <aside
        v-if="open"
        class="fixed top-0 right-0 z-[55] flex h-dvh w-full max-w-[680px] flex-col border-l border-[var(--border)] bg-[var(--bg-elev)] shadow-[-24px_0_60px_var(--shadow-md)]"
        role="dialog"
        aria-modal="true"
        aria-label="服务实例详情"
      >
        <!-- Drawer Head -->
        <div class="flex items-start justify-between gap-4 border-b border-[var(--border)] px-5 py-4">
          <div class="min-w-0 space-y-1">
            <p class="mono flex flex-wrap items-center gap-1.5 text-[10.5px] font-semibold tracking-[0.12em] text-[var(--muted)] uppercase">
              <span>服务实例详情 · {{ nodeId }}</span>
              <span
                v-if="!nodeOnline && nodeMeta"
                class="inline-flex items-center gap-1 rounded border px-1.5 py-px text-[10px] tracking-normal normal-case"
                :class="nodeMeta.badgeClass"
              >
                <WifiOff v-if="nodeMeta.kind === 'offline'" :size="10" aria-hidden="true" />
                <span>{{ nodeMeta.label }}</span>
              </span>
            </p>
            <h2 class="truncate text-[19px] font-semibold tracking-tight text-[var(--fg)]">
              {{ app?.name || appId }}
              <span class="mono ml-1 text-sm font-normal text-[var(--muted)]">#{{ instanceId }}</span>
            </h2>
            <p v-if="instance && app" class="mono truncate text-xs text-[var(--muted)]">
              {{ instance.ref }} · {{ app.runtime }} · {{ instance.port ? `:${instance.port}` : '无端口' }} ·
              {{ formatDeviceLabel(instance.devices, app.accelerator?.type) }}
            </p>
          </div>

          <button
            type="button"
            class="grid h-8 w-8 shrink-0 place-items-center rounded-lg border border-[var(--border)] text-[var(--fg-2)] transition-colors hover:border-[var(--border-strong)] hover:bg-[var(--surface-2)] hover:text-[var(--fg)]"
            aria-label="关闭抽屉"
            @click="emit('close')"
          >
            <X :size="16" />
          </button>
        </div>

        <!-- Tabs -->
        <div class="flex items-center gap-1 border-b border-[var(--border-soft)] bg-[var(--surface)]/60 px-5 py-2">
          <button
            type="button"
            class="h-8 rounded-lg px-3 text-[13px] font-medium transition-colors"
            :class="
              activeTab === 'overview'
                ? 'bg-[#7042B3]/20 text-[var(--accent-ink)]'
                : 'text-[var(--muted)] hover:bg-[var(--surface-2)] hover:text-[var(--fg)]'
            "
            @click="activeTab = 'overview'"
          >
            概览与实时日志
          </button>
          <button
            type="button"
            class="inline-flex h-8 items-center gap-1.5 rounded-lg px-3 text-[13px] font-medium transition-colors"
            :class="
              activeTab === 'revisions'
                ? 'bg-[#7042B3]/20 text-[var(--accent-ink)]'
                : 'text-[var(--muted)] hover:bg-[var(--surface-2)] hover:text-[var(--fg)]'
            "
            @click="activeTab = 'revisions'"
          >
            <History :size="14" />
            <span>{{ nodeOnline ? `历史快照 (${revisions.length})` : '历史快照' }}</span>
          </button>
        </div>

        <!-- Drawer Body -->
        <div v-if="instance && app" class="flex-1 space-y-5 overflow-y-auto p-5">
          <div
            v-if="!nodeOnline"
            class="flex items-start gap-2 rounded-xl border px-3.5 py-2.5 text-xs leading-relaxed"
            :class="
              nodeMeta?.kind === 'maintenance'
                ? 'border-amber-500/40 bg-amber-500/10 text-amber-300'
                : 'border-red-500/40 bg-red-500/10 text-red-300'
            "
          >
            <WifiOff :size="14" class="mt-0.5 shrink-0" aria-hidden="true" />
            <span>
              节点 <strong class="mono font-semibold">{{ nodeId }}</strong> 当前离线（最后上报
              <span class="mono">{{ nodeOverview ? nodeLastSeenLabel(nodeOverview) : '-' }}</span>），以下仅展示缓存快照，启停、配置编辑、实时日志与历史快照已禁用。
            </span>
          </div>

          <!-- Tab 1: Overview & SSE Logs -->
          <template v-if="activeTab === 'overview'">
            <!-- Quick Actions -->
            <div v-if="auth.canOperate" class="flex flex-wrap items-center gap-2">
              <button
                type="button"
                class="inline-flex h-8 items-center gap-1.5 rounded-lg border border-[var(--border)] px-3 text-xs font-medium text-[var(--fg-2)] transition-colors hover:border-[var(--border-strong)] hover:bg-[var(--surface-2)] hover:text-[var(--fg)] disabled:cursor-not-allowed disabled:opacity-40"
                :disabled="!nodeOnline"
                :title="nodeOnline ? '编辑配置' : OFFLINE_ACTION_HINT"
                @click="emit('openConfig', { nodeId, app, instance })"
              >
                <Settings2 :size="14" />
                <span>编辑配置</span>
              </button>

              <button
                v-if="app.multi_instance"
                type="button"
                class="inline-flex h-8 items-center gap-1.5 rounded-lg border border-[#7042B3]/45 bg-[#7042B3]/14 px-3 text-xs font-medium text-[var(--accent-ink)] transition-colors hover:bg-[#7042B3]/24 disabled:cursor-not-allowed disabled:opacity-40"
                :disabled="!nodeOnline"
                :title="nodeOnline ? '新增实例' : OFFLINE_ACTION_HINT"
                @click="emit('openAddInstance', { nodeId, app })"
              >
                <Plus :size="14" />
                <span>新增实例</span>
              </button>

              <button
                v-if="isStopped"
                type="button"
                class="inline-flex h-8 items-center gap-1.5 rounded-lg border border-white/15 bg-[var(--accent-fill)] px-3 text-xs font-semibold text-white hover:bg-[#8253C7] disabled:cursor-not-allowed disabled:opacity-40"
                :disabled="!nodeOnline"
                :title="nodeOnline ? '启动实例' : OFFLINE_ACTION_HINT"
                @click="handleAction('start')"
              >
                <Play :size="13" />
                <span>启动实例</span>
              </button>

              <template v-else>
                <button
                  type="button"
                  class="inline-flex h-8 items-center gap-1.5 rounded-lg border border-[var(--border)] px-3 text-xs font-medium text-[var(--fg-2)] hover:bg-[var(--surface-2)] disabled:cursor-not-allowed disabled:opacity-40"
                  :disabled="!nodeOnline"
                  :title="nodeOnline ? '重启实例' : OFFLINE_ACTION_HINT"
                  @click="handleAction('restart')"
                >
                  <RotateCw :size="13" />
                  <span>重启</span>
                </button>
                <button
                  type="button"
                  class="inline-flex h-8 items-center gap-1.5 rounded-lg border border-[var(--border)] px-3 text-xs font-medium text-[var(--fg-2)] hover:bg-[var(--surface-2)] disabled:cursor-not-allowed disabled:opacity-40"
                  :disabled="!nodeOnline || !instance.managed"
                  :title="!nodeOnline ? OFFLINE_ACTION_HINT : !instance.managed ? '老业务 legacy 容器受保护，禁止重建' : '强制重建容器'"
                  @click="handleAction('recreate')"
                >
                  <Wrench :size="13" />
                  <span>强制重建</span>
                </button>
                <button
                  type="button"
                  class="inline-flex h-8 items-center gap-1.5 rounded-lg border border-red-500/40 px-3 text-xs font-medium text-red-400 hover:bg-red-500/12 disabled:cursor-not-allowed disabled:opacity-40"
                  :disabled="!nodeOnline || !instance.managed"
                  :title="!nodeOnline ? OFFLINE_ACTION_HINT : !instance.managed ? '老业务 legacy 容器受保护，禁止直接停止' : '优雅停止实例'"
                  @click="handleAction('stop', false)"
                >
                  <Square :size="12" />
                  <span>停止实例</span>
                </button>
                <button
                  type="button"
                  class="inline-flex h-8 items-center gap-1.5 rounded-lg border border-red-500/55 bg-red-500/15 px-3 text-xs font-semibold text-red-300 hover:bg-red-500/25 disabled:cursor-not-allowed disabled:opacity-40"
                  :disabled="!nodeOnline || !instance.managed"
                  :title="!nodeOnline ? OFFLINE_ACTION_HINT : instance.managed ? '立即发送 SIGKILL 强制终止容器并释放显存' : '老业务 legacy 容器受保护，禁止直接停止'"
                  @click="handleAction('stop', true)"
                >
                  <OctagonX :size="13" />
                  <span>强制停止</span>
                </button>
              </template>

              <button
                type="button"
                class="ml-auto inline-flex h-8 items-center gap-1.5 rounded-lg border border-[var(--border)] px-3 text-xs font-medium text-[var(--fg-2)] hover:bg-[var(--surface-2)]"
                @click="viewAppTasks"
              >
                <Activity :size="13" />
                <span>查看任务</span>
              </button>
              <button
                type="button"
                class="inline-flex h-8 items-center gap-1.5 rounded-lg border border-red-500/35 px-3 text-xs font-medium text-red-300 hover:bg-red-500/12 disabled:cursor-not-allowed disabled:opacity-40"
                :disabled="!nodeOnline"
                :title="nodeOnline ? '下线并归档服务' : OFFLINE_ACTION_HINT"
                @click="openArchiveModal"
              >
                <Archive :size="13" />
                <span>下线并归档</span>
              </button>
            </div>

            <!-- Pending Drift Banner -->
            <div
              v-if="hasDrift"
              class="space-y-2.5 rounded-xl border border-amber-500/45 bg-amber-500/10 p-3.5"
            >
              <div class="flex items-center gap-2 text-[13px] font-semibold text-amber-300">
                <AlertTriangle :size="15" />
                <span>检测到配置漂移（待重建生效）</span>
              </div>
              <div class="flex flex-wrap gap-1.5">
                <span
                  v-for="d in instance.drift"
                  :key="d"
                  class="mono rounded border border-amber-500/35 bg-[var(--inset)] px-2 py-0.5 text-[11px] text-amber-200"
                >
                  {{ d }}
                </span>
              </div>
              <div v-if="auth.canOperate && instance.managed" class="flex items-center gap-3 pt-0.5">
                <button
                  type="button"
                  class="inline-flex h-8 items-center gap-1.5 rounded-lg bg-amber-500 px-3 text-xs font-semibold text-black transition-colors hover:bg-amber-400 disabled:cursor-not-allowed disabled:opacity-45"
                  :disabled="!nodeOnline"
                  :title="nodeOnline ? '立即重建生效' : OFFLINE_ACTION_HINT"
                  @click="handleAction('recreate')"
                >
                  <Wrench :size="13" />
                  <span>立即重建生效</span>
                </button>
                <span class="text-xs text-amber-200/80">将基于最新 .env 与 compose.yaml 执行 --pull never 重建</span>
              </div>
            </div>

            <!-- Legacy container info banner -->
            <div
              v-else-if="isLegacy"
              class="rounded-xl border border-amber-500/35 bg-amber-500/8 px-3.5 py-2.5 text-xs leading-relaxed text-amber-200/90"
            >
              当前实例运行着平台外启动的 <span class="mono font-semibold">(legacy)</span> 容器，AlcorOps 已自动锁定停止/重建操作，避免意外中断现网业务。
            </div>

            <!-- Multi-Instance Toggle Card -->
            <div class="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-[var(--border)] bg-[var(--surface)] px-3.5 py-2.5">
              <div class="min-w-0 flex-1 space-y-0.5">
                <div class="flex items-center gap-2 text-xs font-semibold text-[var(--fg)]">
                  <Layers :size="14" class="text-[var(--accent-ink)]" />
                  <span>多实例模式（<span class="mono">service.yaml · multi_instance</span>）</span>
                  <span
                    class="mono rounded-full border px-2 py-0.5 text-[10px]"
                    :class="app.multi_instance ? 'border-emerald-500/35 bg-emerald-500/12 text-emerald-300' : 'border-[var(--border)] bg-[var(--surface-2)] text-[var(--muted)]'"
                  >
                    {{ app.multi_instance ? '已开启' : '单实例' }}
                  </span>
                </div>
                <p class="text-[11px] text-[var(--muted)]">
                  开启前自动校验 <span class="mono">compose.yaml</span> 已参数化 <span class="mono">${COMPOSE_PROJECT_NAME}</span> 与端口变量，免 SSH 解锁「+ 新增实例」。
                </p>
                <p v-if="settingsError" class="text-[11px] text-red-300">{{ settingsError }}</p>
              </div>
              <button
                v-if="auth.canOperate"
                type="button"
                class="h-8 shrink-0 rounded-lg border px-3 text-xs font-medium transition-colors disabled:opacity-50"
                :class="
                  app.multi_instance
                    ? 'border-[var(--border)] bg-[var(--surface-2)] text-[var(--fg-2)] hover:border-amber-500/50 hover:text-amber-200'
                    : 'border-[#7042B3]/55 bg-[#7042B3]/18 text-[var(--accent-ink)] hover:bg-[#7042B3]/30'
                "
                :disabled="!nodeOnline || togglingMulti"
                :title="nodeOnline ? undefined : OFFLINE_ACTION_HINT"
                @click="handleToggleMultiInstance"
              >
                {{ togglingMulti ? '更新中…' : app.multi_instance ? '切回单实例' : '开启多实例' }}
              </button>
            </div>

            <!-- Real-time SSE Log Stream -->
            <section class="space-y-2">
              <h3 class="mono text-[10.5px] font-semibold tracking-[0.1em] text-[var(--muted)] uppercase">
                实时容器日志（SSE）
              </h3>
              <LogViewer
                :node-id="nodeId"
                :app-id="appId"
                :instance-id="instanceId"
                :container-names="containerNames"
                :instance-status="instance.status"
                :node-online="nodeOnline"
              />
            </section>

            <!-- Container Breakdown -->
            <section class="space-y-2">
              <h3 class="mono text-[10.5px] font-semibold tracking-[0.1em] text-[var(--muted)] uppercase">
                容器明细 ({{ instance.containers.length }})<span v-if="!nodeOnline" class="ml-1.5 normal-case text-red-300/90">· 离线前缓存</span>
              </h3>
              <div class="divide-y divide-[var(--border-soft)] overflow-hidden rounded-xl border border-[var(--border)] bg-[var(--surface)]">
                <div
                  v-for="c in instance.containers"
                  :key="c.name"
                  class="space-y-1.5 px-3.5 py-3"
                >
                  <div class="flex flex-wrap items-center justify-between gap-2">
                    <div class="flex items-center gap-2 min-w-0">
                      <span class="mono truncate text-[13px] font-semibold text-[var(--fg)]">{{ c.name }}</span>
                      <span class="mono rounded border border-[var(--border)] bg-[var(--surface-2)] px-1.5 py-0.5 text-[10px] text-[var(--muted)]">
                        {{ c.role }} / {{ c.compose_service }}
                      </span>
                      <span
                        v-if="!c.managed && c.status === 'running'"
                        class="mono rounded border border-dashed border-amber-500/40 px-1.5 py-0.5 text-[10px] text-amber-300"
                      >
                        legacy
                      </span>
                    </div>

                    <div class="mono flex items-center gap-2 text-[11px]">
                      <span
                        :class="
                          !nodeOnline
                            ? 'text-[var(--muted)]'
                            : {
                                'text-emerald-400': instanceStatusMeta(c.status).tone === 'running',
                                'text-amber-300': instanceStatusMeta(c.status).tone === 'pending',
                                'text-red-400': instanceStatusMeta(c.status).tone === 'error',
                                'text-[var(--muted)]': instanceStatusMeta(c.status).tone === 'stopped',
                              }
                        "
                      >
                        {{ nodeOnline ? c.status : `离线前 ${c.status}` }}
                      </span>
                      <span v-if="c.status === 'running' && healthMeta(c.health).tone !== 'none'" class="text-[var(--muted)]">
                        · {{ c.health }}
                      </span>
                      <span v-if="c.uptime && c.uptime !== '-'" class="text-[var(--muted)]">
                        · {{ c.uptime }}
                      </span>
                    </div>
                  </div>

                  <p v-if="c.image" class="mono truncate text-[11px] text-[var(--muted)]">
                    镜像：{{ c.image }}
                  </p>
                  <p v-if="c.oom_killed || (c.exit_code && c.exit_code !== 0)" class="mono text-[11px] text-red-300">
                    exit_code={{ c.exit_code }}{{ c.oom_killed ? ' · OOMKilled' : '' }}
                  </p>
                  <p v-if="c.last_health_log" class="mono rounded bg-[var(--inset)] p-2 text-[11px] text-[var(--fg-2)] break-all">
                    {{ c.last_health_log }}
                  </p>
                </div>
              </div>
            </section>

            <!-- Common Ops Commands -->
            <section class="space-y-2">
              <h3 class="mono text-[10.5px] font-semibold tracking-[0.1em] text-[var(--muted)] uppercase">
                常用运维命令
              </h3>
              <div class="grid gap-2">
                <div
                  v-for="item in opsCommands"
                  :key="item.label"
                  class="flex items-center gap-2 rounded-lg border border-[var(--border)] bg-[var(--code)] px-3 py-2"
                >
                  <div class="min-w-0 flex-1">
                    <span class="block text-[10.5px] text-[var(--muted)]">{{ item.label }}</span>
                    <code class="mono block overflow-x-auto text-xs text-[var(--fg-2)] whitespace-nowrap">{{ item.cmd }}</code>
                  </div>
                  <button
                    type="button"
                    class="grid h-7 w-7 shrink-0 place-items-center rounded-md text-[var(--muted)] transition-colors hover:bg-[var(--surface-3)] hover:text-[var(--fg)]"
                    :title="`复制${item.label}`"
                    @click="copyCmd(item.label, item.cmd)"
                  >
                    <Copy :size="14" />
                  </button>
                </div>
              </div>
            </section>

            <!-- Masked Env -->
            <section class="space-y-2">
              <button
                type="button"
                class="mono text-[11px] font-medium text-[var(--accent-ink)] hover:underline"
                @click="showMaskedEnv = !showMaskedEnv"
              >
                {{ showMaskedEnv ? '收起当前环境变量（已脱敏）' : `展开当前环境变量（${envEntries.length} 项 · 已脱敏）` }}
              </button>
              <div
                v-if="showMaskedEnv"
                class="divide-y divide-[var(--border-soft)] overflow-hidden rounded-xl border border-[var(--border)] bg-[var(--surface)]"
              >
                <div
                  v-for="[k, v] in envEntries"
                  :key="k"
                  class="grid grid-cols-[170px_minmax(0,1fr)] gap-3 px-3 py-1.5 text-xs"
                >
                  <span class="mono truncate text-[var(--muted)]">{{ k }}</span>
                  <span class="mono break-all text-[var(--fg-2)]">{{ v || '""' }}</span>
                </div>
              </div>
            </section>
          </template>

          <!-- Tab 2: Revisions & Rollback -->
          <template v-else>
            <div class="flex items-center justify-between">
              <p class="text-xs text-[var(--muted)]">
                配置变更或重建前自动归档节点 <span class="mono text-[var(--fg-2)]">.revisions/</span> 快照，回滚将恢复全部实例配置并重建。
              </p>
              <button
                type="button"
                class="inline-flex h-7 items-center gap-1 rounded-md border border-[var(--border)] px-2.5 text-xs text-[var(--fg-2)] hover:bg-[var(--surface-2)] disabled:cursor-not-allowed disabled:opacity-40"
                :disabled="!nodeOnline || loadingRevisions"
                :title="nodeOnline ? '刷新快照列表' : OFFLINE_ACTION_HINT"
                @click="fetchRevisions"
              >
                <RotateCw :size="12" :class="{ 'animate-spin': loadingRevisions }" />
                <span>刷新</span>
              </button>
            </div>

            <div
              v-if="!nodeOnline"
              class="rounded-xl border border-dashed border-red-500/35 bg-red-500/[0.05] px-4 py-10 text-center text-sm text-[var(--muted)]"
            >
              节点离线，无法从节点读取历史配置快照（<span class="mono">.revisions/</span>）
            </div>

            <div v-else-if="loadingRevisions" class="py-8 text-center text-sm text-[var(--muted)]">
              加载快照列表…
            </div>

            <div
              v-else-if="revisions.length === 0"
              class="rounded-xl border border-dashed border-[var(--border)] px-4 py-10 text-center text-sm text-[var(--muted)]"
            >
              该服务暂无历史配置快照
            </div>

            <div v-else class="space-y-3">
              <div
                v-for="rev in revisions"
                :key="rev.tag"
                class="space-y-2.5 rounded-xl border border-[var(--border)] bg-[var(--surface)] p-3.5"
              >
                <div class="flex flex-wrap items-center justify-between gap-2">
                  <div class="space-y-0.5">
                    <div class="flex items-center gap-2">
                      <span class="mono text-[13px] font-semibold text-[var(--fg)]">{{ rev.tag }}</span>
                      <span
                        v-if="rev.version"
                        class="mono rounded border border-[var(--border)] bg-[var(--surface-2)] px-1.5 py-0.5 text-[10.5px] text-[var(--fg-2)]"
                      >
                        {{ rev.version }}
                      </span>
                    </div>
                    <p class="mono text-[11px] text-[var(--muted)]">{{ formatDateTime(rev.created_at) }}</p>
                  </div>

                  <button
                    v-if="auth.canOperate"
                    type="button"
                    class="inline-flex h-8 items-center gap-1.5 rounded-lg border border-[var(--border)] bg-[var(--surface-2)] px-2.5 text-xs font-medium text-[var(--fg-2)] transition-colors hover:border-amber-500/50 hover:text-amber-200"
                    @click="openRollbackModal(rev.tag)"
                  >
                    <RotateCcw :size="13" />
                    <span>回滚到此版本</span>
                  </button>
                </div>

                <details v-if="rev.env_masked" class="text-xs">
                  <summary class="cursor-pointer text-[var(--accent-ink)] select-none">
                    查看快照配置摘要 ({{ Object.keys(rev.env_masked).length }} 项)
                  </summary>
                  <div class="mono mt-2 max-h-44 overflow-y-auto rounded-lg border border-[var(--border-soft)] bg-[var(--code)] p-2.5 text-[11px] text-[var(--fg-2)]">
                    <div v-for="(val, key) in rev.env_masked" :key="key" class="truncate">
                      <span class="text-[var(--muted)]">{{ key }}=</span>{{ val }}
                    </div>
                  </div>
                </details>
              </div>
            </div>
          </template>
        </div>

        <div v-else class="flex flex-1 items-center justify-center p-6 text-sm text-[var(--muted)]">
          未找到实例信息，可能已被删除或节点已离线。
        </div>
      </aside>
    </Transition>

    <!-- Rollback Preflight & Confirm Modal -->
    <Transition name="modal-fade">
      <div
        v-if="rollbackTarget"
        class="fixed inset-0 z-[75] flex items-center justify-center bg-[var(--scrim)] p-4"
        @click.self="closeRollbackModal"
      >
        <div class="modal-panel w-full max-w-[500px] space-y-4 rounded-2xl border border-[var(--border)] bg-[var(--bg-elev)] p-5">
          <div class="flex items-start justify-between gap-3">
            <div>
              <h3 class="text-base font-semibold text-[var(--fg)]">确认回滚服务配置</h3>
              <p class="mono mt-0.5 text-xs text-[var(--muted)]">
                {{ appId }} · 目标快照 {{ rollbackTarget }}（将自动归档 pre-rollback 快照）
              </p>
            </div>
            <button
              type="button"
              class="text-[var(--muted)] hover:text-[var(--fg)]"
              :disabled="rollingBack"
              @click="closeRollbackModal"
            >
              <X :size="16" />
            </button>
          </div>

          <div class="space-y-3 rounded-xl border border-[var(--border)] bg-[var(--surface)] p-3.5 text-xs">
            <div v-if="rollbackPreflightLoading" class="flex items-center gap-2 text-[var(--muted)]">
              <Loader2 :size="14" class="animate-spin text-amber-300" />
              <span>正在执行回滚前预检（核对快照完整性、多余实例、镜像与端口/卡冲突）…</span>
            </div>

            <div v-else-if="rollbackPreflightError" class="text-red-300 break-words">
              回滚预检失败：{{ rollbackPreflightError }}
            </div>

            <template v-else-if="rollbackPreflight">
              <div class="flex items-center gap-1.5 font-semibold" :class="rollbackPreflight.ok ? 'text-emerald-300' : 'text-red-300'">
                <ShieldCheck v-if="rollbackPreflight.ok" :size="14" />
                <XCircle v-else :size="14" />
                <span>{{ rollbackPreflight.ok ? '快照与节点资源预检通过' : '发现阻断项，暂无法回滚' }}</span>
              </div>

              <div class="grid gap-2 sm:grid-cols-2">
                <div class="rounded-lg border border-[var(--border-soft)] bg-[var(--field)] p-2.5">
                  <p class="text-[11px] text-[var(--muted)]">将停用并释放资源的实例</p>
                  <p class="mono mt-1 text-[var(--fg)]">
                    {{ rollbackPreflight.stop_instances.length > 0 ? rollbackPreflight.stop_instances.map((id) => `#${id}`).join(', ') : '无' }}
                  </p>
                </div>
                <div class="rounded-lg border border-[var(--border-soft)] bg-[var(--field)] p-2.5">
                  <p class="text-[11px] text-[var(--muted)]">将按快照重建的实例</p>
                  <p class="mono mt-1 text-[var(--fg)]">
                    {{ rollbackPreflight.recreate_instances.length > 0 ? rollbackPreflight.recreate_instances.map((id) => `#${id}`).join(', ') : '无' }}
                  </p>
                </div>
              </div>

              <ul v-if="rollbackPreflight.errors?.length" class="space-y-1 text-red-300">
                <li v-for="(err, idx) in rollbackPreflight.errors" :key="idx">• {{ err }}</li>
              </ul>

              <div v-for="inst in rollbackPreflight.instances" :key="inst.instance_id" class="space-y-1">
                <ul v-if="inst.errors?.length" class="space-y-0.5 text-red-300">
                  <li v-for="(err, idx) in inst.errors" :key="idx">• {{ inst.ref }}: {{ err }}</li>
                </ul>
                <ul v-if="inst.warnings?.length" class="space-y-0.5 text-amber-300">
                  <li v-for="(w, idx) in inst.warnings" :key="idx">! {{ inst.ref }}: {{ w }}</li>
                </ul>
              </div>
            </template>
          </div>

          <div class="flex justify-end gap-2 pt-1">
            <button
              type="button"
              class="h-9 rounded-lg border border-[var(--border)] px-3.5 text-xs text-[var(--fg-2)] hover:bg-[var(--surface-2)]"
              :disabled="rollingBack"
              @click="closeRollbackModal"
            >
              取消
            </button>
            <button
              type="button"
              class="h-9 rounded-lg border border-red-500/40 bg-red-500/20 px-4 text-xs font-semibold text-red-200 hover:bg-red-500/30 disabled:opacity-45"
              :disabled="rollingBack || rollbackPreflightLoading || !rollbackPreflight?.ok"
              @click="executeRollback"
            >
              {{ rollingBack ? '提交中…' : '确认回滚并重建' }}
            </button>
          </div>
        </div>
      </div>
    </Transition>

    <!-- Archive App Modal -->
    <Transition name="modal-fade">
      <div
        v-if="archiveOpen && app"
        class="fixed inset-0 z-[75] flex items-center justify-center bg-[var(--scrim)] p-4"
        @click.self="closeArchiveModal"
      >
        <div class="modal-panel w-full max-w-[480px] space-y-4 rounded-2xl border border-[var(--border)] bg-[var(--bg-elev)] p-5">
          <div class="flex items-start justify-between gap-3">
            <div>
              <h3 class="text-base font-semibold text-[var(--fg)]">下线并归档服务 · {{ app.name || app.id }}</h3>
              <p class="mono mt-0.5 text-xs text-[var(--muted)]">
                将把 {{ nodeId }} 上的服务目录移入 .archive/，保留全部快照与配置以便日后恢复
              </p>
            </div>
            <button
              type="button"
              class="text-[var(--muted)] hover:text-[var(--fg)]"
              :disabled="archiving"
              @click="closeArchiveModal"
            >
              <X :size="16" />
            </button>
          </div>

          <div class="space-y-2.5 rounded-xl border border-[var(--border)] bg-[var(--surface)] p-3.5 text-xs">
            <p class="font-medium text-[var(--fg-2)]">当前实例与占用资源 ({{ app.instances.length }} 个)</p>
            <div class="space-y-1.5">
              <div
                v-for="inst in app.instances"
                :key="inst.instance_id"
                class="mono flex items-center justify-between gap-2 rounded-lg border border-[var(--border-soft)] bg-[var(--field)] px-2.5 py-1.5 text-[11px]"
              >
                <span class="text-[var(--fg)]">{{ inst.ref }}</span>
                <span class="text-[var(--muted)]">
                  {{ inst.status }} · {{ inst.port ? `:${inst.port}` : '无端口' }} · {{ inst.devices || 'CPU' }}
                </span>
              </div>
            </div>

            <div
              v-if="appHasLegacyRunning"
              class="rounded-lg border border-red-500/35 bg-red-500/10 p-2.5 text-[11px] text-red-200"
            >
              检测到运行中的非平台纳管 (legacy) 容器，禁止自动停止与归档，请先在宿主机手工停服。
            </div>

            <label class="flex items-start gap-2 pt-1 text-[11.5px] text-[var(--fg-2)] cursor-pointer select-none">
              <input
                v-model="archiveStopRunning"
                type="checkbox"
                :disabled="appHasLegacyRunning"
                class="mt-0.5 h-4 w-4 rounded border-[var(--border)] bg-[var(--field)]"
              />
              <span>归档前停止并移除容器以释放加速卡与端口（<span class="mono">stop_running</span>）</span>
            </label>

            <div class="space-y-1 pt-1">
              <label class="block text-[11px] text-[var(--muted)]">下线备注（可选）</label>
              <input
                v-model="archiveNote"
                type="text"
                placeholder="例如 已迁移至新节点 / 临时下线归档"
                class="h-8 w-full rounded-lg border border-[var(--border)] bg-[var(--field)] px-2.5 text-xs text-[var(--fg)]"
              />
            </div>
          </div>

          <div class="flex justify-end gap-2 pt-1">
            <button
              type="button"
              class="h-9 rounded-lg border border-[var(--border)] px-3.5 text-xs text-[var(--fg-2)] hover:bg-[var(--surface-2)]"
              :disabled="archiving"
              @click="closeArchiveModal"
            >
              取消
            </button>
            <button
              type="button"
              class="h-9 rounded-lg border border-red-500/40 bg-red-500/20 px-4 text-xs font-semibold text-red-200 hover:bg-red-500/30 disabled:opacity-45"
              :disabled="archiving || appHasLegacyRunning || (appRunningInstances.length > 0 && !archiveStopRunning)"
              @click="executeArchive"
            >
              {{ archiving ? '归档中…' : '确认下线并归档' }}
            </button>
          </div>
        </div>
      </div>
    </Transition>
  </Teleport>
</template>
