<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { Activity, ExternalLink, Play, Search, Shield } from 'lucide-vue-next'
import * as api from '@/api/client'
import type { AppTaskProgress, AuditLog, BootstrapStep, Task } from '@/api/types'
import { useAuthStore } from '@/stores/auth'
import { useClusterStore } from '@/stores/cluster'
import { useToastStore } from '@/stores/toast'
import { formatDateTime } from '@/utils/format'
import AppShell from '@/components/AppShell.vue'

type TasksTab = 'tasks' | 'audit'

const route = useRoute()
const router = useRouter()
const auth = useAuthStore()
const cluster = useClusterStore()
const toast = useToastStore()

const activeTab = ref<TasksTab>('tasks')
const loading = ref(false)

const tasks = ref<Task[]>([])
const taskNodeFilter = ref('')
const taskActionFilter = ref('')
const taskStatusFilter = ref('')
const taskSearch = ref('')
const retryingInstanceKey = ref('')
let pollTimer: number | null = null
let pollErrors = 0

const audits = ref<AuditLog[]>([])
const auditSearch = ref('')

const highlightedTaskId = computed(() => String(route.query.task || ''))

function syncTabFromRoute() {
  const q = String(route.query.tab || 'tasks')
  activeTab.value = q === 'audit' ? 'audit' : 'tasks'
  if (typeof route.query.q === 'string') {
    taskSearch.value = route.query.q
  }
}

function switchTab(tab: TasksTab) {
  activeTab.value = tab
  void router.replace({ path: '/tasks', query: { tab } })
}

const filteredTasks = computed(() => {
  const q = taskSearch.value.trim().toLowerCase()
  return tasks.value.filter((t) => {
    if (taskNodeFilter.value && t.node_id !== taskNodeFilter.value) return false
    if (taskActionFilter.value && t.action !== taskActionFilter.value) return false
    if (taskStatusFilter.value && t.status !== taskStatusFilter.value) return false
    if (q) {
      const hay = [t.id, t.node_id, t.app_id, t.instance_id, t.action, t.error_msg].join(' ').toLowerCase()
      if (!hay.includes(q)) return false
    }
    return true
  })
})

const filteredAudits = computed(() => {
  const q = auditSearch.value.trim().toLowerCase()
  if (!q) return audits.value
  return audits.value.filter((a) =>
    [a.operator_name, a.action, a.target_type, a.target_id, a.ip_addr, a.detail_json]
      .join(' ')
      .toLowerCase()
      .includes(q),
  )
})

function parseAppTaskProgress(t: Task): AppTaskProgress | null {
  if (t.action !== 'deploy' && t.action !== 'rollback') return null
  if (!t.result_json || t.result_json === '{}') return null
  try {
    const parsed = JSON.parse(t.result_json) as Partial<AppTaskProgress>
    if (!Array.isArray(parsed.instances)) return null
    return {
      phase: parsed.phase || '',
      message: parsed.message || '',
      revision: parsed.revision,
      snapshot_tag: parsed.snapshot_tag,
      stopped_instances: parsed.stopped_instances,
      instances: parsed.instances,
    }
  } catch {
    return null
  }
}

function parseBootstrapSteps(t: Task): BootstrapStep[] | null {
  if (!['bootstrap', 'agent_upgrade', 'agent_reinstall', 'agent_uninstall'].includes(t.action) || !t.result_json || t.result_json === '{}') return null
  try {
    const parsed = JSON.parse(t.result_json) as { steps?: BootstrapStep[] }
    return Array.isArray(parsed.steps) ? parsed.steps : null
  } catch {
    return null
  }
}

function instanceStatusLabel(status: string): string {
  switch (status) {
    case 'config_written':
      return '已写配置'
    case 'starting':
      return '启动中'
    case 'ready':
      return '已就绪'
    case 'failed':
      return '失败'
    case 'skipped':
      return '未启动'
    default:
      return '等待中'
  }
}

function instanceStatusClass(status: string): string {
  switch (status) {
    case 'ready':
      return 'border-emerald-500/35 bg-emerald-500/12 text-emerald-300'
    case 'starting':
      return 'border-amber-500/35 bg-amber-500/12 text-amber-300'
    case 'config_written':
      return 'border-[#1565BF]/45 bg-[#1565BF]/15 text-[var(--accent-ink)]'
    case 'failed':
      return 'border-red-500/40 bg-red-500/12 text-red-300'
    default:
      return 'border-[var(--border)] bg-[var(--surface-2)] text-[var(--muted)]'
  }
}

function stopPollTimer() {
  if (pollTimer !== null) {
    window.clearTimeout(pollTimer)
    pollTimer = null
  }
}

function schedulePollIfActive(delayMs = 2000) {
  stopPollTimer()
  if (activeTab.value !== 'tasks') return
  const hasActive = tasks.value.some((t) => t.status === 'running' || t.status === 'pending')
  if (!hasActive) return
  pollTimer = window.setTimeout(() => {
    void loadCurrentTab(true)
  }, delayMs)
}

async function retryInstance(t: Task, instId: string) {
  const key = `${t.id}:${instId}`
  retryingInstanceKey.value = key
  const action = t.action === 'rollback' ? 'recreate' : 'start'
  try {
    await cluster.triggerInstanceAction(t.node_id, t.app_id, instId, action, { snapshot: false })
    await loadCurrentTab(true)
  } catch {
    // triggerInstanceAction already pushes toast
  } finally {
    retryingInstanceKey.value = ''
  }
}

function jumpToInstance(t: Task, instId?: string) {
  const targetInst = instId || t.instance_id || '1'
  void router.push({
    path: '/',
    query: { node: t.node_id, app: t.app_id, inst: targetInst },
  })
}

async function loadCurrentTab(silent = false) {
  if (!silent) loading.value = true
  try {
    if (activeTab.value === 'tasks') {
      tasks.value = await api.listTasks(undefined, 150)
      pollErrors = 0
      schedulePollIfActive(2000)
    } else {
      stopPollTimer()
      audits.value = await api.listAuditLogs(200)
    }
  } catch (err) {
    if (!silent) {
      toast.push('error', '加载数据失败', err instanceof Error ? err.message : String(err))
    }
    const hasActive = tasks.value.some((t) => t.status === 'running' || t.status === 'pending')
    if (activeTab.value === 'tasks' && (hasActive || silent)) {
      pollErrors++
      if (pollErrors <= 10) {
        schedulePollIfActive(Math.min(10000, 2000 * pollErrors))
      }
    }
  } finally {
    if (!silent) loading.value = false
  }
}

watch(
  () => [route.query.tab, route.query.q],
  () => {
    syncTabFromRoute()
    void loadCurrentTab()
  },
)

onMounted(() => {
  cluster.startStream()
  if (!cluster.overview) {
    void cluster.refreshNow(false)
  }
  syncTabFromRoute()
  void loadCurrentTab()
})

onBeforeUnmount(() => {
  stopPollTimer()
  cluster.stopStream()
})
</script>

<template>
  <AppShell
    crumb-section="任务与审计"
    :crumb-detail="activeTab === 'tasks' ? '异步任务' : '操作审计'"
    @refresh="loadCurrentTab"
  >
    <div class="flex flex-wrap items-end justify-between gap-4">
      <div>
        <h1 class="text-[26px] font-semibold tracking-tight text-[var(--fg)]">任务与操作审计</h1>
        <p class="mt-1 text-[13px] text-[var(--muted)]">
          查看容器启停/装机异步任务状态，以及全量控制台操作审计追踪。
        </p>
      </div>

      <div class="flex flex-wrap items-center gap-1.5 rounded-xl border border-[var(--border)] bg-[var(--surface)] p-1">
        <button
          type="button"
          class="inline-flex h-8 items-center gap-1.5 rounded-lg px-3 text-xs font-medium transition-colors"
          :class="activeTab === 'tasks' ? 'bg-[#1565BF]/22 text-[var(--accent-ink)]' : 'text-[var(--fg-2)] hover:bg-[var(--surface-2)]'"
          @click="switchTab('tasks')"
        >
          <Activity :size="14" />
          <span>异步任务</span>
        </button>

        <button
          type="button"
          class="inline-flex h-8 items-center gap-1.5 rounded-lg px-3 text-xs font-medium transition-colors"
          :class="activeTab === 'audit' ? 'bg-[#1565BF]/22 text-[var(--accent-ink)]' : 'text-[var(--fg-2)] hover:bg-[var(--surface-2)]'"
          @click="switchTab('audit')"
        >
          <Shield :size="14" />
          <span>操作审计</span>
        </button>
      </div>
    </div>

    <!-- Async Tasks -->
    <section v-if="activeTab === 'tasks'" class="space-y-3">
      <div class="flex flex-wrap items-center gap-2.5">
        <div class="relative w-full sm:w-[220px]">
          <Search :size="14" class="pointer-events-none absolute top-1/2 left-3 -translate-y-1/2 text-[var(--muted)]" />
          <input
            v-model="taskSearch"
            type="search"
            placeholder="搜索服务、任务号或错误…"
            class="h-9 w-full rounded-lg border border-[var(--border)] bg-[var(--surface)] pr-3 pl-8 text-xs text-[var(--fg)]"
          />
        </div>
        <select
          v-model="taskNodeFilter"
          class="mono h-9 rounded-lg border border-[var(--border)] bg-[var(--surface)] px-3 text-xs text-[var(--fg-2)]"
        >
          <option value="">全部节点</option>
          <option v-for="no in cluster.nodes" :key="no.node.id" :value="no.node.id">
            {{ no.node.display_name || no.node.id }}
          </option>
        </select>
        <select
          v-model="taskActionFilter"
          class="h-9 rounded-lg border border-[var(--border)] bg-[var(--surface)] px-3 text-xs text-[var(--fg-2)]"
        >
          <option value="">全部动作</option>
          <option value="deploy">deploy（部署）</option>
          <option value="rollback">rollback（回滚）</option>
          <option value="start">start（启动）</option>
          <option value="stop">stop（停止）</option>
          <option value="restart">restart（重启）</option>
          <option value="recreate">recreate（重建）</option>
          <option value="bootstrap">bootstrap（装机）</option>
          <option value="agent_upgrade">升级 Agent</option>
          <option value="agent_reinstall">重装 Agent</option>
          <option value="agent_uninstall">卸载 Agent</option>
        </select>
        <select
          v-model="taskStatusFilter"
          class="h-9 rounded-lg border border-[var(--border)] bg-[var(--surface)] px-3 text-xs text-[var(--fg-2)]"
        >
          <option value="">全部状态</option>
          <option value="running">运行中</option>
          <option value="succeeded">成功</option>
          <option value="failed">失败</option>
        </select>
        <span class="mono ml-auto text-xs text-[var(--muted)]">共 {{ filteredTasks.length }} 条任务</span>
      </div>

      <div class="overflow-x-auto rounded-2xl border border-[var(--border)] bg-[var(--surface)]">
        <table class="w-full min-w-[760px] border-collapse text-left text-xs">
          <thead>
            <tr class="mono border-b border-[var(--border-soft)] bg-[var(--surface-2)]/60 text-[10.5px] tracking-wider text-[var(--muted)] uppercase">
              <th class="px-4 py-3">目标实例</th>
              <th class="px-4 py-3">动作</th>
              <th class="px-4 py-3">状态</th>
              <th class="px-4 py-3">创建时间</th>
              <th class="px-4 py-3">结果 / 实例进度 / 恢复</th>
            </tr>
          </thead>
          <tbody class="divide-y divide-[var(--border-soft)]">
            <tr v-if="loading && filteredTasks.length === 0">
              <td colspan="5" class="px-4 py-8 text-center text-[var(--muted)]">加载任务列表…</td>
            </tr>
            <tr v-else-if="filteredTasks.length === 0">
              <td colspan="5" class="px-4 py-8 text-center text-[var(--muted)]">暂无异步任务记录</td>
            </tr>
            <tr
              v-for="t in filteredTasks"
              :key="t.id"
              class="hover:bg-[var(--surface-2)]/50"
              :class="highlightedTaskId && t.id === highlightedTaskId ? 'bg-[#1565BF]/12' : ''"
            >
              <td class="mono px-4 py-3 align-top text-[var(--fg)]">
                <div class="flex items-center gap-1.5">
                  <span>{{ t.node_id }} / {{ t.app_id }}{{ t.instance_id ? `#${t.instance_id}` : '' }}</span>
                  <button
                    v-if="t.app_id && t.app_id !== 'alcorops-agent'"
                    type="button"
                    class="inline-flex h-5 w-5 items-center justify-center rounded border border-[var(--border)] text-[var(--muted)] hover:border-[var(--border-strong)] hover:text-[var(--fg)]"
                    title="跳转到控制台实例详情"
                    @click="jumpToInstance(t, parseAppTaskProgress(t)?.instances?.[0]?.instance_id)"
                  >
                    <ExternalLink :size="11" />
                  </button>
                </div>
                <p class="mt-0.5 text-[10px] text-[var(--muted)]">{{ t.id.slice(0, 8) }}</p>
              </td>
              <td class="mono px-4 py-3 align-top text-[var(--fg-2)]">{{ t.action }}</td>
              <td class="px-4 py-3 align-top">
                <span
                  class="mono inline-flex rounded-full border px-2 py-0.5 text-[10.5px] font-medium"
                  :class="{
                    'border-emerald-500/30 bg-emerald-500/12 text-emerald-400': t.status === 'succeeded',
                    'border-amber-500/35 bg-amber-500/12 text-amber-300 dot-pulse': t.status === 'running' || t.status === 'pending',
                    'border-red-500/35 bg-red-500/12 text-red-400': t.status === 'failed',
                    'border-[var(--border)] bg-[var(--surface-2)] text-[var(--muted)]': t.status === 'cancelled',
                  }"
                >
                  {{ t.status }}
                </span>
              </td>
              <td class="mono px-4 py-3 align-top text-[var(--muted)] whitespace-nowrap">{{ formatDateTime(t.created_at) }}</td>
              <td class="max-w-[440px] px-4 py-3 align-top">
                <template v-if="parseAppTaskProgress(t)">
                  <div class="space-y-2">
                    <p class="text-[11.5px] text-[var(--fg-2)]">
                      {{ parseAppTaskProgress(t)!.message }}
                    </p>
                    <p
                      v-if="t.error_msg && t.error_msg !== parseAppTaskProgress(t)!.message"
                      class="mono text-[11px] text-red-300 break-words"
                    >
                      中断/错误：{{ t.error_msg }}
                    </p>
                    <p
                      v-if="parseAppTaskProgress(t)!.snapshot_tag || parseAppTaskProgress(t)!.stopped_instances?.length"
                      class="mono text-[10.5px] text-[var(--muted)]"
                    >
                      <span v-if="parseAppTaskProgress(t)!.snapshot_tag">
                        备份快照: {{ parseAppTaskProgress(t)!.snapshot_tag }}
                      </span>
                      <span
                        v-if="parseAppTaskProgress(t)!.snapshot_tag && parseAppTaskProgress(t)!.stopped_instances?.length"
                      > · </span>
                      <span v-if="parseAppTaskProgress(t)!.stopped_instances?.length">
                        已停多余实例: {{ parseAppTaskProgress(t)!.stopped_instances!.map((x) => `#${x}`).join(', ') }}
                      </span>
                    </p>
                    <div class="space-y-1">
                      <div
                        v-for="inst in parseAppTaskProgress(t)!.instances"
                        :key="inst.instance_id"
                        class="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-[var(--border-soft)] bg-[#0B0B0E] px-2.5 py-1.5"
                      >
                        <div class="min-w-0 flex-1 space-y-0.5">
                          <div class="flex items-center gap-1.5">
                            <span class="mono font-medium text-[var(--fg)]">{{ inst.ref }}</span>
                            <span
                              class="rounded-full border px-1.5 py-0.2 text-[10px]"
                              :class="instanceStatusClass(inst.status)"
                            >
                              {{ instanceStatusLabel(inst.status) }}
                            </span>
                          </div>
                          <p v-if="inst.error" class="text-[11px] text-red-300 break-words">{{ inst.error }}</p>
                          <p v-else-if="inst.detail" class="text-[11px] text-[var(--muted)]">{{ inst.detail }}</p>
                        </div>
                        <div class="flex items-center gap-1">
                          <button
                            v-if="
                              auth.canOperate &&
                              t.status !== 'running' &&
                              t.status !== 'pending' &&
                              (inst.status === 'failed' ||
                                inst.status === 'skipped' ||
                                inst.status === 'config_written' ||
                                inst.status === 'starting' ||
                                inst.status === 'pending')
                            "
                            type="button"
                            class="inline-flex h-6 items-center gap-1 rounded border border-[#1565BF]/50 bg-[#1565BF]/15 px-2 text-[10.5px] font-medium text-[var(--accent-ink)] hover:bg-[#1565BF]/25 disabled:opacity-50"
                            :disabled="retryingInstanceKey === `${t.id}:${inst.instance_id}`"
                            @click="retryInstance(t, inst.instance_id)"
                          >
                            <Play :size="10" />
                            <span>{{ t.action === 'rollback' ? '单独重建' : '单独补启' }}</span>
                          </button>
                          <button
                            type="button"
                            class="inline-flex h-6 items-center rounded border border-[var(--border)] px-2 text-[10.5px] text-[var(--fg-2)] hover:bg-[var(--surface-2)]"
                            @click="jumpToInstance(t, inst.instance_id)"
                          >
                            详情
                          </button>
                        </div>
                      </div>
                    </div>
                  </div>
                </template>
                <template v-else-if="parseBootstrapSteps(t)">
                  <div class="flex flex-wrap gap-1.5">
                    <span
                      v-for="st in parseBootstrapSteps(t)"
                      :key="st.name"
                      class="rounded border px-1.5 py-0.5 text-[10.5px]"
                      :class="{
                        'border-emerald-500/35 bg-emerald-500/10 text-emerald-300': st.status === 'done',
                        'border-amber-500/35 bg-amber-500/10 text-amber-300': st.status === 'running',
                        'border-red-500/35 bg-red-500/10 text-red-300': st.status === 'failed',
                        'border-[var(--border)] text-[var(--muted)]': st.status === 'pending',
                      }"
                    >
                      {{ st.label }}
                    </span>
                  </div>
                  <p v-if="t.error_msg" class="mono mt-1.5 text-[11px] text-red-300 break-words">{{ t.error_msg }}</p>
                </template>
                <template v-else>
                  <span v-if="t.error_msg" class="mono text-red-300 break-words">{{ t.error_msg }}</span>
                  <span v-else class="mono text-[var(--muted)] break-all">{{ t.result_json !== '{}' ? t.result_json : '-' }}</span>
                </template>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </section>

    <!-- Audit Logs -->
    <section v-else class="space-y-3">
      <div class="flex flex-wrap items-center gap-2.5">
        <div class="relative w-full sm:w-[300px]">
          <Search :size="14" class="pointer-events-none absolute top-1/2 left-3 -translate-y-1/2 text-[var(--muted)]" />
          <input
            v-model="auditSearch"
            type="search"
            placeholder="搜索操作人、动作、目标、IP…"
            class="h-9 w-full rounded-lg border border-[var(--border)] bg-[var(--surface)] pr-3 pl-8 text-xs text-[var(--fg)]"
          />
        </div>
        <span class="mono ml-auto text-xs text-[var(--muted)]">最近 {{ filteredAudits.length }} 条审计记录</span>
      </div>

      <div class="overflow-x-auto rounded-2xl border border-[var(--border)] bg-[var(--surface)]">
        <table class="w-full min-w-[820px] border-collapse text-left text-xs">
          <thead>
            <tr class="mono border-b border-[var(--border-soft)] bg-[var(--surface-2)]/60 text-[10.5px] tracking-wider text-[var(--muted)] uppercase">
              <th class="px-4 py-3">时间</th>
              <th class="px-4 py-3">操作人</th>
              <th class="px-4 py-3">动作</th>
              <th class="px-4 py-3">目标</th>
              <th class="px-4 py-3">来源 IP</th>
              <th class="px-4 py-3">脱敏详情</th>
            </tr>
          </thead>
          <tbody class="divide-y divide-[var(--border-soft)]">
            <tr v-if="filteredAudits.length === 0">
              <td colspan="6" class="px-4 py-8 text-center text-[var(--muted)]">暂无审计日志</td>
            </tr>
            <tr v-for="log in filteredAudits" :key="log.id" class="hover:bg-[var(--surface-2)]/50">
              <td class="mono px-4 py-3 text-[var(--muted)] whitespace-nowrap">{{ formatDateTime(log.created_at) }}</td>
              <td class="mono px-4 py-3 font-medium text-[var(--fg)]">{{ log.operator_name }}</td>
              <td class="mono px-4 py-3 text-[var(--accent-ink)]">{{ log.action }}</td>
              <td class="mono px-4 py-3 text-[var(--fg-2)]">{{ log.target_type }}: {{ log.target_id }}</td>
              <td class="mono px-4 py-3 text-[var(--muted)]">{{ log.ip_addr || '-' }}</td>
              <td class="mono max-w-[300px] truncate px-4 py-3 text-[var(--muted)]" :title="log.detail_json">
                {{ log.detail_json !== '{}' ? log.detail_json : '-' }}
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </section>
  </AppShell>
</template>
