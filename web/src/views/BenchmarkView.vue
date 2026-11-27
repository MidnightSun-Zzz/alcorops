<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { Download, Gauge, GitCompare, Plus, Search } from 'lucide-vue-next'
import * as api from '@/api/client'
import type { BenchRunDetail } from '@/api/types'
import { useAuthStore } from '@/stores/auth'
import { useClusterStore } from '@/stores/cluster'
import { useToastStore } from '@/stores/toast'
import { formatDateTime } from '@/utils/format'
import AppShell from '@/components/AppShell.vue'
import BenchAnalysisPanel from '@/components/BenchAnalysisPanel.vue'
import BenchComparePanel from '@/components/BenchComparePanel.vue'
import BenchLaunchPanel from '@/components/BenchLaunchPanel.vue'
import BenchMonitorPanel from '@/components/BenchMonitorPanel.vue'

const auth = useAuthStore()
const cluster = useClusterStore()
const toast = useToastStore()

const runs = ref<BenchRunDetail[]>([])
const loadingList = ref(false)
const showLaunch = ref(false)

const nodeFilter = ref('')
const statusFilter = ref('')
const searchQuery = ref('')

const selectedRunId = ref<string>('')
const selectedDetail = ref<BenchRunDetail | null>(null)
const loadingDetail = ref(false)

const compareIds = ref<string[]>([])
const compareResult = ref<BenchRunDetail[] | null>(null)
const loadingCompare = ref(false)

const filteredRuns = computed(() => {
  const q = searchQuery.value.trim().toLowerCase()
  return runs.value.filter((r) => {
    if (nodeFilter.value && r.node_id !== nodeFilter.value) return false
    if (statusFilter.value && r.status !== statusFilter.value) return false
    if (q) {
      const hay = `${r.id} ${r.app_id} ${r.model_name} ${r.preset} ${r.note}`.toLowerCase()
      if (!hay.includes(q)) return false
    }
    return true
  })
})

function peakTokS(r: BenchRunDetail): string {
  const list = r.cases ?? []
  if (list.length === 0) return '-'
  const peak = list.reduce((mx, c) => Math.max(mx, c.out_tok_s || 0), 0)
  return peak > 0 ? peak.toFixed(1) : '-'
}

function minAvgTTFT(r: BenchRunDetail): string {
  const list = (r.cases ?? []).filter((c) => c.ttft_avg_s > 0)
  if (list.length === 0) return '-'
  const val = list.reduce((s, c) => s + c.ttft_avg_s, 0) / list.length
  return `${val.toFixed(3)}s`
}

function statusBadgeClass(status: string): string {
  switch (status) {
    case 'succeeded':
      return 'bg-emerald-500/15 text-emerald-300'
    case 'running':
    case 'pending':
      return 'bg-amber-500/15 text-amber-300'
    case 'cancelled':
      return 'bg-zinc-500/20 text-zinc-300'
    default:
      return 'bg-red-500/15 text-red-300'
  }
}

async function fetchRuns(autoSelectFirst = true) {
  loadingList.value = true
  try {
    const list = await api.listBenchmarks({ limit: 100 })
    runs.value = list
    if (autoSelectFirst && !selectedRunId.value && list.length > 0) {
      await selectRun(list[0].id)
    }
  } catch (err) {
    toast.push('error', '加载压测记录失败', err instanceof Error ? err.message : String(err))
  } finally {
    loadingList.value = false
  }
}

async function selectRun(runId: string) {
  selectedRunId.value = runId
  compareResult.value = null
  loadingDetail.value = true
  try {
    selectedDetail.value = await api.getBenchmark(runId)
  } catch (err) {
    toast.push('error', '加载压测详情失败', err instanceof Error ? err.message : String(err))
  } finally {
    loadingDetail.value = false
  }
}

function toggleCompareId(runId: string) {
  const idx = compareIds.value.indexOf(runId)
  if (idx >= 0) {
    compareIds.value.splice(idx, 1)
  } else {
    if (compareIds.value.length >= 5) {
      toast.push('info', '最多同时对比 5 组压测记录')
      return
    }
    compareIds.value.push(runId)
  }
}

async function runCompare() {
  if (compareIds.value.length < 2) {
    toast.push('info', '请至少勾选 2 组压测记录进行对比')
    return
  }
  loadingCompare.value = true
  try {
    const res = await api.compareBenchmarks(compareIds.value)
    compareResult.value = res.runs
  } catch (err) {
    toast.push('error', '加载对比数据失败', err instanceof Error ? err.message : String(err))
  } finally {
    loadingCompare.value = false
  }
}

async function onBenchmarkStarted(created: BenchRunDetail) {
  showLaunch.value = false
  compareResult.value = null
  selectedRunId.value = created.id
  selectedDetail.value = created
  await fetchRuns(false)
}

async function onRunCompleted(runId: string) {
  await fetchRuns(false)
  if (selectedRunId.value === runId) {
    await selectRun(runId)
  }
}

function quickDownloadMd(r: BenchRunDetail) {
  void api.getBenchmark(r.id).then((full) => {
    const content = full.report_md || `# EvalScope Benchmark Report: ${full.id}\n`
    const blob = new Blob([content], { type: 'text/markdown;charset=utf-8' })
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    a.download = `bench-${full.id}.md`
    document.body.appendChild(a)
    a.click()
    document.body.removeChild(a)
    URL.revokeObjectURL(url)
  })
}

onMounted(() => {
  void fetchRuns(true)
})
</script>

<template>
  <AppShell crumb-section="性能压测" crumb-detail="EvalScope 离线并发工作台" @refresh="fetchRuns(false)">
    <!-- Page Header -->
    <div class="flex flex-wrap items-center justify-between gap-3">
      <div class="flex items-center gap-3">
        <span class="grid h-10 w-10 place-items-center rounded-xl border border-[#1565BF]/40 bg-[#1565BF]/16 text-[var(--accent-ink)]">
          <Gauge :size="20" />
        </span>
        <div>
          <h1 class="text-lg font-semibold tracking-tight text-[var(--fg)]">EvalScope 多路并发压测工作台</h1>
          <p class="text-xs text-[var(--muted)]">
            调度算力节点离线 EvalScope 容器执行多并发性能摸底、硬件采样与横向版本对比
          </p>
        </div>
      </div>

      <div class="flex flex-wrap items-center gap-2">
        <button
          v-if="compareIds.length >= 2"
          type="button"
          class="inline-flex h-9 items-center gap-1.5 rounded-lg border border-[#1565BF]/55 bg-[#1565BF]/18 px-3.5 text-xs font-medium text-[var(--accent-ink)] transition-colors hover:bg-[#1565BF]/28"
          :disabled="loadingCompare"
          @click="runCompare"
        >
          <GitCompare :size="14" />
          <span>对比已选 ({{ compareIds.length }})</span>
        </button>

        <button
          v-if="auth.canOperate"
          type="button"
          class="inline-flex h-9 items-center gap-1.5 rounded-lg bg-[#1565BF] px-3.5 text-xs font-medium text-white transition-colors hover:bg-[#0C5CAB]"
          @click="showLaunch = !showLaunch"
        >
          <Plus :size="15" />
          <span>{{ showLaunch ? '收起发起面板' : '发起压测' }}</span>
        </button>
      </div>
    </div>

    <!-- Launch Form -->
    <BenchLaunchPanel
      v-if="showLaunch && auth.canOperate"
      @started="onBenchmarkStarted"
      @cancel-form="showLaunch = false"
    />

    <!-- Compare View or Active/Detail Panel -->
    <BenchComparePanel
      v-if="compareResult"
      :runs="compareResult"
      @close="compareResult = null"
    />

    <template v-else-if="selectedDetail">
      <BenchMonitorPanel
        v-if="selectedDetail.status === 'running' || selectedDetail.status === 'pending'"
        :run="selectedDetail"
        @completed="onRunCompleted"
        @cancelled="onRunCompleted"
      />
      <BenchAnalysisPanel
        v-else
        :run="selectedDetail"
      />
    </template>

    <div
      v-else-if="loadingDetail"
      class="rounded-2xl border border-[var(--border)] bg-[var(--surface)] p-8 text-center text-xs text-[var(--muted)]"
    >
      正在加载压测详情...
    </div>

    <!-- History List -->
    <section class="grid gap-3 rounded-2xl border border-[var(--border)] bg-[var(--surface)] p-4">
      <div class="flex flex-wrap items-center justify-between gap-2">
        <div class="flex items-center gap-2">
          <h2 class="text-sm font-semibold text-[var(--fg)]">历史压测记录</h2>
          <span class="mono rounded-full bg-[var(--surface-3)] px-2 py-0.5 text-[11px] text-[var(--muted)]">
            {{ filteredRuns.length }}
          </span>
        </div>

        <div class="flex flex-wrap items-center gap-2">
          <div class="relative">
            <Search :size="13" class="pointer-events-none absolute top-1/2 left-2.5 -translate-y-1/2 text-[var(--muted)]" />
            <input
              v-model="searchQuery"
              type="text"
              placeholder="搜索服务/模型/备注..."
              class="h-8 w-44 rounded-lg border border-[var(--border)] bg-[var(--bg)] pr-2.5 pl-7 text-xs text-[var(--fg)] placeholder:text-[var(--muted)]"
            />
          </div>
          <select
            v-model="nodeFilter"
            class="h-8 rounded-lg border border-[var(--border)] bg-[var(--bg)] px-2 text-xs text-[var(--fg)]"
          >
            <option value="">全部节点</option>
            <option v-for="no in cluster.nodes" :key="no.node.id" :value="no.node.id">{{ no.node.id }}</option>
          </select>
          <select
            v-model="statusFilter"
            class="h-8 rounded-lg border border-[var(--border)] bg-[var(--bg)] px-2 text-xs text-[var(--fg)]"
          >
            <option value="">全部状态</option>
            <option value="running">运行中</option>
            <option value="succeeded">已完成</option>
            <option value="cancelled">已取消</option>
            <option value="failed">失败</option>
          </select>
        </div>
      </div>

      <div class="overflow-x-auto rounded-xl border border-[var(--border-soft)] bg-[var(--bg-elev)]">
        <table class="w-full text-left text-xs">
          <thead class="border-b border-[var(--border-soft)] text-[var(--muted)]">
            <tr>
              <th class="w-9 px-3 py-2.5 text-center font-medium">对比</th>
              <th class="px-3 py-2.5 font-medium">状态</th>
              <th class="px-3 py-2.5 font-medium">节点 / 实例</th>
              <th class="px-3 py-2.5 font-medium">模型 / 预设</th>
              <th class="px-3 py-2 text-right font-medium">峰值 Out Tok/s</th>
              <th class="px-3 py-2 text-right font-medium">TTFT Avg</th>
              <th class="px-3 py-2 font-medium">时间</th>
              <th class="px-3 py-2 text-right font-medium">操作</th>
            </tr>
          </thead>
          <tbody class="divide-y divide-[var(--border-soft)]">
            <tr v-if="loadingList && runs.length === 0">
              <td colspan="8" class="px-3 py-6 text-center text-[var(--muted)]">正在加载压测历史...</td>
            </tr>
            <tr v-else-if="filteredRuns.length === 0">
              <td colspan="8" class="px-3 py-8 text-center text-[var(--muted)]">
                暂无压测记录。点击右上角「发起压测」开始第一次 EvalScope 基准测试。
              </td>
            </tr>
            <tr
              v-for="r in filteredRuns"
              :key="r.id"
              class="cursor-pointer transition-colors"
              :class="selectedRunId === r.id ? 'bg-[#1565BF]/10' : 'hover:bg-[var(--surface-2)]'"
              @click="selectRun(r.id)"
            >
              <td class="px-3 py-2.5 text-center" @click.stop>
                <input
                  type="checkbox"
                  :checked="compareIds.includes(r.id)"
                  :disabled="r.status !== 'succeeded' && (r.cases?.length ?? 0) === 0"
                  aria-label="勾选对比"
                  class="h-3.5 w-3.5 accent-[#1565BF]"
                  @change="toggleCompareId(r.id)"
                />
              </td>
              <td class="px-3 py-2.5">
                <span class="rounded-full px-2 py-0.5 text-[11px] font-medium" :class="statusBadgeClass(r.status)">
                  {{ r.status }}
                </span>
              </td>
              <td class="px-3 py-2.5">
                <div class="mono font-medium text-[var(--fg)]">{{ r.app_id }}#{{ r.instance_id }}</div>
                <div class="mono text-[10.5px] text-[var(--muted)]">{{ r.node_id }} · 卡 {{ r.devices || '-' }}</div>
              </td>
              <td class="px-3 py-2.5">
                <div class="mono text-[var(--fg-2)]">{{ r.model_name }}</div>
                <div class="mono text-[10.5px] text-[var(--muted)]">{{ r.preset }} · {{ r.cases?.length || 0 }} 用例</div>
              </td>
              <td class="mono px-3 py-2.5 text-right text-emerald-300">{{ peakTokS(r) }}</td>
              <td class="mono px-3 py-2.5 text-right text-[var(--fg-2)]">{{ minAvgTTFT(r) }}</td>
              <td class="mono px-3 py-2.5 text-[11px] text-[var(--muted)]">
                {{ formatDateTime(r.started_at || r.created_at) }}
              </td>
              <td class="px-3 py-2.5 text-right" @click.stop>
                <button
                  type="button"
                  class="inline-flex h-7 items-center gap-1 rounded border border-[var(--border)] px-2 text-[11px] text-[var(--fg-2)] hover:bg-[var(--surface-3)] hover:text-[var(--fg)]"
                  title="导出 Markdown 报告"
                  @click="quickDownloadMd(r)"
                >
                  <Download :size="11" />
                  <span>.md</span>
                </button>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </section>
  </AppShell>
</template>
