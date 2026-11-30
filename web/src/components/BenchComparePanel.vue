<script setup lang="ts">
import { computed } from 'vue'
import { ArrowLeft, Trophy } from 'lucide-vue-next'
import type { EChartsCoreOption } from 'echarts/core'
import type { BenchRunDetail } from '@/api/types'
import { useThemeStore } from '@/stores/theme'
import BenchChart from './BenchChart.vue'

const props = defineProps<{
  runs: BenchRunDetail[]
}>()

const emit = defineEmits<{
  close: []
}>()

const PALETTE = ['#9D7AE8', '#10B981', '#F59E0B', '#EC4899', '#4A9BEF']

function runLabel(r: BenchRunDetail): string {
  const shortId = r.id.slice(-4)
  return `${r.app_id}#${r.instance_id} (${r.app_version || r.preset} · ${shortId})`
}

interface CaseBucket {
  key: string
  parallel: number
  inTokens: number
  outTokens: number
  label: string
}

function caseBucketKey(c: BenchRunDetail['cases'][number]): string {
  return `${c.parallel}:${c.in_tokens}:${c.out_tokens}`
}

const buckets = computed<CaseBucket[]>(() => {
  const byKey = new Map<string, { parallel: number; inTokens: number; outTokens: number }>()
  const shapes = new Set<string>()
  for (const r of props.runs) {
    for (const c of r.cases ?? []) {
      const key = caseBucketKey(c)
      shapes.add(`${c.in_tokens}/${c.out_tokens}`)
      if (!byKey.has(key)) {
        byKey.set(key, {
          parallel: c.parallel,
          inTokens: c.in_tokens,
          outTokens: c.out_tokens,
        })
      }
    }
  }
  const hasMultipleShapes = shapes.size > 1
  return Array.from(byKey.entries())
    .sort(([, a], [, b]) => {
      if (a.parallel !== b.parallel) return a.parallel - b.parallel
      if (a.inTokens !== b.inTokens) return a.inTokens - b.inTokens
      return a.outTokens - b.outTokens
    })
    .map(([key, item]) => ({
      key,
      ...item,
      label: hasMultipleShapes ? `P=${item.parallel} (${item.inTokens}/${item.outTokens})` : `P=${item.parallel}`,
    }))
})

const theme = useThemeStore()

function buildSeriesOption(
  yName: string,
  metricPicker: (c: BenchRunDetail['cases'][number]) => number,
): EChartsCoreOption {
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
      type: 'scroll',
      textStyle: { color: theme.chart.legend, fontSize: 11 },
    },
    grid: { top: 52, right: 20, bottom: 26, left: 52 },
    xAxis: {
      type: 'category',
      data: buckets.value.map((b) => b.label),
      axisLine: { lineStyle: { color: theme.chart.axisLine } },
      axisLabel: {
        color: theme.chart.axisLabel,
        fontSize: 11,
        interval: buckets.value.length <= 8 ? 0 : 'auto',
      },
    },
    yAxis: {
      type: 'value',
      name: yName,
      axisLabel: { color: theme.chart.axisLabel, fontSize: 10 },
      splitLine: { lineStyle: { color: theme.chart.splitLine } },
    },
    series: props.runs.map((r, idx) => ({
      name: runLabel(r),
      type: 'line',
      smooth: true,
      connectNulls: true,
      data: buckets.value.map((b) => {
        const matched = (r.cases ?? []).filter((c) => caseBucketKey(c) === b.key)
        if (matched.length === 0) return null
        const avg = matched.reduce((s, c) => s + metricPicker(c), 0) / matched.length
        return Number(avg.toFixed(3))
      }),
      lineStyle: { color: PALETTE[idx % PALETTE.length], width: 2.3 },
      itemStyle: { color: PALETTE[idx % PALETTE.length] },
    })),
  }
}

const throughputCompareOption = computed(() =>
  buildSeriesOption('Out Tok/s', (c) => c.out_tok_s),
)
const ttftCompareOption = computed(() =>
  buildSeriesOption('TTFT Avg (s)', (c) => c.ttft_avg_s),
)
const tpotCompareOption = computed(() =>
  buildSeriesOption('TPOT Avg (ms)', (c) => c.tpot_avg_s * 1000),
)

const hardwareCompareOption = computed<EChartsCoreOption>(() => ({
  backgroundColor: 'transparent',
  tooltip: {
    trigger: 'axis',
    backgroundColor: theme.chart.tooltipBg,
    borderColor: theme.chart.tooltipBorder,
    textStyle: { color: theme.chart.tooltipText, fontSize: 12 },
  },
  legend: { top: 0, textStyle: { color: theme.chart.legend, fontSize: 11 } },
  grid: { top: 48, right: 44, bottom: 34, left: 48 },
  xAxis: {
    type: 'category',
    data: props.runs.map((r) => runLabel(r)),
    axisLine: { lineStyle: { color: theme.chart.axisLine } },
    axisLabel: { color: theme.chart.axisLabel, fontSize: 10, interval: 0, width: 160, overflow: 'truncate' },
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
      name: '峰值利用率 (%)',
      type: 'bar',
      barMaxWidth: 24,
      data: props.runs.map((r) => r.hardware_summary?.peak_util_pct ?? 0),
      itemStyle: { color: '#9D7AE8' },
    },
    {
      name: '峰值显存 (%)',
      type: 'bar',
      barMaxWidth: 24,
      data: props.runs.map((r) => r.hardware_summary?.peak_vram_pct ?? 0),
      itemStyle: { color: '#10B981' },
    },
    {
      name: '峰值功耗 (W)',
      type: 'bar',
      yAxisIndex: 1,
      barMaxWidth: 24,
      data: props.runs.map((r) => r.hardware_summary?.peak_power_w ?? 0),
      itemStyle: { color: '#F59E0B' },
    },
  ],
}))

function bestOutTokForBucket(bucketKey: string): number {
  let best = -1
  for (const r of props.runs) {
    for (const c of r.cases ?? []) {
      if (caseBucketKey(c) === bucketKey && c.out_tok_s > best) best = c.out_tok_s
    }
  }
  return best
}

function bestTTFTForBucket(bucketKey: string): number {
  let best = Number.POSITIVE_INFINITY
  for (const r of props.runs) {
    for (const c of r.cases ?? []) {
      if (caseBucketKey(c) === bucketKey && c.ttft_avg_s > 0 && c.ttft_avg_s < best) best = c.ttft_avg_s
    }
  }
  return best
}
</script>

<template>
  <section class="grid min-w-0 grid-cols-1 gap-4 rounded-2xl border border-[var(--border)] bg-[var(--surface)] p-5">
    <div class="flex flex-wrap items-center justify-between gap-3 border-b border-[var(--border-soft)] pb-4">
      <div class="flex items-center gap-2.5">
        <span class="grid h-8 w-8 place-items-center rounded-lg bg-[#7042B3]/18 text-[var(--accent-ink)]">
          <Trophy :size="16" />
        </span>
        <div>
          <h2 class="text-[15px] font-semibold text-[var(--fg)]">多任务横向对比 ({{ runs.length }} 组)</h2>
          <p class="text-xs text-[var(--muted)]">按并发档位与输入/输出长度对齐对比输出吞吐、首字延迟、TPOT 与硬件峰值开销</p>
        </div>
      </div>

      <button
        type="button"
        class="inline-flex h-8 items-center gap-1.5 rounded-lg border border-[var(--border)] px-3 text-xs font-medium text-[var(--fg-2)] hover:bg-[var(--surface-2)] hover:text-[var(--fg)]"
        @click="emit('close')"
      >
        <ArrowLeft :size="13" />
        <span>返回单任务详情</span>
      </button>
    </div>

    <!-- Run Metadata Cards -->
    <div class="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
      <div
        v-for="(r, idx) in runs"
        :key="r.id"
        class="rounded-xl border border-[var(--border-soft)] bg-[var(--bg-elev)] p-3.5"
      >
        <div class="flex items-center gap-2">
          <span class="h-2.5 w-2.5 rounded-full" :style="{ backgroundColor: PALETTE[idx % PALETTE.length] }" />
          <span class="mono text-xs font-semibold text-[var(--fg)]">{{ r.app_id }}#{{ r.instance_id }}</span>
          <span class="mono ml-auto text-[11px] text-[var(--muted)]">{{ r.node_id }}</span>
        </div>
        <p class="mono mt-1.5 text-[11px] text-[var(--fg-2)]">模型: {{ r.model_name }}</p>
        <p class="mono mt-0.5 text-[11px] text-[var(--muted)]">
          版本: {{ r.app_version || '-' }} · 卡: {{ r.devices || '-' }} (TP={{ r.tp_size }}) · {{ r.preset }}
        </p>
      </div>
    </div>

    <!-- Comparison Charts -->
    <div class="grid min-w-0 gap-4 lg:grid-cols-[minmax(0,1fr)_minmax(0,1fr)]">
      <div class="min-w-0 rounded-xl border border-[var(--border-soft)] bg-[var(--bg-elev)] p-3.5">
        <h3 class="mb-2 text-xs font-semibold text-[var(--fg-2)]">输出吞吐对比 (Out Tok/s vs 并发)</h3>
        <BenchChart :option="throughputCompareOption" height="250px" />
      </div>
      <div class="min-w-0 rounded-xl border border-[var(--border-soft)] bg-[var(--bg-elev)] p-3.5">
        <h3 class="mb-2 text-xs font-semibold text-[var(--fg-2)]">首字延迟对比 (TTFT Avg vs 并发)</h3>
        <BenchChart :option="ttftCompareOption" height="250px" />
      </div>
      <div class="min-w-0 rounded-xl border border-[var(--border-soft)] bg-[var(--bg-elev)] p-3.5">
        <h3 class="mb-2 text-xs font-semibold text-[var(--fg-2)]">单 Token 延迟对比 (TPOT ms vs 并发)</h3>
        <BenchChart :option="tpotCompareOption" height="250px" />
      </div>
      <div class="min-w-0 rounded-xl border border-[var(--border-soft)] bg-[var(--bg-elev)] p-3.5">
        <h3 class="mb-2 text-xs font-semibold text-[var(--fg-2)]">硬件资源峰值对比</h3>
        <BenchChart :option="hardwareCompareOption" height="250px" />
      </div>
    </div>

    <!-- Concurrency Matrix Table -->
    <div class="min-w-0 overflow-x-auto rounded-xl border border-[var(--border-soft)] bg-[var(--bg-elev)]">
      <table class="w-full text-left text-xs">
        <thead class="border-b border-[var(--border-soft)] text-[var(--muted)]">
          <tr>
            <th class="px-3 py-2 font-medium">并发</th>
            <th class="px-3 py-2 font-medium">任务 / 实例</th>
            <th class="px-3 py-2 text-right font-medium">In/Out</th>
            <th class="px-3 py-2 text-right font-medium">Out Tok/s</th>
            <th class="px-3 py-2 text-right font-medium">QPS</th>
            <th class="px-3 py-2 text-right font-medium">TTFT Avg</th>
            <th class="px-3 py-2 text-right font-medium">TTFT P95</th>
            <th class="px-3 py-2 text-right font-medium">TPOT Avg</th>
          </tr>
        </thead>
        <tbody class="mono divide-y divide-[var(--border-soft)] text-[var(--fg-2)]">
          <template v-for="b in buckets" :key="b.key">
            <template v-for="r in runs" :key="`${b.key}-${r.id}`">
              <tr
                v-for="c in (r.cases ?? []).filter((x) => caseBucketKey(x) === b.key)"
                :key="`${r.id}-${c.case_name}`"
              >
                <td class="px-3 py-2 text-[var(--fg)]">P={{ b.parallel }}</td>
                <td class="px-3 py-2 text-[var(--fg)]">{{ runLabel(r) }}</td>
                <td class="px-3 py-2 text-right">{{ c.in_tokens }}/{{ c.out_tokens }}</td>
                <td
                  class="px-3 py-2 text-right"
                  :class="c.out_tok_s > 0 && c.out_tok_s === bestOutTokForBucket(b.key) ? 'font-semibold text-emerald-300' : ''"
                >
                  {{ c.out_tok_s.toFixed(2) }}
                </td>
                <td class="px-3 py-2 text-right">{{ c.qps.toFixed(3) }}</td>
                <td
                  class="px-3 py-2 text-right"
                  :class="c.ttft_avg_s > 0 && c.ttft_avg_s === bestTTFTForBucket(b.key) ? 'font-semibold text-emerald-300' : ''"
                >
                  {{ c.ttft_avg_s.toFixed(3) }}s
                </td>
                <td class="px-3 py-2 text-right">{{ c.ttft_p95_s.toFixed(3) }}s</td>
                <td class="px-3 py-2 text-right">{{ (c.tpot_avg_s * 1000).toFixed(2) }}ms</td>
              </tr>
            </template>
          </template>
        </tbody>
      </table>
    </div>
  </section>
</template>
