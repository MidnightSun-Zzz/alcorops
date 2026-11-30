<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { Copy, Pause, Play, Square, Terminal } from 'lucide-vue-next'
import type { EChartsCoreOption } from 'echarts/core'
import * as api from '@/api/client'
import type {
  BenchCaseResult,
  BenchHardwareSample,
  BenchLogEvent,
  BenchRunDetail,
} from '@/api/types'
import { useAuthStore } from '@/stores/auth'
import { useToastStore } from '@/stores/toast'
import { copyText, formatClock, parseDeviceIndices } from '@/utils/format'
import { useThemeStore } from '@/stores/theme'
import BenchChart from './BenchChart.vue'
import ConfirmDialog from './ConfirmDialog.vue'

const props = defineProps<{
  run: BenchRunDetail
}>()

const emit = defineEmits<{
  completed: [runId: string]
  cancelled: [runId: string]
}>()

const auth = useAuthStore()
const toast = useToastStore()

const liveStatus = ref(props.run.status)
const currentCase = ref(props.run.current_case || '')
const caseIndex = ref(props.run.case_index || 0)
const totalCases = ref(props.run.total_cases || props.run.cases_spec?.length || 1)
const statusMsg = ref('')
const logs = ref<BenchLogEvent[]>([])
const hwSamples = ref<BenchHardwareSample[]>(props.run.hardware_samples ?? [])
const completedCases = ref<BenchCaseResult[]>(props.run.cases ?? [])
const sseConnected = ref(false)
const autoScroll = ref(true)
const logBoxRef = ref<HTMLElement | null>(null)

const cancelConfirmOpen = ref(false)
const cancelling = ref(false)

const elapsedSec = ref(0)
let elapsedTimer: number | null = null
let streamSub: api.StreamSubscription | null = null

function updateElapsed() {
  if (!props.run.started_at) {
    elapsedSec.value = 0
    return
  }
  const start = new Date(props.run.started_at).getTime()
  const end = props.run.finished_at ? new Date(props.run.finished_at).getTime() : Date.now()
  elapsedSec.value = Math.max(0, Math.floor((end - start) / 1000))
}

function formatDuration(secs: number): string {
  const m = Math.floor(secs / 60)
  const s = secs % 60
  return m > 0 ? `${m}m ${String(s).padStart(2, '0')}s` : `${s}s`
}

const progressPct = computed(() => {
  if (totalCases.value <= 0) return 10
  const doneCount = completedCases.value.length
  if (liveStatus.value === 'succeeded') return 100
  const activeFrac = caseIndex.value > doneCount ? 0.45 : 0
  return Math.min(96, Math.max(6, Math.round(((doneCount + activeFrac) / totalCases.value) * 100)))
})

const theme = useThemeStore()

const targetIndices = computed(() => parseDeviceIndices(props.run.devices))

const hardwareOption = computed<EChartsCoreOption>(() => {
  const samples = hwSamples.value.slice(-120)
  const times = samples.map((s) => formatClock(new Date(s.ts * 1000)))
  const targetSet = new Set(targetIndices.value)

  const avgMetric = (picker: (c: BenchHardwareSample['cards'][number]) => number) =>
    samples.map((s) => {
      const cards = targetSet.size > 0 ? s.cards.filter((c) => targetSet.has(c.index)) : s.cards
      if (cards.length === 0) return 0
      const sum = cards.reduce((acc, c) => acc + picker(c), 0)
      return Number((sum / cards.length).toFixed(1))
    })

  return {
    backgroundColor: 'transparent',
    tooltip: {
      trigger: 'axis',
      backgroundColor: theme.chart.tooltipBg,
      borderColor: theme.chart.tooltipBorder,
      textStyle: { color: theme.chart.tooltipText, fontSize: 12 },
    },
    legend: {
      top: 0,
      textStyle: { color: theme.chart.legend, fontSize: 11 },
    },
    grid: { top: 48, right: 52, bottom: 26, left: 46 },
    xAxis: {
      type: 'category',
      data: times,
      axisLine: { lineStyle: { color: theme.chart.axisLine } },
      axisLabel: { color: theme.chart.axisLabel, fontSize: 10 },
    },
    yAxis: [
      {
        type: 'value',
        name: '%',
        min: 0,
        max: 100,
        axisLabel: { color: theme.chart.axisLabel, fontSize: 10 },
        splitLine: { lineStyle: { color: theme.chart.splitLine } },
      },
      {
        type: 'value',
        name: 'W',
        axisLabel: { color: theme.chart.axisLabel, fontSize: 10 },
        splitLine: { show: false },
      },
    ],
    series: [
      {
        name: '算力利用率 (%)',
        type: 'line',
        smooth: true,
        showSymbol: false,
        data: avgMetric((c) => c.util_pct),
        lineStyle: { color: '#9D7AE8', width: 2 },
        itemStyle: { color: '#9D7AE8' },
      },
      {
        name: '显存占用 (%)',
        type: 'line',
        smooth: true,
        showSymbol: false,
        data: avgMetric((c) => c.vram_pct),
        lineStyle: { color: '#10B981', width: 2 },
        itemStyle: { color: '#10B981' },
      },
      {
        name: '平均功耗 (W)',
        type: 'line',
        yAxisIndex: 1,
        smooth: true,
        showSymbol: false,
        data: avgMetric((c) => c.power_w),
        lineStyle: { color: '#F59E0B', width: 1.8, type: 'dashed' },
        itemStyle: { color: '#F59E0B' },
      },
    ],
  }
})

function connectStream() {
  streamSub?.close()
  logs.value = []
  hwSamples.value = [...(props.run.hardware_samples ?? [])]
  completedCases.value = [...(props.run.cases ?? [])]
  liveStatus.value = props.run.status
  currentCase.value = props.run.current_case || ''
  caseIndex.value = props.run.case_index || 0
  totalCases.value = props.run.total_cases || props.run.cases_spec?.length || 1

  if (!auth.token) return
  streamSub = api.subscribeBenchmarkStream(props.run.id, {
    onOpen: () => {
      sseConnected.value = true
    },
    onStatus: (evt) => {
      liveStatus.value = evt.status
      if (evt.current_case) currentCase.value = evt.current_case
      if (evt.case_index) caseIndex.value = evt.case_index
      if (evt.total_cases) totalCases.value = evt.total_cases
      if (evt.message) statusMsg.value = evt.message
    },
    onLog: (evt) => {
      if (logs.value.length >= 1500) {
        logs.value.shift()
      }
      logs.value.push(evt)
      if (autoScroll.value) {
        void nextTick(() => {
          if (logBoxRef.value) {
            logBoxRef.value.scrollTop = logBoxRef.value.scrollHeight
          }
        })
      }
    },
    onHardware: (evt) => {
      if (hwSamples.value.length >= 400) {
        hwSamples.value.shift()
      }
      hwSamples.value.push(evt.sample)
    },
    onCaseDone: (evt) => {
      const idx = completedCases.value.findIndex((c) => c.case_name === evt.case.case_name)
      if (idx >= 0) {
        completedCases.value[idx] = evt.case
      } else {
        completedCases.value.push(evt.case)
      }
    },
    onDone: (evt) => {
      liveStatus.value = evt.status
      if (evt.cases) completedCases.value = evt.cases
      if (evt.hardware_samples && evt.hardware_samples.length > 0) {
        hwSamples.value = evt.hardware_samples
      }
      sseConnected.value = false
      emit('completed', props.run.id)
    },
    onError: () => {
      sseConnected.value = false
    },
  })
}

async function handleCopyLogs() {
  const text = logs.value.map((l) => `[${l.stream}] ${l.line}`).join('\n')
  const ok = await copyText(text)
  if (ok) toast.push('success', '已复制实时日志', `共 ${logs.value.length} 行`)
}

async function confirmCancel() {
  cancelling.value = true
  try {
    await api.cancelBenchmark(props.run.id)
    toast.push('info', '已下发取消指令', '正在优雅停止并清理压测容器...')
    cancelConfirmOpen.value = false
    emit('cancelled', props.run.id)
  } catch (err) {
    toast.push('error', '取消压测失败', err instanceof Error ? err.message : String(err))
  } finally {
    cancelling.value = false
  }
}

onMounted(() => {
  updateElapsed()
  elapsedTimer = window.setInterval(updateElapsed, 1000)
  connectStream()
})

watch(
  () => props.run.id,
  () => {
    updateElapsed()
    connectStream()
  },
)

onBeforeUnmount(() => {
  if (elapsedTimer !== null) window.clearInterval(elapsedTimer)
  streamSub?.close()
})
</script>

<template>
  <section class="grid min-w-0 grid-cols-1 gap-4 rounded-2xl border border-[var(--border)] bg-[var(--surface)] p-5">
    <!-- Top Progress Header -->
    <div class="flex flex-wrap items-center justify-between gap-3 border-b border-[var(--border-soft)] pb-4">
      <div class="grid gap-1">
        <div class="flex flex-wrap items-center gap-2">
          <span class="inline-flex items-center gap-1.5 rounded-full bg-amber-500/18 px-2.5 py-0.5 text-xs font-medium text-amber-300">
            <span class="h-1.5 w-1.5 rounded-full bg-amber-400 dot-pulse" />
            压测进行中
          </span>
          <span class="mono text-sm font-semibold text-[var(--fg)]">
            {{ run.app_id }}#{{ run.instance_id }}
          </span>
          <span class="mono text-xs text-[var(--muted)]">
            {{ run.model_name }} · {{ run.preset }} · 卡 {{ run.devices || 'all' }}
          </span>
        </div>
        <p class="mono text-xs text-[var(--muted)]">
          Run: {{ run.id }} · 已耗时 {{ formatDuration(elapsedSec) }}
          <template v-if="currentCase"> · 当前用例: <span class="text-[var(--fg-2)]">{{ currentCase }}</span> ({{ caseIndex }}/{{ totalCases }})</template>
          <template v-if="statusMsg"> · {{ statusMsg }}</template>
        </p>
      </div>

      <div class="flex items-center gap-2">
        <span class="mono rounded-full border border-[var(--border-soft)] bg-[var(--bg-elev)] px-2.5 py-1 text-[11px] text-[var(--muted)]">
          {{ sseConnected ? 'SSE 实时连接' : '重连/同步中' }}
        </span>
        <button
          v-if="auth.canOperate"
          type="button"
          class="inline-flex h-8 items-center gap-1.5 rounded-lg border border-red-500/40 bg-red-500/12 px-3 text-xs font-medium text-red-300 transition-colors hover:bg-red-500/22"
          @click="cancelConfirmOpen = true"
        >
          <Square :size="12" />
          <span>取消压测</span>
        </button>
      </div>
    </div>

    <!-- Progress bar -->
    <div class="grid gap-1.5">
      <div class="flex justify-between text-[11px] text-[var(--muted)]">
        <span>总体进度</span>
        <span class="mono">{{ completedCases.length }} / {{ totalCases }} 用例完成 ({{ progressPct }}%)</span>
      </div>
      <div class="alcor-bar h-2">
        <div class="alcor-bar-fill bg-[var(--meter)]" :style="{ width: `${progressPct}%` }" />
      </div>
    </div>

    <!-- Live Hardware Curve + Logs -->
    <div class="grid min-w-0 gap-4 lg:grid-cols-[minmax(0,1fr)_minmax(0,1fr)]">
      <div class="min-w-0 rounded-xl border border-[var(--border-soft)] bg-[var(--bg-elev)] p-3.5">
        <div class="mb-2 flex items-center justify-between">
          <h3 class="text-xs font-semibold text-[var(--fg-2)]">
            目标卡实时硬件负载 ({{ targetIndices.length > 0 ? `卡 ${targetIndices.join(',')}` : '全卡' }})
          </h3>
          <span class="mono text-[11px] text-[var(--muted)]">{{ hwSamples.length }} 采样点</span>
        </div>
        <BenchChart :option="hardwareOption" height="250px" />
      </div>

      <div class="flex min-w-0 flex-col rounded-xl border border-[var(--border-soft)] bg-[var(--bg-elev)] p-3.5">
        <div class="mb-2 flex items-center justify-between gap-2">
          <div class="flex items-center gap-1.5 text-xs font-semibold text-[var(--fg-2)]">
            <Terminal :size="13" />
            <span>EvalScope 实时输出</span>
            <span class="mono text-[11px] font-normal text-[var(--muted)]">({{ logs.length }} 行)</span>
          </div>
          <div class="flex items-center gap-1.5">
            <button
              type="button"
              class="inline-flex h-6 items-center gap-1 rounded border border-[var(--border)] px-2 text-[11px] text-[var(--fg-2)] hover:bg-[var(--surface-2)]"
              @click="autoScroll = !autoScroll"
            >
              <component :is="autoScroll ? Pause : Play" :size="10" />
              {{ autoScroll ? '自动滚动' : '已暂停滚动' }}
            </button>
            <button
              type="button"
              class="inline-flex h-6 items-center gap-1 rounded border border-[var(--border)] px-2 text-[11px] text-[var(--fg-2)] hover:bg-[var(--surface-2)]"
              @click="handleCopyLogs"
            >
              <Copy :size="10" /> 复制
            </button>
          </div>
        </div>
        <div
          ref="logBoxRef"
          class="mono h-[250px] overflow-y-auto rounded-lg border border-[var(--border-soft)] bg-[var(--code)] p-2.5 text-[11.5px] leading-relaxed"
        >
          <p v-if="logs.length === 0" class="text-[var(--muted)]">等待容器启动与 EvalScope 日志输出...</p>
          <div
            v-for="(item, idx) in logs"
            :key="idx"
            class="whitespace-pre-wrap break-all"
            :class="item.stream === 'stderr' ? 'text-amber-300' : item.stream === 'system' ? 'text-[var(--accent-ink)]' : 'text-[var(--fg-2)]'"
          >
            {{ item.line }}
          </div>
        </div>
      </div>
    </div>

    <!-- Completed Cases Preview -->
    <div v-if="completedCases.length > 0" class="min-w-0 overflow-x-auto rounded-xl border border-[var(--border-soft)] bg-[var(--bg-elev)]">
      <table class="w-full text-left text-xs">
        <thead class="border-b border-[var(--border-soft)] text-[var(--muted)]">
          <tr>
            <th class="px-3 py-2 font-medium">已完成用例</th>
            <th class="px-3 py-2 text-right font-medium">并发</th>
            <th class="px-3 py-2 text-right font-medium">成功/总数</th>
            <th class="px-3 py-2 text-right font-medium">Out Tok/s</th>
            <th class="px-3 py-2 text-right font-medium">QPS</th>
            <th class="px-3 py-2 text-right font-medium">TTFT Avg</th>
            <th class="px-3 py-2 text-right font-medium">TPOT Avg</th>
          </tr>
        </thead>
        <tbody class="mono divide-y divide-[var(--border-soft)] text-[var(--fg-2)]">
          <tr v-for="c in completedCases" :key="c.case_name">
            <td class="px-3 py-2 text-[var(--fg)]">{{ c.case_name }}</td>
            <td class="px-3 py-2 text-right">{{ c.parallel }}</td>
            <td class="px-3 py-2 text-right">{{ c.success }}/{{ c.num_requests }}</td>
            <td class="px-3 py-2 text-right text-emerald-300">{{ c.out_tok_s.toFixed(2) }}</td>
            <td class="px-3 py-2 text-right">{{ c.qps.toFixed(3) }}</td>
            <td class="px-3 py-2 text-right">{{ c.ttft_avg_s.toFixed(3) }}s</td>
            <td class="px-3 py-2 text-right">{{ c.tpot_avg_s.toFixed(4) }}s</td>
          </tr>
        </tbody>
      </table>
    </div>

    <ConfirmDialog
      :open="cancelConfirmOpen"
      title="确认取消压测任务"
      :message="`将向节点 ${run.node_id} 发送停止信号并强制清理运行中的 EvalScope 容器（${run.id}）。已完成的用例结果仍会保存。`"
      confirm-text="确认取消"
      danger
      :busy="cancelling"
      @cancel="cancelConfirmOpen = false"
      @confirm="confirmCancel"
    />
  </section>
</template>
