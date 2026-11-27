<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { Network } from 'lucide-vue-next'
import * as api from '@/api/client'
import type { AppSummary, InstanceActionType, InstanceSummary } from '@/api/types'
import { useClusterStore } from '@/stores/cluster'
import { useToastStore } from '@/stores/toast'
import { mibToGiB } from '@/utils/format'
import AppShell from '@/components/AppShell.vue'
import GpuGrid from '@/components/GpuGrid.vue'
import ServiceList, { type InstanceTarget } from '@/components/ServiceList.vue'
import ServiceDrawer from '@/components/ServiceDrawer.vue'
import ConfigModal from '@/components/ConfigModal.vue'
import AddInstanceModal from '@/components/AddInstanceModal.vue'
import ConfirmDialog from '@/components/ConfirmDialog.vue'

const cluster = useClusterStore()
const toast = useToastStore()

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

function openConfirmAction(payload: {
  target?: InstanceTarget
  nodeId?: string
  app?: AppSummary
  instance?: InstanceSummary
  action: InstanceActionType
}) {
  const nodeId = payload.target?.nodeId ?? payload.nodeId ?? ''
  const app = payload.target?.app ?? payload.app
  const instance = payload.target?.instance ?? payload.instance
  if (!app || !instance) return

  const isStop = payload.action === 'stop'
  confirmState.value = {
    open: true,
    title: isStop ? `停止 ${instance.ref}？` : `重建 ${instance.ref}？`,
    message: isStop
      ? `停止后节点 ${nodeId} 上的该实例将退出并释放加速卡显存（不会移除服务配置，可随时重新启动）。`
      : `将基于最新 .env 与 compose.yaml 执行强制重建（--pull never），期间推理服务会短暂中断。`,
    confirmText: isStop ? '停止实例' : '确认重建',
    danger: isStop,
    busy: false,
    onConfirm: async () => {
      confirmState.value.busy = true
      try {
        await cluster.triggerInstanceAction(nodeId, app.id, instance.instance_id, payload.action)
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

onMounted(() => {
  cluster.startStream()
  if (!cluster.overview) {
    void cluster.refreshNow(false)
  }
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
              ? 'border-[#1565BF]/60 bg-[#1565BF]/18 text-[var(--accent-ink)]'
              : 'border-[var(--border)] bg-[var(--surface)] text-[var(--fg-2)] hover:border-[var(--border-strong)] hover:text-[var(--fg)]'
          "
          @click="cluster.setScope('all')"
        >
          <Network :size="13" />
          <span>全部节点</span>
          <span class="mono text-[11px] opacity-80">{{ clusterPct }}%</span>
        </button>

        <button
          v-for="no in cluster.nodes"
          :key="no.node.id"
          type="button"
          class="inline-flex h-8 items-center gap-1.5 rounded-full border px-3 text-[12.5px] font-medium transition-colors"
          :class="
            cluster.selectedScope === no.node.id
              ? 'border-[#1565BF]/60 bg-[#1565BF]/18 text-[var(--accent-ink)]'
              : 'border-[var(--border)] bg-[var(--surface)] text-[var(--fg-2)] hover:border-[var(--border-strong)] hover:text-[var(--fg)]'
          "
          @click="cluster.setScope(no.node.id)"
        >
          <span
            class="h-1.5 w-1.5 rounded-full"
            :class="no.online ? 'bg-emerald-400' : 'border border-[var(--muted)]'"
          />
          <span class="mono">{{ no.node.id }}</span>
          <span class="mono text-[11px] opacity-80">
            {{
              no.hardware
                ? `${mibToGiB(no.hardware.total_vram_used_mib, 0)}/${mibToGiB(no.hardware.total_vram_total_mib, 0)}G`
                : '离线'
            }}
          </span>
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
  </AppShell>
</template>
