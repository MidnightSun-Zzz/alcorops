<script setup lang="ts">
import { computed, ref } from 'vue'
import { CheckCircle2, Copy, Download, FileText, XCircle } from 'lucide-vue-next'
import type { EChartsCoreOption } from 'echarts/core'
import type { BenchHardwareSample, BenchRunDetail } from '@/api/types'
import { useToastStore } from '@/stores/toast'
import { copyText, formatClock, formatDateTime, mibToGiB, parseDeviceIndices } from '@/utils/format'
import { useThemeStore } from '@/stores/theme'
import BenchChart from './BenchChart.vue'

const props = defineProps<{
  run: BenchRunDetail
}>()

const toast = useToastStore()
const theme = useThemeStore()
const showRawMarkdown = ref(false)

const cases = computed(() => props.run.cases ?? [])
const peakOutTokS = computed(() =>
  cases.value.reduce((mx, c) => Math.max(mx, c.out_tok_s || 0), 0),
)
const avgTTFT = computed(() => {
  if (cases.value.length === 0) return 0
  return cases.value.reduce((s, c) => s + (c.ttft_avg_s || 0), 0) / cases.value.length
})
const maxTTFTP95 = computed(() =>
  cases.value.reduce((mx, c) => Math.max(mx, c.ttft_p95_s || 0), 0),
)
const avgTPOT = computed(() => {
  if (cases.value.length === 0) return 0
  return cases.value.reduce((s, c) => s + (c.tpot_avg_s || 0), 0) / cases.value.length
})
const overallSuccessRate = computed(() => {
  const totalReq = cases.value.reduce((s, c) => s + (c.success + c.failed || c.num_requests), 0)
  const okReq = cases.value.reduce((s, c) => s + c.success, 0)
  if (totalReq <= 0) return 0
  return (okReq * 100) / totalReq
})

const caseLabels = computed(() =>
  cases.value.map((c) => `P=${c.parallel} (${c.in_tokens}/${c.out_tokens})`),
)

const throughputOption = computed<EChartsCoreOption>(() => ({
  backgroundColor: 'transparent',
  tooltip: {
    trigger: 'axis',
    backgroundColor: theme.chart.tooltipBg,
    borderColor: theme.chart.tooltipBorder,
    textStyle: { color: theme.chart.tooltipText, fontSize: 12 },
  },
  legend: { top: 0, textStyle: { color: theme.chart.legend, fontSize: 11 } },
  grid: { top: 48, right: 54, bottom: 28, left: 54 },
  xAxis: {
    type: 'category',
    data: caseLabels.value,
    axisLine: { lineStyle: { color: theme.chart.axisLine } },
    axisLabel: { color: theme.chart.axisLabel, fontSize: 11 },
  },
  yAxis: [
    {
      type: 'value',
      name: 'tok/s',
      axisLabel: { color: theme.chart.axisLabel, fontSize: 10 },
      splitLine: { lineStyle: { color: theme.chart.splitLine } },
    },
    {
      type: 'value',
      name: 'req/s',
      axisLabel: { color: theme.chart.axisLabel, fontSize: 10 },
      splitLine: { show: false },
    },
  ],
  series: [
    {
      name: 'Output Tok/s',
      type: 'line',
      smooth: true,
      data: cases.value.map((c) => c.out_tok_s),
      lineStyle: { color: '#9D7AE8', width: 2.5 },
      itemStyle: { color: '#9D7AE8' },
    },
    {
      name: 'Total Tok/s',
      type: 'line',
      smooth: true,
      data: cases.value.map((c) => c.total_tok_s),
      lineStyle: { color: '#10B981', width: 2, type: 'dashed' },
      itemStyle: { color: '#10B981' },
    },
    {
      name: 'QPS (req/s)',
      type: 'bar',
      yAxisIndex: 1,
      barMaxWidth: 26,
      data: cases.value.map((c) => c.qps),
      itemStyle: { color: 'rgba(245, 158, 11, 0.55)', borderRadius: [4, 4, 0, 0] },
    },
  ],
}))

const latencyOption = computed<EChartsCoreOption>(() => ({
  backgroundColor: 'transparent',
  tooltip: {
    trigger: 'axis',
    backgroundColor: theme.chart.tooltipBg,
    borderColor: theme.chart.tooltipBorder,
    textStyle: { color: theme.chart.tooltipText, fontSize: 12 },
  },
  legend: { top: 0, textStyle: { color: theme.chart.legend, fontSize: 11 } },
  grid: { top: 48, right: 54, bottom: 28, left: 54 },
  xAxis: {
    type: 'category',
    data: caseLabels.value,
    axisLine: { lineStyle: { color: theme.chart.axisLine } },
    axisLabel: { color: theme.chart.axisLabel, fontSize: 11 },
  },
  yAxis: [
    {
      type: 'value',
      name: 'TTFT (s)',
      axisLabel: { color: theme.chart.axisLabel, fontSize: 10 },
      splitLine: { lineStyle: { color: theme.chart.splitLine } },
    },
    {
      type: 'value',
      name: 'TPOT (ms)',
      axisLabel: { color: theme.chart.axisLabel, fontSize: 10 },
      splitLine: { show: false },
    },
  ],
  series: [
    {
      name: 'TTFT Avg (s)',
      type: 'line',
      smooth: true,
      data: cases.value.map((c) => c.ttft_avg_s),
      lineStyle: { color: '#9D7AE8', width: 2.2 },
      itemStyle: { color: '#9D7AE8' },
    },
    {
      name: 'TTFT P95 (s)',
      type: 'line',
      smooth: true,
      data: cases.value.map((c) => c.ttft_p95_s),
      lineStyle: { color: '#EF4444', width: 2, type: 'dashed' },
      itemStyle: { color: '#EF4444' },
    },
    {
      name: 'TPOT Avg (ms)',
      type: 'line',
      yAxisIndex: 1,
      smooth: true,
      data: cases.value.map((c) => Number((c.tpot_avg_s * 1000).toFixed(2))),
      lineStyle: { color: '#10B981', width: 2.2 },
      itemStyle: { color: '#10B981' },
    },
  ],
}))

const hardwareHistoryOption = computed<EChartsCoreOption>(() => {
  const samples = props.run.hardware_samples ?? []
  const targetSet = new Set(parseDeviceIndices(props.run.devices))
  const times = samples.map((s) => formatClock(new Date(s.ts * 1000)))
  const avgMetric = (picker: (c: BenchHardwareSample['cards'][number]) => number) =>
    samples.map((s) => {
      const cards = targetSet.size > 0 ? s.cards.filter((c) => targetSet.has(c.index)) : s.cards
      if (cards.length === 0) return 0
      return Number((cards.reduce((acc, c) => acc + picker(c), 0) / cards.length).toFixed(1))
    })

  return {
    backgroundColor: 'transparent',
    tooltip: {
      trigger: 'axis',
      backgroundColor: theme.chart.tooltipBg,
      borderColor: theme.chart.tooltipBorder,
      textStyle: { color: theme.chart.tooltipText, fontSize: 12 },
    },
    legend: { top: 0, textStyle: { color: theme.chart.legend, fontSize: 11 } },
    grid: { top: 48, right: 54, bottom: 26, left: 48 },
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
        name: '功耗 (W)',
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

function escHtml(raw: string): string {
  return raw
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;')
}

function renderInlineMd(line: string): string {
  return escHtml(line).replace(/`([^`]+)`/g, '<code class="mono rounded bg-[var(--surface-3)] px-1.5 py-0.5 text-[11px] text-[var(--accent-ink)]">$1</code>')
}

const renderedReportHtml = computed(() => {
  const md = props.run.report_md || ''
  if (!md.trim()) return '<p class="text-[var(--muted)]">暂无报告内容</p>'
  const lines = md.split('\n')
  const html: string[] = []
  let i = 0
  while (i < lines.length) {
    const line = lines[i].trimEnd()
    if (!line.trim()) {
      i++
      continue
    }
    if (line.startsWith('# ')) {
      html.push(`<h3 class="text-base font-semibold text-[var(--fg)] mt-2 mb-2">${renderInlineMd(line.slice(2))}</h3>`)
      i++
    } else if (line.startsWith('## ')) {
      html.push(`<h4 class="text-sm font-semibold text-[var(--fg)] mt-4 mb-2">${renderInlineMd(line.slice(3))}</h4>`)
      i++
    } else if (line.startsWith('- ')) {
      html.push('<ul class="list-disc pl-5 space-y-1 text-xs text-[var(--fg-2)]">')
      while (i < lines.length && lines[i].trim().startsWith('- ')) {
        html.push(`<li>${renderInlineMd(lines[i].trim().slice(2))}</li>`)
        i++
      }
      html.push('</ul>')
    } else if (line.startsWith('|')) {
      const tableRows: string[] = []
      while (i < lines.length && lines[i].trim().startsWith('|')) {
        tableRows.push(lines[i].trim())
        i++
      }
      if (tableRows.length >= 2) {
        const splitRow = (r: string) => r.replace(/^\|/, '').replace(/\|$/, '').split('|').map((c) => c.trim())
        const headers = splitRow(tableRows[0])
        const bodyRows = tableRows.slice(2)
        html.push('<div class="overflow-x-auto my-3 rounded-lg border border-[var(--border-soft)]"><table class="w-full text-left text-xs">')
        html.push('<thead class="border-b border-[var(--border-soft)] bg-[var(--surface-2)] text-[var(--muted)]"><tr>')
        for (const h of headers) {
          html.push(`<th class="px-2.5 py-1.5 font-medium whitespace-nowrap">${renderInlineMd(h)}</th>`)
        }
        html.push('</tr></thead><tbody class="mono divide-y divide-[var(--border-soft)] text-[var(--fg-2)]">')
        for (const br of bodyRows) {
          const cols = splitRow(br)
          html.push('<tr>')
          for (const col of cols) {
            html.push(`<td class="px-2.5 py-1.5 whitespace-nowrap">${renderInlineMd(col)}</td>`)
          }
          html.push('</tr>')
        }
        html.push('</tbody></table></div>')
      }
    } else {
      html.push(`<p class="text-xs text-[var(--fg-2)] my-1">${renderInlineMd(line)}</p>`)
      i++
    }
  }
  return html.join('\n')
})

async function copyReport() {
  const ok = await copyText(props.run.report_md || '')
  if (ok) toast.push('success', '已复制 Markdown 报告')
}

function downloadReport() {
  const content = props.run.report_md || `# EvalScope Benchmark Report: ${props.run.id}\n`
  const blob = new Blob([content], { type: 'text/markdown;charset=utf-8' })
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = `bench-${props.run.id}.md`
  document.body.appendChild(a)
  a.click()
  document.body.removeChild(a)
  URL.revokeObjectURL(url)
}
</script>

<template>
  <section class="grid min-w-0 grid-cols-1 gap-4 rounded-2xl border border-[var(--border)] bg-[var(--surface)] p-5">
    <!-- Header -->
    <div class="flex flex-wrap items-start justify-between gap-3 border-b border-[var(--border-soft)] pb-4">
      <div class="grid gap-1">
        <div class="flex flex-wrap items-center gap-2">
          <span
            class="inline-flex items-center gap-1 rounded-full px-2.5 py-0.5 text-xs font-medium"
            :class="
              run.status === 'succeeded'
                ? 'bg-emerald-500/15 text-emerald-300'
                : run.status === 'cancelled'
                  ? 'bg-amber-500/15 text-amber-300'
                  : 'bg-red-500/15 text-red-300'
            "
          >
            <component :is="run.status === 'succeeded' ? CheckCircle2 : XCircle" :size="12" />
            {{ run.status === 'succeeded' ? '压测完成' : run.status === 'cancelled' ? '已取消' : '压测失败' }}
          </span>
          <h2 class="mono text-[15px] font-semibold text-[var(--fg)]">
            {{ run.app_id }}#{{ run.instance_id }}
          </h2>
          <span class="mono rounded bg-[var(--surface-3)] px-2 py-0.5 text-[11px] text-[var(--fg-2)]">
            {{ run.model_name }}
          </span>
          <span class="mono rounded bg-[var(--surface-3)] px-2 py-0.5 text-[11px] text-[var(--muted)]">
            {{ run.preset }}
          </span>
        </div>
        <p class="mono text-[11.5px] text-[var(--muted)]">
          节点 {{ run.node_id }} · 卡 {{ run.devices || '-' }} (TP={{ run.tp_size }}) · 版本 {{ run.app_version || '-' }} ·
          {{ formatDateTime(run.started_at || run.created_at) }}
        </p>
        <p v-if="run.note" class="text-xs text-[var(--fg-2)]">备注：{{ run.note }}</p>
        <p v-if="run.error_msg" class="rounded-lg border border-red-500/30 bg-red-500/10 px-2.5 py-1.5 text-xs text-red-300">
          {{ run.error_msg }}
        </p>
      </div>

      <div class="flex items-center gap-2">
        <button
          type="button"
          class="inline-flex h-8 items-center gap-1.5 rounded-lg border border-[var(--border)] px-3 text-xs font-medium text-[var(--fg-2)] transition-colors hover:bg-[var(--surface-2)] hover:text-[var(--fg)]"
          @click="copyReport"
        >
          <Copy :size="13" />
          <span>复制 MD</span>
        </button>
        <button
          type="button"
          class="inline-flex h-8 items-center gap-1.5 rounded-lg bg-[#7042B3] px-3 text-xs font-medium text-white transition-colors hover:bg-[#5A3494]"
          @click="downloadReport"
        >
          <Download :size="13" />
          <span>导出 .md 报告</span>
        </button>
      </div>
    </div>

    <!-- KPI Cards -->
    <div class="grid gap-3 sm:grid-cols-2 lg:grid-cols-5">
      <div class="rounded-xl border border-[var(--border-soft)] bg-[var(--bg-elev)] p-3.5">
        <span class="text-[11px] text-[var(--muted)]">峰值输出吞吐</span>
        <p class="mono mt-1 text-xl font-semibold text-emerald-300">{{ peakOutTokS.toFixed(1) }} <span class="text-xs font-normal text-[var(--muted)]">tok/s</span></p>
      </div>
      <div class="rounded-xl border border-[var(--border-soft)] bg-[var(--bg-elev)] p-3.5">
        <span class="text-[11px] text-[var(--muted)]">首字延迟 TTFT (Avg / P95)</span>
        <p class="mono mt-1 text-xl font-semibold text-[var(--fg)]">
          {{ avgTTFT.toFixed(3) }} <span class="text-xs font-normal text-[var(--muted)]">/ {{ maxTTFTP95.toFixed(3) }} s</span>
        </p>
      </div>
      <div class="rounded-xl border border-[var(--border-soft)] bg-[var(--bg-elev)] p-3.5">
        <span class="text-[11px] text-[var(--muted)]">单 Token 延迟 TPOT Avg</span>
        <p class="mono mt-1 text-xl font-semibold text-[var(--accent-ink)]">{{ (avgTPOT * 1000).toFixed(2) }} <span class="text-xs font-normal text-[var(--muted)]">ms</span></p>
      </div>
      <div class="rounded-xl border border-[var(--border-soft)] bg-[var(--bg-elev)] p-3.5">
        <span class="text-[11px] text-[var(--muted)]">总请求成功率</span>
        <p class="mono mt-1 text-xl font-semibold" :class="overallSuccessRate >= 99 ? 'text-emerald-300' : 'text-amber-300'">
          {{ overallSuccessRate.toFixed(1) }}%
        </p>
      </div>
      <div class="rounded-xl border border-[var(--border-soft)] bg-[var(--bg-elev)] p-3.5">
        <span class="text-[11px] text-[var(--muted)]">目标卡峰值负载 / 功耗</span>
        <p class="mono mt-1 text-xl font-semibold text-[var(--fg)]">
          {{ run.hardware_summary ? `${run.hardware_summary.peak_util_pct.toFixed(0)}%` : '-' }}
          <span class="text-xs font-normal text-[var(--muted)]">
            {{ run.hardware_summary ? `· ${run.hardware_summary.peak_power_w.toFixed(0)}W · ${mibToGiB(run.hardware_summary.peak_vram_mib, 1)}G` : '' }}
          </span>
        </p>
      </div>
    </div>

    <!-- ECharts Grid -->
    <div v-if="cases.length > 0" class="grid min-w-0 gap-4 lg:grid-cols-[minmax(0,1fr)_minmax(0,1fr)]">
      <div class="min-w-0 rounded-xl border border-[var(--border-soft)] bg-[var(--bg-elev)] p-3.5">
        <h3 class="mb-2 text-xs font-semibold text-[var(--fg-2)]">吞吐 &amp; QPS vs 并发用例</h3>
        <BenchChart :option="throughputOption" height="260px" />
      </div>
      <div class="min-w-0 rounded-xl border border-[var(--border-soft)] bg-[var(--bg-elev)] p-3.5">
        <h3 class="mb-2 text-xs font-semibold text-[var(--fg-2)]">TTFT &amp; TPOT 延迟 vs 并发用例</h3>
        <BenchChart :option="latencyOption" height="260px" />
      </div>
    </div>

    <div
      v-if="run.hardware_samples && run.hardware_samples.length > 0"
      class="min-w-0 rounded-xl border border-[var(--border-soft)] bg-[var(--bg-elev)] p-3.5"
    >
      <div class="mb-2 flex items-center justify-between">
        <h3 class="text-xs font-semibold text-[var(--fg-2)]">压测期间目标卡硬件负载曲线</h3>
        <span class="mono text-[11px] text-[var(--muted)]">
          采样 {{ run.hardware_summary?.sample_count ?? run.hardware_samples.length }} 次 · 峰值温度 {{ run.hardware_summary?.peak_temp_c?.toFixed(1) ?? '-' }} °C
        </span>
      </div>
      <BenchChart :option="hardwareHistoryOption" height="230px" />
    </div>

    <!-- Detailed Metrics Table -->
    <div v-if="cases.length > 0" class="min-w-0 overflow-x-auto rounded-xl border border-[var(--border-soft)] bg-[var(--bg-elev)]">
      <table class="w-full text-left text-xs">
        <thead class="border-b border-[var(--border-soft)] text-[var(--muted)]">
          <tr>
            <th class="px-3 py-2 font-medium">Case</th>
            <th class="px-3 py-2 text-right font-medium">并发</th>
            <th class="px-3 py-2 text-right font-medium">In/Out</th>
            <th class="px-3 py-2 text-right font-medium">成功/总数</th>
            <th class="px-3 py-2 text-right font-medium">Out Tok/s</th>
            <th class="px-3 py-2 text-right font-medium">Total Tok/s</th>
            <th class="px-3 py-2 text-right font-medium">QPS</th>
            <th class="px-3 py-2 text-right font-medium">TTFT Avg</th>
            <th class="px-3 py-2 text-right font-medium">TTFT P95</th>
            <th class="px-3 py-2 text-right font-medium">TTFT P99</th>
            <th class="px-3 py-2 text-right font-medium">TPOT Avg</th>
            <th class="px-3 py-2 text-right font-medium">Latency Avg/P95</th>
          </tr>
        </thead>
        <tbody class="mono divide-y divide-[var(--border-soft)] text-[var(--fg-2)]">
          <tr v-for="c in cases" :key="c.case_name">
            <td class="px-3 py-2 text-[var(--fg)]">{{ c.case_name }}</td>
            <td class="px-3 py-2 text-right">{{ c.parallel }}</td>
            <td class="px-3 py-2 text-right">{{ c.in_tokens }}/{{ c.out_tokens }}</td>
            <td class="px-3 py-2 text-right">{{ c.success }}/{{ c.num_requests }}</td>
            <td class="px-3 py-2 text-right text-emerald-300">{{ c.out_tok_s.toFixed(2) }}</td>
            <td class="px-3 py-2 text-right">{{ c.total_tok_s.toFixed(2) }}</td>
            <td class="px-3 py-2 text-right">{{ c.qps.toFixed(3) }}</td>
            <td class="px-3 py-2 text-right">{{ c.ttft_avg_s.toFixed(3) }}s</td>
            <td class="px-3 py-2 text-right">{{ c.ttft_p95_s.toFixed(3) }}s</td>
            <td class="px-3 py-2 text-right">{{ c.ttft_p99_s.toFixed(3) }}s</td>
            <td class="px-3 py-2 text-right">{{ (c.tpot_avg_s * 1000).toFixed(2) }}ms</td>
            <td class="px-3 py-2 text-right">{{ c.latency_avg_s.toFixed(3) }} / {{ c.latency_p95_s.toFixed(3) }}s</td>
          </tr>
        </tbody>
      </table>
    </div>

    <!-- Markdown Report Preview -->
    <div class="min-w-0 overflow-hidden rounded-xl border border-[var(--border-soft)] bg-[var(--bg-elev)] p-4">
      <div class="mb-3 flex items-center justify-between">
        <div class="flex items-center gap-2 text-xs font-semibold text-[var(--fg-2)]">
          <FileText :size="14" />
          <span>Markdown 压测报告预览</span>
        </div>
        <button
          type="button"
          class="rounded border border-[var(--border)] px-2.5 py-1 text-[11px] text-[var(--fg-2)] hover:bg-[var(--surface-2)]"
          @click="showRawMarkdown = !showRawMarkdown"
        >
          {{ showRawMarkdown ? '切换渲染视图' : '查看源码' }}
        </button>
      </div>
      <pre
        v-if="showRawMarkdown"
        class="mono max-h-[320px] overflow-auto rounded-lg border border-[var(--border-soft)] bg-[var(--code)] p-3 text-xs text-[var(--fg-2)]"
      >{{ run.report_md || '暂无报告' }}</pre>
      <!-- eslint-disable-next-line vue/no-v-html -->
      <div v-else class="max-h-[360px] overflow-y-auto" v-html="renderedReportHtml" />
    </div>
  </section>
</template>
