<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { Activity, Search, Shield } from 'lucide-vue-next'
import * as api from '@/api/client'
import type { AuditLog, Task } from '@/api/types'
import { useClusterStore } from '@/stores/cluster'
import { useToastStore } from '@/stores/toast'
import { formatDateTime } from '@/utils/format'
import AppShell from '@/components/AppShell.vue'

type TasksTab = 'tasks' | 'audit'

const route = useRoute()
const router = useRouter()
const cluster = useClusterStore()
const toast = useToastStore()

const activeTab = ref<TasksTab>('tasks')
const loading = ref(false)

const tasks = ref<Task[]>([])
const taskNodeFilter = ref('')
const taskStatusFilter = ref('')

const audits = ref<AuditLog[]>([])
const auditSearch = ref('')

function syncTabFromRoute() {
  const q = String(route.query.tab || 'tasks')
  activeTab.value = q === 'audit' ? 'audit' : 'tasks'
}

function switchTab(tab: TasksTab) {
  activeTab.value = tab
  void router.replace({ path: '/tasks', query: { tab } })
}

const filteredTasks = computed(() =>
  tasks.value.filter((t) => {
    if (taskNodeFilter.value && t.node_id !== taskNodeFilter.value) return false
    if (taskStatusFilter.value && t.status !== taskStatusFilter.value) return false
    return true
  }),
)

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

async function loadCurrentTab() {
  loading.value = true
  try {
    if (activeTab.value === 'tasks') {
      tasks.value = await api.listTasks(undefined, 150)
    } else {
      audits.value = await api.listAuditLogs(200)
    }
  } catch (err) {
    toast.push('error', '加载数据失败', err instanceof Error ? err.message : String(err))
  } finally {
    loading.value = false
  }
}

watch(
  () => route.query.tab,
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
              <th class="px-4 py-3">结果 / 错误</th>
            </tr>
          </thead>
          <tbody class="divide-y divide-[var(--border-soft)]">
            <tr v-if="loading && filteredTasks.length === 0">
              <td colspan="5" class="px-4 py-8 text-center text-[var(--muted)]">加载任务列表…</td>
            </tr>
            <tr v-else-if="filteredTasks.length === 0">
              <td colspan="5" class="px-4 py-8 text-center text-[var(--muted)]">暂无异步任务记录</td>
            </tr>
            <tr v-for="t in filteredTasks" :key="t.id" class="hover:bg-[var(--surface-2)]/50">
              <td class="mono px-4 py-3 text-[var(--fg)]">
                {{ t.node_id }} / {{ t.app_id }}{{ t.instance_id ? `#${t.instance_id}` : '' }}
              </td>
              <td class="mono px-4 py-3 text-[var(--fg-2)]">{{ t.action }}</td>
              <td class="px-4 py-3">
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
              <td class="mono px-4 py-3 text-[var(--muted)]">{{ formatDateTime(t.created_at) }}</td>
              <td class="mono max-w-[340px] px-4 py-3">
                <span v-if="t.error_msg" class="text-red-300 break-words">{{ t.error_msg }}</span>
                <span v-else class="text-[var(--muted)] break-all">{{ t.result_json !== '{}' ? t.result_json : '-' }}</span>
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
