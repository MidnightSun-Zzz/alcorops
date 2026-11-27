<script setup lang="ts">
import { computed, ref } from 'vue'
import {
  AlertTriangle,
  Box,
  ChevronDown,
  ChevronRight,
  Layers,
  OctagonX,
  Play,
  Plus,
  RotateCw,
  Search,
  Settings2,
  Square,
  Terminal,
  Trash2,
  Wrench,
} from 'lucide-vue-next'
import type { AppSummary, InstanceActionType, InstanceSummary } from '@/api/types'
import { useAuthStore } from '@/stores/auth'
import { useClusterStore } from '@/stores/cluster'
import { formatDeviceLabel, healthMeta, instanceStatusMeta } from '@/utils/format'

export interface InstanceTarget {
  nodeId: string
  app: AppSummary
  instance: InstanceSummary
}

const emit = defineEmits<{
  openDrawer: [target: InstanceTarget]
  openConfig: [target: InstanceTarget]
  openAddInstance: [payload: { nodeId: string; app: AppSummary }]
  confirmAction: [payload: { target: InstanceTarget; action: InstanceActionType; force?: boolean }]
  confirmDeleteInstance: [target: InstanceTarget]
}>()

const auth = useAuthStore()
const cluster = useClusterStore()

const statusFilter = ref<'all' | 'running' | 'stopped' | 'error' | 'drift'>('all')
const categoryFilter = ref<string>('all')
const searchQuery = ref('')
const collapsedGroups = ref<Record<string, boolean>>({})

const scopedApps = computed<AppSummary[]>(() => {
  if (cluster.selectedScope === 'all') return cluster.allApps
  return cluster.allApps.filter((a) => a.node_id === cluster.selectedScope)
})

const categories = computed<string[]>(() => {
  const set = new Set<string>()
  for (const app of scopedApps.value) {
    if (app.category) set.add(app.category)
  }
  return Array.from(set).sort()
})

function hasNonLegacyDrift(inst: InstanceSummary): boolean {
  return (inst.drift ?? []).some((d) => d !== 'legacy-container')
}

function isLegacyInstance(inst: InstanceSummary): boolean {
  return !inst.managed && inst.status === 'running'
}

const allScopedInstances = computed(() => {
  const out: { app: AppSummary; inst: InstanceSummary }[] = []
  for (const app of scopedApps.value) {
    for (const inst of app.instances ?? []) {
      out.push({ app, inst })
    }
  }
  return out
})

const statusCounts = computed(() => {
  const counts = { all: 0, running: 0, stopped: 0, error: 0, drift: 0 }
  for (const { app, inst } of allScopedInstances.value) {
    if (categoryFilter.value !== 'all' && app.category !== categoryFilter.value) continue
    counts.all += 1
    const tone = instanceStatusMeta(inst.status).tone
    if (tone === 'running' || tone === 'pending') counts.running += 1
    else if (tone === 'error') counts.error += 1
    else counts.stopped += 1
    if (hasNonLegacyDrift(inst)) counts.drift += 1
  }
  return counts
})

function matchesInstance(app: AppSummary, inst: InstanceSummary): boolean {
  if (categoryFilter.value !== 'all' && app.category !== categoryFilter.value) return false
  const tone = instanceStatusMeta(inst.status).tone
  if (statusFilter.value === 'running' && tone !== 'running' && tone !== 'pending') return false
  if (statusFilter.value === 'stopped' && tone !== 'stopped') return false
  if (statusFilter.value === 'error' && tone !== 'error') return false
  if (statusFilter.value === 'drift' && !hasNonLegacyDrift(inst)) return false

  const q = searchQuery.value.trim().toLowerCase()
  if (!q) return true
  const containerNames = (inst.containers ?? []).map((c) => c.name).join(' ')
  const haystack = [
    app.id,
    app.name,
    app.category,
    app.runtime,
    app.node_id || '',
    inst.ref,
    inst.port,
    inst.devices,
    inst.version,
    containerNames,
  ]
    .join(' ')
    .toLowerCase()
  return haystack.includes(q)
}

interface DisplayAppGroup {
  key: string
  nodeId: string
  app: AppSummary
  instances: InstanceSummary[]
}

const filteredGroups = computed<DisplayAppGroup[]>(() => {
  const out: DisplayAppGroup[] = []
  for (const app of scopedApps.value) {
    const matched = (app.instances ?? []).filter((inst) => matchesInstance(app, inst))
    if (matched.length === 0) continue
    out.push({
      key: `${app.node_id || ''}/${app.id}`,
      nodeId: app.node_id || '',
      app,
      instances: matched,
    })
  }
  return out
})

const filteredInstanceTotal = computed(() =>
  filteredGroups.value.reduce((sum, g) => sum + g.instances.length, 0),
)

function isGrouped(group: DisplayAppGroup): boolean {
  return group.instances.length > 1
}

function formatVersion(v: string): string {
  if (!v || v === '-') return ''
  return /^\d/.test(v) ? `v${v}` : v
}

function toggleGroup(key: string) {
  collapsedGroups.value = {
    ...collapsedGroups.value,
    [key]: !collapsedGroups.value[key],
  }
}

function isGroupExpanded(group: DisplayAppGroup): boolean {
  if (!isGrouped(group)) return true
  return !collapsedGroups.value[group.key]
}

function resetFilters() {
  statusFilter.value = 'all'
  categoryFilter.value = 'all'
  searchQuery.value = ''
}

function isStoppedStatus(status: string): boolean {
  return status === 'exited' || status === 'not-created' || status === 'stopped'
}

function handleAction(nodeId: string, app: AppSummary, instance: InstanceSummary, action: InstanceActionType, force = false) {
  if (action === 'start' || action === 'stop' || action === 'recreate') {
    emit('confirmAction', { target: { nodeId, app, instance }, action, force })
    return
  }
  void cluster.triggerInstanceAction(nodeId, app.id, instance.instance_id, action)
}
</script>

<template>
  <section class="space-y-3" aria-labelledby="svc-list-title">
    <!-- Toolbar -->
    <div class="flex flex-wrap items-center gap-2.5">
      <div class="mr-1 flex items-baseline gap-2">
        <h2 id="svc-list-title" class="text-[18px] font-semibold tracking-tight text-[var(--fg)]">
          模型服务
        </h2>
        <span class="mono text-xs text-[var(--muted)]">共 {{ filteredInstanceTotal }} 个实例</span>
      </div>

      <!-- Status chips -->
      <div class="flex flex-wrap items-center gap-1.5" role="group" aria-label="按状态筛选">
        <button
          v-for="item in [
            { key: 'all', label: '全部', count: statusCounts.all },
            { key: 'running', label: '运行中', count: statusCounts.running },
            { key: 'stopped', label: '已停止', count: statusCounts.stopped },
            { key: 'error', label: '异常', count: statusCounts.error },
            { key: 'drift', label: '待重建', count: statusCounts.drift },
          ] as const"
          :key="item.key"
          type="button"
          class="inline-flex h-8 items-center gap-1.5 rounded-full border px-3 text-[12.5px] font-medium transition-colors"
          :class="
            statusFilter === item.key
              ? 'border-[#1565BF]/60 bg-[#1565BF]/18 text-[var(--accent-ink)]'
              : 'border-[var(--border)] bg-[var(--surface)] text-[var(--fg-2)] hover:border-[var(--border-strong)] hover:text-[var(--fg)]'
          "
          @click="statusFilter = item.key"
        >
          <span>{{ item.label }}</span>
          <span class="mono text-[11px] opacity-80">{{ item.count }}</span>
        </button>
      </div>

      <!-- Category dropdown when multiple categories exist -->
      <div v-if="categories.length > 1" class="flex items-center">
        <select
          v-model="categoryFilter"
          aria-label="按分类筛选"
          class="h-8 rounded-lg border border-[var(--border)] bg-[var(--surface)] px-2.5 text-[12.5px] text-[var(--fg-2)] transition-colors hover:border-[var(--border-strong)]"
        >
          <option value="all">全部分类</option>
          <option v-for="cat in categories" :key="cat" :value="cat">
            {{ cat }}
          </option>
        </select>
      </div>

      <!-- Search -->
      <div class="relative ml-auto w-full sm:w-[276px]">
        <Search :size="15" class="pointer-events-none absolute top-1/2 left-3 -translate-y-1/2 text-[var(--muted)]" />
        <input
          v-model="searchQuery"
          type="search"
          placeholder="搜索服务、端口、卡号、容器…"
          aria-label="搜索服务"
          class="h-9 w-full rounded-lg border border-[var(--border)] bg-[var(--surface)] pr-3 pl-9 text-[13px] text-[var(--fg)] placeholder:text-[var(--muted)] transition-colors hover:border-[var(--border-strong)] focus:border-[#1565BF]"
          @keydown.esc="searchQuery = ''"
        />
      </div>
    </div>

    <!-- List Panel -->
    <div class="overflow-hidden rounded-2xl border border-[var(--border)] bg-[var(--surface)]">
      <!-- Table Header -->
      <div
        v-if="filteredGroups.length > 0"
        class="hidden lg:grid lg:grid-cols-[minmax(0,1fr)_175px_150px_280px] lg:items-center lg:gap-5 lg:border-b lg:border-[var(--border-soft)] lg:bg-[var(--surface-2)]/60 lg:px-5 lg:py-2.5"
      >
        <span class="mono text-[10.5px] font-semibold tracking-[0.1em] text-[var(--muted)] uppercase">服务 / 实例</span>
        <span class="mono text-[10.5px] font-semibold tracking-[0.1em] text-[var(--muted)] uppercase">运行态 &amp; 健康度</span>
        <span class="mono text-[10.5px] font-semibold tracking-[0.1em] text-[var(--muted)] uppercase">端口 &amp; 算力卡</span>
        <span class="mono text-right text-[10.5px] font-semibold tracking-[0.1em] text-[var(--muted)] uppercase">操作</span>
      </div>

      <!-- App Groups & Rows -->
      <div v-if="filteredGroups.length > 0" class="divide-y divide-[var(--border-soft)]">
        <div v-for="group in filteredGroups" :key="group.key">
          <!-- Multi-instance group header (auto-shown when 2+ instances exist) -->
          <div
            v-if="isGrouped(group)"
            class="flex flex-wrap items-center justify-between gap-2 bg-[var(--surface-2)]/35 px-5 py-2.5"
          >
            <button
              type="button"
              class="flex items-center gap-2 text-left text-[13px] font-medium text-[var(--fg)] hover:text-[var(--accent-ink)]"
              @click="toggleGroup(group.key)"
            >
              <ChevronDown v-if="isGroupExpanded(group)" :size="15" class="text-[var(--muted)]" />
              <ChevronRight v-else :size="15" class="text-[var(--muted)]" />
              <Layers :size="14" class="text-[var(--accent-ink)]" />
              <span>{{ group.app.name }}</span>
              <span class="mono rounded border border-[var(--border)] bg-[var(--surface)] px-1.5 py-0.5 text-[10.5px] text-[var(--muted)]">
                {{ group.app.id }}
              </span>
              <span class="mono rounded-full bg-[var(--surface-3)] px-2 py-0.5 text-[10.5px] text-[var(--fg-2)]">
                {{ group.instances.length }} 实例
              </span>
              <span
                v-if="cluster.selectedScope === 'all'"
                class="mono rounded border border-[var(--border)] bg-[var(--surface-2)] px-1.5 py-0.5 text-[10.5px] text-[var(--muted)]"
              >
                {{ group.nodeId }}
              </span>
            </button>

            <button
              v-if="auth.canOperate"
              type="button"
              class="inline-flex h-7 items-center gap-1 rounded-md border border-[var(--border)] bg-[var(--surface)] px-2.5 text-xs font-medium text-[var(--fg-2)] transition-colors hover:border-[#1565BF]/60 hover:text-[var(--accent-ink)]"
              @click="emit('openAddInstance', { nodeId: group.nodeId, app: group.app })"
            >
              <Plus :size="13" />
              <span>新增实例</span>
            </button>
          </div>

          <!-- Instance Rows -->
          <Transition name="collapse">
            <div v-show="isGroupExpanded(group)" class="divide-y divide-[var(--border-soft)]">
              <article
                v-for="inst in group.instances"
                :key="`${group.nodeId}/${inst.ref}`"
                class="grid grid-cols-1 items-center gap-4 px-5 py-4 transition-colors hover:bg-[var(--surface-2)]/70 lg:grid-cols-[minmax(0,1fr)_175px_150px_280px] lg:gap-5"
                :class="{ 'lg:pl-10': isGrouped(group) }"
              >
                <!-- Identity -->
                <div class="min-w-0 space-y-1.5">
                  <div class="flex flex-wrap items-center gap-2">
                    <Box
                      v-if="!isGrouped(group)"
                      :size="15"
                      class="shrink-0 text-[var(--muted)]"
                      aria-hidden="true"
                    />
                    <span
                      class="h-2 w-2 shrink-0 rounded-full"
                      :class="{
                        'bg-emerald-400': instanceStatusMeta(inst.status).tone === 'running',
                        'bg-amber-400 dot-pulse': instanceStatusMeta(inst.status).tone === 'pending',
                        'bg-red-400': instanceStatusMeta(inst.status).tone === 'error',
                        'border-[1.5px] border-[var(--muted)]': instanceStatusMeta(inst.status).tone === 'stopped',
                      }"
                    />
                    <button
                      type="button"
                      class="text-left text-[15px] font-semibold tracking-tight text-[var(--fg)] transition-colors hover:text-[var(--accent-ink)]"
                      @click="emit('openDrawer', { nodeId: group.nodeId, app: group.app, instance: inst })"
                    >
                      {{ isGrouped(group) ? `${group.app.name} #${inst.instance_id}` : group.app.name }}
                    </button>

                    <span class="mono rounded border border-[var(--border)] bg-[var(--surface-2)] px-1.5 py-0.5 text-[10.5px] text-[var(--fg-2)]">
                      {{ group.app.runtime }}
                    </span>
                    <span class="mono rounded border border-[var(--border-soft)] bg-[var(--surface-2)] px-1.5 py-0.5 text-[10.5px] text-[var(--muted)]">
                      {{ group.app.category }}
                    </span>
                    <span
                      v-if="cluster.selectedScope === 'all'"
                      class="mono rounded border border-[var(--border)] bg-[var(--surface-2)] px-1.5 py-0.5 text-[10.5px] text-[var(--muted)]"
                    >
                      {{ group.nodeId }}
                    </span>
                    <span
                      v-if="isLegacyInstance(inst)"
                      class="mono rounded border border-dashed border-amber-500/45 bg-amber-500/10 px-1.5 py-0.5 text-[10px] text-amber-300"
                      title="由原手工脚本启动，尚未由 AlcorOps 接管生命周期"
                    >
                      legacy
                    </span>
                  </div>

                  <div class="mono flex flex-wrap items-center gap-x-2 gap-y-1 text-[11.5px] text-[var(--muted)]">
                    <span>{{ inst.ref }}</span>
                    <span v-if="formatVersion(inst.version)">· {{ formatVersion(inst.version) }}</span>
                    <span v-if="inst.containers.length > 1">· {{ inst.containers.length }} 容器栈</span>
                    <span
                      v-if="hasNonLegacyDrift(inst)"
                      class="inline-flex items-center gap-1 rounded border border-amber-500/40 bg-amber-500/10 px-1.5 py-px text-[10.5px] text-amber-300"
                      :title="`配置漂移: ${inst.drift.join(', ')}`"
                    >
                      <AlertTriangle :size="11" />
                      <span>配置漂移 ({{ inst.drift.length }})</span>
                    </span>
                    <span
                      v-if="inst.note && !inst.note.startsWith('DRIFT:')"
                      class="inline-flex items-center gap-1 rounded border border-amber-500/35 bg-amber-500/10 px-1.5 py-px text-[10.5px] text-amber-300"
                    >
                      {{ inst.note }}
                    </span>
                  </div>
                </div>

                <!-- Status & Health -->
                <div class="flex flex-wrap items-center gap-2 lg:grid lg:justify-items-start lg:gap-1">
                  <div class="flex items-center gap-1.5">
                    <span
                      class="inline-flex items-center gap-1.5 rounded-full border px-2.5 py-0.5 text-[12px] font-semibold"
                      :class="{
                        'border-emerald-500/30 bg-emerald-500/12 text-emerald-400': instanceStatusMeta(inst.status).tone === 'running',
                        'border-amber-500/35 bg-amber-500/12 text-amber-300': instanceStatusMeta(inst.status).tone === 'pending',
                        'border-red-500/35 bg-red-500/12 text-red-400': instanceStatusMeta(inst.status).tone === 'error',
                        'border-[var(--border)] bg-[var(--surface-2)] text-[var(--muted)]': instanceStatusMeta(inst.status).tone === 'stopped',
                      }"
                    >
                      {{ instanceStatusMeta(inst.status).label }}
                    </span>

                    <span
                      v-if="healthMeta(inst.health).tone !== 'none'"
                      class="mono rounded-full border px-2 py-0.5 text-[10.5px]"
                      :class="{
                        'border-emerald-500/25 bg-emerald-500/10 text-emerald-300': healthMeta(inst.health).tone === 'healthy',
                        'border-amber-500/30 bg-amber-500/10 text-amber-300': healthMeta(inst.health).tone === 'starting',
                        'border-red-500/35 bg-red-500/10 text-red-300': healthMeta(inst.health).tone === 'unhealthy',
                      }"
                    >
                      {{ healthMeta(inst.health).label }}
                    </span>
                  </div>

                  <span class="mono text-[11.5px] text-[var(--muted)]">
                    <template v-if="cluster.activeTaskForInstance(group.nodeId, group.app.id, inst.instance_id)">
                      <span class="text-amber-300 dot-pulse">
                        任务执行中 ({{ cluster.activeTaskForInstance(group.nodeId, group.app.id, inst.instance_id)?.action }})…
                      </span>
                    </template>
                    <template v-else>
                      {{ inst.uptime && inst.uptime !== '-' ? `运行 ${inst.uptime}` : '未运行' }}
                    </template>
                  </span>
                </div>

                <!-- Port & Devices -->
                <div class="mono flex flex-wrap items-center gap-3 text-xs lg:grid lg:gap-1">
                  <span class="text-[var(--fg-2)]">
                    {{ inst.port ? `:${inst.port}` : '无端口' }}
                    <span class="ml-1 text-[10.5px] text-[var(--muted)]">{{ group.app.network?.mode || '' }}</span>
                  </span>
                  <span class="text-[11.5px] text-[var(--muted)]">
                    {{ formatDeviceLabel(inst.devices, group.app.accelerator?.type) }}
                  </span>
                </div>

                <!-- Actions -->
                <div class="flex flex-wrap items-center justify-start gap-1.5 lg:justify-end">
                  <template v-if="auth.canOperate">
                    <button
                      v-if="hasNonLegacyDrift(inst) && inst.managed"
                      type="button"
                      class="inline-flex h-8 items-center gap-1 rounded-lg border border-amber-500/45 bg-amber-500/15 px-2.5 text-xs font-semibold text-amber-200 transition-colors hover:bg-amber-500/25 disabled:opacity-45"
                      :disabled="Boolean(cluster.activeTaskForInstance(group.nodeId, group.app.id, inst.instance_id))"
                      title="应用新配置并重建容器"
                      @click="handleAction(group.nodeId, group.app, inst, 'recreate')"
                    >
                      <Wrench :size="13" />
                      <span>重建</span>
                    </button>

                    <button
                      v-if="isStoppedStatus(inst.status)"
                      type="button"
                      class="inline-flex h-8 items-center gap-1 rounded-lg border border-white/15 bg-[var(--accent-fill)] px-2.5 text-xs font-semibold text-white transition-colors hover:bg-[#1d72d3] disabled:opacity-45"
                      :disabled="Boolean(cluster.activeTaskForInstance(group.nodeId, group.app.id, inst.instance_id))"
                      @click="handleAction(group.nodeId, group.app, inst, 'start')"
                    >
                      <Play :size="13" />
                      <span>启动</span>
                    </button>

                    <template v-else>
                      <button
                        type="button"
                        class="inline-flex h-8 items-center gap-1 rounded-lg border border-[var(--border)] px-2.5 text-xs font-medium text-[var(--fg-2)] transition-colors hover:border-[var(--border-strong)] hover:bg-[var(--surface-3)] hover:text-[var(--fg)] disabled:opacity-45"
                        :disabled="Boolean(cluster.activeTaskForInstance(group.nodeId, group.app.id, inst.instance_id))"
                        @click="handleAction(group.nodeId, group.app, inst, 'restart')"
                      >
                        <RotateCw :size="13" />
                        <span>重启</span>
                      </button>
                      <button
                        type="button"
                        class="inline-flex h-8 items-center gap-1 rounded-lg border border-red-500/35 px-2.5 text-xs font-medium text-red-400 transition-colors hover:border-red-500/70 hover:bg-red-500/12 disabled:opacity-40"
                        :disabled="!inst.managed || cluster.activeTaskForInstance(group.nodeId, group.app.id, inst.instance_id)?.action === 'stop'"
                        :title="inst.managed ? '优雅停止服务 (docker compose stop)' : '老业务 legacy 容器受保护，禁止直接停止'"
                        @click="handleAction(group.nodeId, group.app, inst, 'stop', false)"
                      >
                        <Square :size="12" />
                        <span>停止</span>
                      </button>
                      <button
                        type="button"
                        class="inline-flex h-8 items-center gap-1 rounded-lg border border-red-500/55 bg-red-500/15 px-2.5 text-xs font-semibold text-red-300 transition-colors hover:border-red-400 hover:bg-red-500/25 disabled:opacity-40"
                        :disabled="!inst.managed"
                        :title="inst.managed ? '立即发送 SIGKILL 强制终止容器并释放显存' : '老业务 legacy 容器受保护，禁止直接停止'"
                        @click="handleAction(group.nodeId, group.app, inst, 'stop', true)"
                      >
                        <OctagonX :size="12" />
                        <span>强停</span>
                      </button>
                    </template>
                  </template>

                  <div class="ml-1 flex items-center gap-1 border-l border-[var(--border)] pl-2">
                    <button
                      v-if="auth.canOperate && group.app.multi_instance && !isGrouped(group)"
                      type="button"
                      class="grid h-8 w-8 place-items-center rounded-lg text-[var(--muted)] transition-colors hover:bg-[var(--surface-3)] hover:text-[var(--accent-ink)]"
                      title="新增多实例"
                      aria-label="新增多实例"
                      @click="emit('openAddInstance', { nodeId: group.nodeId, app: group.app })"
                    >
                      <Plus :size="15" />
                    </button>

                    <button
                      v-if="auth.canOperate"
                      type="button"
                      class="grid h-8 w-8 place-items-center rounded-lg text-[var(--muted)] transition-colors hover:bg-[var(--surface-3)] hover:text-[var(--fg)]"
                      title="编辑配置"
                      aria-label="编辑配置"
                      @click="emit('openConfig', { nodeId: group.nodeId, app: group.app, instance: inst })"
                    >
                      <Settings2 :size="15" />
                    </button>

                    <button
                      type="button"
                      class="grid h-8 w-8 place-items-center rounded-lg text-[var(--muted)] transition-colors hover:bg-[var(--surface-3)] hover:text-[var(--fg)]"
                      title="容器详情与实时日志"
                      aria-label="容器详情与实时日志"
                      @click="emit('openDrawer', { nodeId: group.nodeId, app: group.app, instance: inst })"
                    >
                      <Terminal :size="15" />
                    </button>

                    <button
                      v-if="auth.canOperate && group.app.multi_instance && group.app.instances.length > 1"
                      type="button"
                      class="grid h-8 w-8 place-items-center rounded-lg text-[var(--muted)] transition-colors hover:bg-red-500/12 hover:text-red-400"
                      title="删除此实例"
                      aria-label="删除此实例"
                      @click="emit('confirmDeleteInstance', { nodeId: group.nodeId, app: group.app, instance: inst })"
                    >
                      <Trash2 :size="14" />
                    </button>
                  </div>
                </div>
              </article>
            </div>
          </Transition>
        </div>
      </div>

      <!-- Empty State -->
      <div v-else class="grid justify-items-center gap-2.5 px-6 py-12 text-center">
        <span class="grid h-10 w-10 place-items-center rounded-xl border border-[var(--border)] bg-[var(--surface-2)] text-[var(--muted)]">
          <Search :size="18" />
        </span>
        <h3 class="text-[15px] font-semibold text-[var(--fg)]">没有匹配的服务实例</h3>
        <p class="text-[13px] text-[var(--muted)]">换个关键字，或者清除筛选条件后再试。</p>
        <button
          type="button"
          class="mt-1 h-8 rounded-lg border border-[var(--border)] px-3 text-xs font-medium text-[var(--fg-2)] transition-colors hover:border-[var(--border-strong)] hover:bg-[var(--surface-2)]"
          @click="resetFilters"
        >
          清除筛选
        </button>
      </div>
    </div>
  </section>
</template>
