<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { AlertTriangle, Archive, Network, Play, RotateCcw, Square, WifiOff, X } from 'lucide-vue-next'
import * as api from '@/api/client'
import type { AppSummary, ArchivedAppInfo, InstanceActionType, InstanceSummary, NodeOverview } from '@/api/types'
import { useAuthStore } from '@/stores/auth'
import { useClusterStore } from '@/stores/cluster'
import { useToastStore } from '@/stores/toast'
import { accelDisplay, formatDateTime, mibToGiB, parseDeviceIndices } from '@/utils/format'
import {
  getNodeStatusMeta,
  nodeLastSeenLabel,
  nodeOfflineDuration,
  sortNodesByAttention,
} from '@/utils/nodeStatus'
import AppShell from '@/components/AppShell.vue'
import GpuGrid from '@/components/GpuGrid.vue'
import ServiceList, { type InstanceTarget } from '@/components/ServiceList.vue'
import ServiceDrawer from '@/components/ServiceDrawer.vue'
import ConfigModal from '@/components/ConfigModal.vue'
import AddInstanceModal from '@/components/AddInstanceModal.vue'
import ConfirmDialog from '@/components/ConfirmDialog.vue'

const route = useRoute()
const auth = useAuthStore()
const cluster = useClusterStore()
const toast = useToastStore()

// Archive manager state
const archivesOpen = ref(false)
const archiveNodeId = ref('')
const archivesList = ref<ArchivedAppInfo[]>([])
const archivesLoading = ref(false)
const restoringArchiveId = ref('')

const onlineNodes = computed(() => cluster.nodes.filter((n) => n.online))

const sortedNodes = computed<NodeOverview[]>(() => sortNodesByAttention(cluster.nodes))

function nodeChipSuffix(no: NodeOverview): string {
  const meta = getNodeStatusMeta(no)
  if (!no.online) {
    if (meta.kind === 'uninstalled') return meta.label
    if (meta.kind === 'maintenance') return '维护·离线'
    return '离线'
  }
  if (no.hardware) {
    return `${mibToGiB(no.hardware.total_vram_used_mib, 0)}/${mibToGiB(no.hardware.total_vram_total_mib, 0)}G`
  }
  return '在线'
}

function nodeChipTitle(no: NodeOverview): string {
  const meta = getNodeStatusMeta(no)
  const name = no.node.display_name || no.node.id
  if (!no.online) {
    const dur = nodeOfflineDuration(no, cluster.nowMs)
    const cache = no.hardware
      ? `缓存 ${mibToGiB(no.hardware.total_vram_used_mib, 0)}/${mibToGiB(no.hardware.total_vram_total_mib, 0)}G · `
      : ''
    return `${name} · ${meta.label}${dur ? `（已离线 ${dur} · ${cache}最后上报 ${nodeLastSeenLabel(no)}）` : ''}`
  }
  return `${name} · ${meta.label}`
}

async function loadNodeArchives(nodeId: string) {
  if (!nodeId) {
    archivesList.value = []
    return
  }
  archivesLoading.value = true
  try {
    archivesList.value = await api.listNodeArchives(nodeId)
  } catch (err) {
    archivesList.value = []
    toast.push('error', '加载归档服务失败', err instanceof Error ? err.message : String(err))
  } finally {
    archivesLoading.value = false
  }
}

function openArchivesModal() {
  const preferred =
    (cluster.selectedScope !== 'all'
      ? onlineNodes.value.find((n) => n.node.id === cluster.selectedScope)
      : undefined) ?? onlineNodes.value[0]
  archiveNodeId.value = preferred?.node.id ?? ''
  archivesOpen.value = true
  if (archiveNodeId.value) {
    void loadNodeArchives(archiveNodeId.value)
  } else {
    archivesList.value = []
  }
}

async function handleRestoreArchive(archiveId: string) {
  if (!archiveNodeId.value) return
  restoringArchiveId.value = archiveId
  try {
    const res = await api.restoreArchive(archiveNodeId.value, archiveId)
    toast.push('success', '已从归档恢复服务', res.message || archiveId)
    await cluster.refreshNow(false)
    await loadNodeArchives(archiveNodeId.value)
  } catch (err) {
    toast.push('error', '恢复归档失败', err instanceof Error ? err.message : String(err))
  } finally {
    restoringArchiveId.value = ''
  }
}

// Drawer state
const drawerOpen = ref(false)
const drawerTarget = ref<{ nodeId: string; appId: string; instanceId: string }>({
  nodeId: '',
  appId: '',
  instanceId: '',
})

// Config modal state
const configOpen = ref(false)
const configTarget = ref<InstanceTarget | null>(null)

// Add instance modal state
const addInstOpen = ref(false)
const addInstTarget = ref<{ nodeId: string; app: AppSummary } | null>(null)

// Confirm dialog state (stop / recreate / delete instance)
const confirmState = ref<{
  open: boolean
  title: string
  message: string
  confirmText: string
  danger: boolean
  busy: boolean
  onConfirm: () => Promise<void>
}>({
  open: false,
  title: '',
  message: '',
  confirmText: '确认',
  danger: false,
  busy: false,
  onConfirm: async () => {},
})

const scopeLabel = computed(() =>
  cluster.selectedScope === 'all' ? '全部节点' : cluster.selectedScope,
)

function nodeVramPct(usedMiB: number, totalMiB: number): number {
  if (!totalMiB || totalMiB <= 0) return 0
  return Math.min(100, Math.round((usedMiB / totalMiB) * 100))
}

const clusterPct = computed(() => {
  let used = 0
  let total = 0
  for (const no of cluster.nodes) {
    if (no.hardware) {
      used += no.hardware.total_vram_used_mib
      total += no.hardware.total_vram_total_mib
    } else {
      total += no.node.gpu_count * no.node.gpu_vram_mib
    }
  }
  return nodeVramPct(used, total)
})

function openDrawer(target: InstanceTarget) {
  drawerTarget.value = {
    nodeId: target.nodeId,
    appId: target.app.id,
    instanceId: target.instance.instance_id,
  }
  drawerOpen.value = true
}

function openConfig(target: { nodeId: string; app: AppSummary; instance: InstanceSummary }) {
  configTarget.value = target
  configOpen.value = true
}

function openAddInstance(payload: { nodeId: string; app: AppSummary }) {
  addInstTarget.value = payload
  addInstOpen.value = true
}

// Card conflict modal state (start action when cards occupied)
const conflictState = ref<{
  open: boolean
  nodeId: string
  app: AppSummary | null
  instance: InstanceSummary | null
  accel: string
  conflicts: { index: number; owners: string[]; hasLegacy: boolean }[]
  hasLegacy: boolean
  busy: boolean
}>({
  open: false,
  nodeId: '',
  app: null,
  instance: null,
  accel: '',
  conflicts: [],
  hasLegacy: false,
  busy: false,
})

function detectInstanceCardConflicts(nodeId: string, instance: InstanceSummary) {
  const no = cluster.nodes.find((n) => n.node.id === nodeId)
  const cards = no?.hardware?.cards ?? []
  const want = parseDeviceIndices(instance.devices)
  const ownNames = new Set((instance.containers ?? []).map((c) => c.name))
  const found: { index: number; owners: string[]; hasLegacy: boolean }[] = []

  for (const idx of want) {
    const card = cards.find((c) => c.index === idx)
    if (!card?.owners?.length) continue
    const foreign = card.owners.filter((o) => !ownNames.has(o.replace(/\(legacy\)$/, '')))
    if (foreign.length > 0) {
      found.push({
        index: idx,
        owners: foreign,
        hasLegacy: foreign.some((o) => o.endsWith('(legacy)')),
      })
    }
  }
  return {
    accel: no?.hardware?.accelerator || no?.node.accelerator || '',
    conflicts: found,
    hasLegacy: found.some((c) => c.hasLegacy),
  }
}

async function resolveStartConflict(stopConflicts: boolean) {
  if (!conflictState.value.app || !conflictState.value.instance) return
  conflictState.value.busy = true
  try {
    await cluster.triggerInstanceAction(
      conflictState.value.nodeId,
      conflictState.value.app.id,
      conflictState.value.instance.instance_id,
      'start',
      { stop_conflicts: stopConflicts },
    )
    conflictState.value.open = false
  } finally {
    conflictState.value.busy = false
  }
}

function openConfirmAction(payload: {
  target?: InstanceTarget
  nodeId?: string
  app?: AppSummary
  instance?: InstanceSummary
  action: InstanceActionType
  force?: boolean
}) {
  const nodeId = payload.target?.nodeId ?? payload.nodeId ?? ''
  const app = payload.target?.app ?? payload.app
  const instance = payload.target?.instance ?? payload.instance
  if (!app || !instance) return

  if (payload.action === 'start') {
    const check = detectInstanceCardConflicts(nodeId, instance)
    if (check.conflicts.length === 0) {
      void cluster.triggerInstanceAction(nodeId, app.id, instance.instance_id, 'start')
      return
    }
    conflictState.value = {
      open: true,
      nodeId,
      app,
      instance,
      accel: app.accelerator?.type || check.accel,
      conflicts: check.conflicts,
      hasLegacy: check.hasLegacy,
      busy: false,
    }
    return
  }

  const isStop = payload.action === 'stop'
  const isForceStop = isStop && Boolean(payload.force)
  confirmState.value = {
    open: true,
    title: isForceStop ? `强制停止 ${instance.ref}？` : isStop ? `停止 ${instance.ref}？` : `重建 ${instance.ref}？`,
    message: isForceStop
      ? `将立即对节点 ${nodeId} 上的该容器发送 SIGKILL（docker compose kill）强制终止并秒级释放加速卡显存，不会等待优雅退出超时。`
      : isStop
        ? `停止后节点 ${nodeId} 上的该实例将退出并释放加速卡显存（不会移除服务配置；若模型加载期优雅停止耗时较长，可改用「强制停止」）。`
        : `将基于最新 .env 与 compose.yaml 执行强制重建（--pull never），期间推理服务会短暂中断。`,
    confirmText: isForceStop ? '确认强制停止' : isStop ? '停止实例' : '确认重建',
    danger: isStop,
    busy: false,
    onConfirm: async () => {
      confirmState.value.busy = true
      try {
        await cluster.triggerInstanceAction(
          nodeId,
          app.id,
          instance.instance_id,
          payload.action,
          isForceStop ? { force: true } : {},
        )
        confirmState.value.open = false
      } finally {
        confirmState.value.busy = false
      }
    },
  }
}

function openConfirmDeleteInstance(target: InstanceTarget) {
  confirmState.value = {
    open: true,
    title: `删除实例 ${target.instance.ref}？`,
    message: `将停止并移除容器，同时删除 ${target.nodeId} 上该实例的 .env 配置文件。此操作不可撤销。`,
    confirmText: '确认删除',
    danger: true,
    busy: false,
    onConfirm: async () => {
      confirmState.value.busy = true
      try {
        await api.deleteInstance(target.nodeId, target.app.id, target.instance.instance_id)
        toast.push('info', `已删除实例 ${target.instance.ref}`)
        if (
          drawerOpen.value &&
          drawerTarget.value.nodeId === target.nodeId &&
          drawerTarget.value.appId === target.app.id &&
          drawerTarget.value.instanceId === target.instance.instance_id
        ) {
          drawerOpen.value = false
        }
        await cluster.refreshNow(false)
        confirmState.value.open = false
      } catch (err) {
        toast.push('error', '删除实例失败', err instanceof Error ? err.message : String(err))
      } finally {
        confirmState.value.busy = false
      }
    },
  }
}

function applyDeepLinkFromRoute() {
  const node = typeof route.query.node === 'string' ? route.query.node : ''
  const app = typeof route.query.app === 'string' ? route.query.app : ''
  const inst = typeof route.query.inst === 'string' ? route.query.inst : ''
  if (node) {
    cluster.setScope(node)
  }
  if (node && app && inst) {
    drawerTarget.value = { nodeId: node, appId: app, instanceId: inst }
    drawerOpen.value = true
  }
}

watch(
  () => [route.query.node, route.query.app, route.query.inst],
  () => {
    applyDeepLinkFromRoute()
  },
)

onMounted(() => {
  cluster.startStream()
  if (!cluster.overview) {
    void cluster.refreshNow(false)
  }
  applyDeepLinkFromRoute()
})

onBeforeUnmount(() => {
  cluster.stopStream()
})
</script>

<template>
  <AppShell crumb-section="模型控制台" :crumb-detail="scopeLabel">
    <!-- Page Head -->
    <div class="flex flex-wrap items-end justify-between gap-4">
      <div>
        <h1 class="text-[28px] font-semibold tracking-tight text-[var(--fg)]">模型控制台</h1>
        <p class="mt-1 text-[13px] text-[var(--muted)]">
          实时监测节点加速卡显存、温度与功耗，统筹服务启停、配置热更与容器日志流。
        </p>
      </div>

      <!-- Scope Chips -->
      <div class="flex flex-wrap items-center gap-1.5" role="group" aria-label="节点范围">
        <button
          type="button"
          class="inline-flex h-8 items-center gap-1.5 rounded-full border px-3 text-[12.5px] font-medium transition-colors"
          :class="
            cluster.selectedScope === 'all'
              ? 'border-[#7042B3]/60 bg-[#7042B3]/18 text-[var(--accent-ink)]'
              : 'border-[var(--border)] bg-[var(--surface)] text-[var(--fg-2)] hover:border-[var(--border-strong)] hover:text-[var(--fg)]'
          "
          @click="cluster.setScope('all')"
        >
          <Network :size="13" />
          <span>全部节点</span>
          <span class="mono text-[11px] opacity-80">{{ clusterPct }}%</span>
          <span
            v-if="cluster.alertOfflineCount > 0"
            class="mono rounded-full bg-red-500/18 px-1.5 py-px text-[10px] font-semibold text-red-300"
          >
            {{ cluster.alertOfflineCount }} 离线
          </span>
        </button>

        <button
          v-for="no in sortedNodes"
          :key="no.node.id"
          type="button"
          :title="nodeChipTitle(no)"
          class="inline-flex h-8 items-center gap-1.5 rounded-full border px-3 text-[12.5px] font-medium transition-colors"
          :class="
            getNodeStatusMeta(no).isAlert
              ? cluster.selectedScope === no.node.id
                ? 'border-red-500/65 bg-red-500/16 text-red-300'
                : 'border-red-500/35 bg-red-500/[0.06] text-red-300 hover:border-red-500/55 hover:bg-red-500/12'
              : cluster.selectedScope === no.node.id
                ? 'border-[#7042B3]/60 bg-[#7042B3]/18 text-[var(--accent-ink)]'
                : 'border-[var(--border)] bg-[var(--surface)] text-[var(--fg-2)] hover:border-[var(--border-strong)] hover:text-[var(--fg)]'
          "
          @click="cluster.setScope(no.node.id)"
        >
          <WifiOff
            v-if="getNodeStatusMeta(no).kind === 'offline'"
            :size="12"
            class="shrink-0"
            aria-hidden="true"
          />
          <span
            v-else
            class="h-1.5 w-1.5 rounded-full"
            :class="
              no.node.status === 'maintenance'
                ? 'bg-amber-400'
                : no.online
                  ? 'bg-emerald-400'
                  : 'border border-[var(--muted)]'
            "
          />
          <span class="mono">{{ no.node.id }}</span>
          <span
            class="mono text-[11px]"
            :class="getNodeStatusMeta(no).isAlert ? 'font-semibold' : 'opacity-80'"
          >
            {{ nodeChipSuffix(no) }}
          </span>
        </button>

        <button
          type="button"
          class="inline-flex h-8 items-center gap-1.5 rounded-full border border-[var(--border)] bg-[var(--surface)] px-3 text-[12px] font-medium text-[var(--fg-2)] transition-colors hover:border-[var(--border-strong)] hover:text-[var(--fg)]"
          @click="openArchivesModal"
        >
          <Archive :size="13" />
          <span>已归档服务</span>
        </button>
      </div>
    </div>

    <!-- Hardware Grid -->
    <GpuGrid />

    <!-- Service List -->
    <ServiceList
      @open-drawer="openDrawer"
      @open-config="openConfig"
      @open-add-instance="openAddInstance"
      @confirm-action="openConfirmAction"
      @confirm-delete-instance="openConfirmDeleteInstance"
    />

    <!-- Right Service Drawer -->
    <ServiceDrawer
      :open="drawerOpen"
      :node-id="drawerTarget.nodeId"
      :app-id="drawerTarget.appId"
      :instance-id="drawerTarget.instanceId"
      @close="drawerOpen = false"
      @open-config="openConfig"
      @open-add-instance="openAddInstance"
      @confirm-action="openConfirmAction"
    />

    <!-- Edit Config Modal -->
    <ConfigModal
      :open="configOpen"
      :node-id="configTarget?.nodeId || ''"
      :app="configTarget?.app || null"
      :instance="configTarget?.instance || null"
      @close="configOpen = false"
    />

    <!-- Add Instance Modal -->
    <AddInstanceModal
      :open="addInstOpen"
      :node-id="addInstTarget?.nodeId || ''"
      :app="addInstTarget?.app || null"
      @close="addInstOpen = false"
    />

    <!-- Confirm Dialog -->
    <ConfirmDialog
      :open="confirmState.open"
      :title="confirmState.title"
      :message="confirmState.message"
      :confirm-text="confirmState.confirmText"
      :danger="confirmState.danger"
      :busy="confirmState.busy"
      @cancel="confirmState.open = false"
      @confirm="confirmState.onConfirm"
    />

    <!-- Card Conflict Dialog -->
    <Teleport to="body">
      <Transition name="modal-fade">
        <div
          v-if="conflictState.open && conflictState.instance"
          class="fixed inset-0 z-[80] flex items-center justify-center bg-[var(--scrim)] p-4 backdrop-blur-[2px]"
          role="dialog"
          aria-modal="true"
          @click.self="!conflictState.busy && (conflictState.open = false)"
        >
          <div class="modal-panel w-full max-w-[520px] overflow-hidden rounded-2xl border border-amber-500/40 bg-[var(--bg-elev)] shadow-[0_24px_64px_var(--shadow-lg)]">
            <div class="flex items-start justify-between gap-3 border-b border-[var(--border-soft)] px-5 py-4">
              <div class="flex items-center gap-2.5">
                <span class="grid h-8 w-8 shrink-0 place-items-center rounded-lg border border-amber-500/35 bg-amber-500/12 text-amber-300">
                  <AlertTriangle :size="16" />
                </span>
                <div>
                  <h3 class="text-[16px] font-semibold text-[var(--fg)]">
                    加速卡冲突预警 · {{ conflictState.instance.ref }}
                  </h3>
                  <p class="mono text-[11.5px] text-[var(--muted)]">
                    节点 {{ conflictState.nodeId }} 目标卡位当前正有其他容器运行
                  </p>
                </div>
              </div>
              <button
                type="button"
                class="grid h-7 w-7 place-items-center rounded-lg text-[var(--muted)] hover:bg-[var(--surface-2)]"
                :disabled="conflictState.busy"
                @click="conflictState.open = false"
              >
                <X :size="15" />
              </button>
            </div>

            <div class="space-y-3 px-5 py-4 text-xs">
              <div class="space-y-1.5 rounded-xl border border-[var(--border)] bg-[var(--field)] p-3">
                <div
                  v-for="c in conflictState.conflicts"
                  :key="c.index"
                  class="mono flex flex-wrap items-center justify-between gap-2"
                >
                  <span class="font-semibold text-amber-300">{{ accelDisplay(conflictState.accel) }} {{ c.index }}</span>
                  <span class="text-[var(--fg-2)]">{{ c.owners.join(', ') }}</span>
                </div>
              </div>

              <div
                v-if="conflictState.hasLegacy"
                class="rounded-xl border border-red-500/35 bg-red-500/10 p-3 leading-relaxed text-red-200"
              >
                冲突中包含 <span class="mono font-semibold">(legacy)</span> 平台外老业务容器，AlcorOps 严格禁止自动停止 legacy 容器。若确认显存充足可选择「直接启动（共享显存）」，否则请先调整卡号。
              </div>
              <p v-else class="leading-relaxed text-[var(--muted)]">
                可选择直接共享显存启动（适合 embedding / reranker 等轻量模型同卡共存），或一键「停冲突服务并启动」先安全停止冲突的 AlcorOps 纳管实例。
              </p>
            </div>

            <div class="flex flex-wrap items-center justify-end gap-2 border-t border-[var(--border-soft)] bg-[var(--surface)] px-5 py-3">
              <button
                type="button"
                class="h-9 rounded-lg border border-[var(--border)] px-3.5 text-xs font-medium text-[var(--fg-2)] hover:bg-[var(--surface-2)]"
                :disabled="conflictState.busy"
                @click="conflictState.open = false"
              >
                取消
              </button>
              <button
                type="button"
                class="inline-flex h-9 items-center gap-1.5 rounded-lg border border-[var(--border-strong)] bg-[var(--surface-2)] px-3.5 text-xs font-medium text-[var(--fg)] hover:bg-[var(--surface-3)] disabled:opacity-50"
                :disabled="conflictState.busy"
                @click="resolveStartConflict(false)"
              >
                <Play :size="13" />
                <span>直接启动（共享显存）</span>
              </button>
              <button
                type="button"
                class="inline-flex h-9 items-center gap-1.5 rounded-lg border border-amber-400/35 bg-amber-500 px-4 text-xs font-semibold text-black hover:bg-amber-400 disabled:cursor-not-allowed disabled:opacity-40"
                :disabled="conflictState.busy || conflictState.hasLegacy"
                :title="conflictState.hasLegacy ? '包含受保护的 legacy 容器，禁止自动停止' : '先停止冲突的纳管容器再启动'"
                @click="resolveStartConflict(true)"
              >
                <Square :size="12" />
                <span>{{ conflictState.busy ? '执行中…' : '停冲突服务并启动' }}</span>
              </button>
            </div>
          </div>
        </div>
      </Transition>
    </Teleport>

    <!-- Archived Services Modal -->
    <Teleport to="body">
      <Transition name="modal-fade">
        <div
          v-if="archivesOpen"
          class="fixed inset-0 z-[72] flex items-center justify-center bg-[var(--scrim)] p-4 backdrop-blur-[2px]"
          role="dialog"
          aria-modal="true"
          @click.self="archivesOpen = false"
        >
          <div class="modal-panel w-full max-w-[620px] space-y-4 rounded-2xl border border-[var(--border)] bg-[var(--bg-elev)] p-5 shadow-[0_24px_64px_var(--shadow-lg)]">
            <div class="flex items-start justify-between gap-3">
              <div>
                <h3 class="text-base font-semibold text-[var(--fg)]">已归档服务</h3>
                <p class="mt-0.5 text-xs text-[var(--muted)]">
                  查看节点 <span class="mono">.archive/</span> 中已下线保存的服务，可恢复为停止状态后重新启动。
                </p>
              </div>
              <button type="button" class="text-[var(--muted)] hover:text-[var(--fg)]" @click="archivesOpen = false">
                <X :size="16" />
              </button>
            </div>

            <div class="flex flex-wrap items-center gap-2">
              <label class="text-xs text-[var(--fg-2)]">目标在线节点：</label>
              <select
                v-model="archiveNodeId"
                class="mono h-8 rounded-lg border border-[var(--border)] bg-[var(--field)] px-2.5 text-xs text-[var(--fg)]"
                @change="loadNodeArchives(archiveNodeId)"
              >
                <option value="" disabled>选择在线节点</option>
                <option v-for="no in onlineNodes" :key="no.node.id" :value="no.node.id">
                  {{ no.node.display_name || no.node.id }}
                </option>
              </select>
            </div>

            <div class="max-h-80 space-y-2 overflow-y-auto rounded-xl border border-[var(--border)] bg-[var(--surface)] p-3 text-xs">
              <p v-if="!archiveNodeId" class="py-6 text-center text-[var(--muted)]">
                {{
                  cluster.alertOfflineCount > 0
                    ? `暂无在线节点（当前 ${cluster.alertOfflineCount} 台异常离线），恢复在线后可查询与恢复归档`
                    : '暂无在线节点可供查询归档'
                }}
              </p>
              <p v-else-if="archivesLoading" class="py-6 text-center text-[var(--muted)]">加载归档列表…</p>
              <p v-else-if="archivesList.length === 0" class="py-6 text-center text-[var(--muted)]">该节点暂无已归档服务</p>
              <div
                v-for="arc in archivesList"
                :key="arc.archive_id"
                class="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-[var(--border-soft)] bg-[var(--field)] p-3"
              >
                <div class="min-w-0 space-y-0.5">
                  <div class="flex items-center gap-2">
                    <span class="font-semibold text-[var(--fg)]">{{ arc.name || arc.app_id }}</span>
                    <span class="mono rounded border border-[var(--border)] px-1.5 py-0.5 text-[10px] text-[var(--muted)]">
                      {{ arc.runtime || arc.category || 'app' }} · {{ arc.instances_count }} 实例
                    </span>
                  </div>
                  <p class="mono text-[11px] text-[var(--muted)]">
                    {{ arc.archive_id }} · {{ formatDateTime(arc.archived_at) }}
                  </p>
                  <p v-if="arc.note" class="text-[11px] text-[var(--fg-2)]">备注: {{ arc.note }}</p>
                </div>
                <button
                  v-if="auth.canOperate"
                  type="button"
                  class="inline-flex h-8 items-center gap-1.5 rounded-lg border border-[#7042B3]/45 bg-[#7042B3]/15 px-3 text-xs font-medium text-[var(--accent-ink)] hover:bg-[#7042B3]/25 disabled:opacity-50"
                  :disabled="restoringArchiveId === arc.archive_id"
                  @click="handleRestoreArchive(arc.archive_id)"
                >
                  <RotateCcw :size="12" />
                  <span>{{ restoringArchiveId === arc.archive_id ? '恢复中…' : '从归档恢复' }}</span>
                </button>
              </div>
            </div>
          </div>
        </div>
      </Transition>
    </Teleport>
  </AppShell>
</template>
