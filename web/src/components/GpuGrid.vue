<script setup lang="ts">
import { computed } from 'vue'
import type { CardMetrics, NodeOverview } from '@/api/types'
import { useClusterStore } from '@/stores/cluster'
import { accelDisplay, accelFullLabel, formatDateTime, instanceStatusMeta, mibToGiB } from '@/utils/format'

const cluster = useClusterStore()

const isAllScope = computed(() => cluster.selectedScope === 'all')

const activeNodes = computed<NodeOverview[]>(() => {
  if (isAllScope.value) return cluster.nodes
  return cluster.nodes.filter((n) => n.node.id === cluster.selectedScope)
})

const singleNode = computed<NodeOverview | null>(() =>
  !isAllScope.value && activeNodes.value.length === 1 ? activeNodes.value[0] : null,
)

const totals = computed(() => {
  let usedMiB = 0
  let totalMiB = 0
  let cards = 0
  for (const no of activeNodes.value) {
    if (no.hardware && no.hardware.cards.length > 0) {
      usedMiB += no.hardware.total_vram_used_mib
      totalMiB += no.hardware.total_vram_total_mib
      cards += no.hardware.cards.length
    } else if (no.node.gpu_count > 0) {
      totalMiB += no.node.gpu_count * no.node.gpu_vram_mib
      cards += no.node.gpu_count
    }
  }
  const freeMiB = Math.max(0, totalMiB - usedMiB)
  const pct = totalMiB > 0 ? Math.min(100, Math.round((usedMiB / totalMiB) * 100)) : 0
  return { usedMiB, totalMiB, freeMiB, cards, pct }
})

function cardTone(pct: number): 'danger' | 'warn' | 'normal' {
  if (pct >= 95) return 'danger'
  if (pct >= 85) return 'warn'
  return 'normal'
}

function isLegacyOwner(owner: string): boolean {
  return owner.endsWith('(legacy)')
}

function cleanOwnerName(owner: string): string {
  return owner.replace(/\(legacy\)$/, '')
}

function nodeCardSummary(no: NodeOverview) {
  const hw = no.hardware
  const usedMiB = hw?.total_vram_used_mib ?? 0
  const totalMiB =
    hw && hw.total_vram_total_mib > 0
      ? hw.total_vram_total_mib
      : no.node.gpu_count * no.node.gpu_vram_mib
  const pct = totalMiB > 0 ? Math.min(100, Math.round((usedMiB / totalMiB) * 100)) : 0
  const cardCount = hw?.cards.length || no.node.gpu_count
  const runningInstances = (no.apps ?? []).reduce(
    (sum, a) => sum + a.instances.filter((i) => i.status === 'running').length,
    0,
  )
  const totalInstances = (no.apps ?? []).reduce((sum, a) => sum + a.instances.length, 0)
  return { usedMiB, totalMiB, pct, cardCount, runningInstances, totalInstances }
}

function cardTooltip(card: CardMetrics, accel: string): string {
  const prefix = accelDisplay(accel)
  const owners = card.owners?.length ? card.owners.join(', ') : '当前空闲'
  return `${prefix} ${card.index}${card.name ? ` (${card.name})` : ''} · 显存 ${mibToGiB(card.vram_used_mib)} / ${mibToGiB(card.vram_total_mib)} GiB · 占用: ${owners}`
}
</script>

<template>
  <section
    class="overflow-hidden rounded-2xl border border-[var(--border)] bg-[var(--surface)]"
    aria-labelledby="gpu-panel-title"
  >
    <div class="flex flex-wrap items-start justify-between gap-4 px-5 pt-4 pb-3.5">
      <div class="space-y-0.5">
        <h2 id="gpu-panel-title" class="text-[15px] font-semibold tracking-tight text-[var(--fg)]">
          {{
            isAllScope
              ? '加速卡资源 · 全集群'
              : `${accelDisplay(singleNode?.hardware?.accelerator || singleNode?.node.accelerator)} 实时监控 · ${singleNode?.node.display_name || singleNode?.node.id}`
          }}
        </h2>
        <p class="text-[12.5px] text-[var(--muted)]">
          <template v-if="isAllScope">
            {{ cluster.nodes.length }} 台节点 · {{ totals.cards }} 张加速卡 · 点击节点下钻单卡详情
          </template>
          <template v-else-if="singleNode">
            {{ singleNode.node.id }} ({{ singleNode.node.ssh_host }}) · {{ totals.cards }} 张
            {{ accelFullLabel(singleNode.hardware?.accelerator || singleNode.node.accelerator) }}
            ·
            {{
              singleNode.online
                ? '实时采集在线'
                : `节点当前离线（展示最近缓存 · 最后采集: ${formatDateTime(singleNode.hardware?.collected_at || singleNode.node.last_seen_at)}）`
            }}
          </template>
        </p>
      </div>

      <div class="text-left sm:text-right">
        <div class="mono text-[15px] font-semibold text-[var(--fg)]">
          {{ mibToGiB(totals.usedMiB) }} / {{ mibToGiB(totals.totalMiB, 0) }} GiB
          <span class="ml-1.5 rounded-full bg-[#9D7AE8]/15 px-2 py-0.5 text-[11px] font-semibold text-[var(--accent-ink)]">
            {{ totals.pct }}%
          </span>
        </div>
        <div class="text-[11.5px] text-[var(--muted)]">
          已用显存 · 剩余 <span class="mono">{{ mibToGiB(totals.freeMiB) }}</span> GiB
        </div>
      </div>
    </div>

    <!-- Cluster overview mode -->
    <div v-if="isAllScope" class="grid gap-2 px-5 pb-5">
      <button
        v-for="no in cluster.nodes"
        :key="no.node.id"
        type="button"
        class="grid grid-cols-1 items-center gap-x-4 gap-y-2.5 rounded-xl border border-[var(--border-soft)] bg-[var(--surface-2)] px-4 py-3.5 text-left transition-colors hover:border-[var(--border-strong)] hover:bg-[var(--surface-3)] md:grid-cols-[minmax(0,1fr)_minmax(180px,1.25fr)_auto]"
        @click="cluster.setScope(no.node.id)"
      >
        <div class="flex items-center gap-2 min-w-0">
          <span
            class="h-2 w-2 shrink-0 rounded-full"
            :class="
              no.node.status === 'maintenance'
                ? 'bg-amber-400'
                : no.online
                  ? 'bg-emerald-400 shadow-[0_0_0_3px_rgba(16,185,129,0.2)]'
                  : 'border border-[var(--muted)]'
            "
          />
          <span class="mono text-[13.5px] font-medium text-[var(--fg)]">{{ no.node.id }}</span>
          <span class="mono truncate text-[11.5px] text-[var(--muted)]">{{ no.node.ssh_host }}</span>
          <span class="mono rounded border border-[var(--border)] bg-[var(--surface)] px-1.5 py-0.5 text-[10px] text-[var(--fg-2)]">
            {{ accelDisplay(no.hardware?.accelerator || no.node.accelerator) }} ×{{ nodeCardSummary(no).cardCount }}
          </span>
          <span
            v-if="!no.online"
            class="mono rounded border border-[var(--border-soft)] bg-[var(--field)] px-1.5 py-0.5 text-[10px] text-[var(--muted)]"
          >
            离线 · {{ formatDateTime(no.hardware?.collected_at || no.node.last_seen_at) }}
          </span>
        </div>

        <div class="grid gap-1.5">
          <div class="alcor-bar h-2">
            <span
              class="alcor-bar-fill"
              :class="{
                'bg-[var(--danger)]': nodeCardSummary(no).pct >= 95,
                'bg-[var(--warn)]': nodeCardSummary(no).pct >= 85 && nodeCardSummary(no).pct < 95,
                'bg-[var(--meter)]': nodeCardSummary(no).pct < 85,
              }"
              :style="{ width: `${nodeCardSummary(no).pct}%` }"
            />
          </div>
          <div class="mono flex items-center justify-between text-[11px] text-[var(--muted)]">
            <span>
              <strong class="text-[var(--fg)]">{{ mibToGiB(nodeCardSummary(no).usedMiB) }}</strong>
              / {{ mibToGiB(nodeCardSummary(no).totalMiB, 0) }} GiB
            </span>
            <span>{{ nodeCardSummary(no).pct }}%</span>
          </div>
        </div>

        <div class="mono text-xs text-[var(--muted)] whitespace-nowrap">
          {{ nodeCardSummary(no).runningInstances }} 运行 · {{ nodeCardSummary(no).totalInstances }} 实例
        </div>

        <div v-if="no.apps.length > 0" class="col-span-full flex flex-wrap gap-1.5 pt-0.5">
          <template v-for="app in no.apps" :key="app.id">
            <span
              v-for="inst in app.instances"
              :key="inst.ref"
              class="inline-flex items-center gap-1.5 rounded-md border border-[var(--border-soft)] bg-[var(--surface)] px-2 py-0.5 text-[11px]"
              :class="inst.status === 'running' ? 'text-[var(--fg-2)]' : 'text-[var(--muted)]'"
            >
              <span
                class="h-1.5 w-1.5 rounded-full"
                :class="{
                  'bg-emerald-400': instanceStatusMeta(inst.status).tone === 'running',
                  'bg-amber-400': instanceStatusMeta(inst.status).tone === 'pending',
                  'bg-red-400': instanceStatusMeta(inst.status).tone === 'error',
                  'border border-[var(--muted)]': instanceStatusMeta(inst.status).tone === 'stopped',
                }"
              />
              <span class="mono">{{ inst.ref }}</span>
            </span>
          </template>
        </div>
      </button>
    </div>

    <!-- Single-node per-card grid -->
    <div
      v-else-if="singleNode"
      class="grid grid-cols-1 gap-2.5 px-5 pb-5 sm:grid-cols-2 lg:grid-cols-4"
    >
      <template v-if="singleNode.hardware && singleNode.hardware.cards.length > 0">
        <div
          v-for="card in singleNode.hardware.cards"
          :key="card.index"
          :title="cardTooltip(card, singleNode.hardware.accelerator)"
          class="group flex min-w-0 flex-col gap-2 rounded-xl border border-[var(--border-soft)] bg-[var(--surface-2)] px-3.5 py-3 transition-colors hover:border-[var(--border-strong)]"
        >
          <!-- Card header: ID + Temp + Power -->
          <div class="flex items-baseline justify-between gap-2">
            <div class="flex min-w-0 items-center gap-1.5">
              <span class="mono shrink-0 text-[12px] font-semibold tracking-wide text-[var(--fg)]">
                {{ accelDisplay(singleNode.hardware.accelerator) }} {{ card.index }}
              </span>
              <span
                v-if="card.name"
                class="mono truncate text-[10px] text-[var(--muted)]"
                :title="card.name"
              >
                {{ card.name }}
              </span>
              <span
                v-if="card.owners && card.owners.some(isLegacyOwner)"
                class="mono rounded border border-amber-500/35 bg-amber-500/10 px-1 py-px text-[9.5px] text-amber-300"
                title="包含平台外老业务容器"
              >
                legacy
              </span>
            </div>
            <div class="mono flex items-center gap-2 text-[11px] text-[var(--muted)]">
              <span>{{ Math.round(card.temp_c) }}°C</span>
              <span>{{ Math.round(card.power_w) }}W</span>
            </div>
          </div>

          <!-- VRAM bar -->
          <div class="space-y-1">
            <div class="alcor-bar h-2">
              <span
                class="alcor-bar-fill"
                :class="{
                  'bg-[var(--danger)]': cardTone(card.vram_pct) === 'danger',
                  'bg-[var(--warn)]': cardTone(card.vram_pct) === 'warn',
                  'bg-[var(--meter)]': cardTone(card.vram_pct) === 'normal',
                }"
                :style="{ width: `${Math.min(100, Math.max(0, card.vram_pct))}%` }"
              />
            </div>
            <div class="mono flex items-baseline justify-between text-[11.5px]">
              <span class="font-medium text-[var(--fg-2)]">
                {{ mibToGiB(card.vram_used_mib) }} / {{ mibToGiB(card.vram_total_mib, 0) }} GiB
              </span>
              <span
                class="font-semibold"
                :class="{
                  'text-red-300': cardTone(card.vram_pct) === 'danger',
                  'text-amber-300': cardTone(card.vram_pct) === 'warn',
                  'text-[var(--accent-ink)]': cardTone(card.vram_pct) === 'normal',
                }"
              >
                {{ Math.round(card.vram_pct) }}%
              </span>
            </div>
          </div>

          <!-- Compute Utilization -->
          <div class="flex items-center gap-2">
            <span class="mono text-[10px] text-[var(--muted)]">GPU 利用率</span>
            <span class="alcor-bar h-1 flex-1">
              <span
                class="alcor-bar-fill bg-emerald-400/80"
                :style="{ width: `${Math.min(100, Math.max(0, card.util_pct))}%` }"
              />
            </span>
            <span class="mono w-8 text-right text-[10.5px] text-[var(--fg-2)]">
              {{ Math.round(card.util_pct) }}%
            </span>
          </div>

          <!-- Owners -->
          <div class="flex min-h-[20px] flex-wrap items-center gap-1 pt-0.5">
            <template v-if="card.owners && card.owners.length > 0">
              <span
                v-for="owner in card.owners"
                :key="owner"
                class="mono inline-flex max-w-full items-center gap-1 truncate rounded px-1.5 py-0.5 text-[10.5px]"
                :class="
                  isLegacyOwner(owner)
                    ? 'border border-dashed border-amber-500/40 bg-amber-500/10 text-amber-200'
                    : 'border border-[var(--border)] bg-[var(--surface)] text-[var(--fg-2)]'
                "
                :title="owner"
              >
                <span class="truncate">{{ cleanOwnerName(owner) }}</span>
                <span v-if="isLegacyOwner(owner)" class="shrink-0 text-[9.5px] text-amber-400">
                  (legacy)
                </span>
              </span>
            </template>
            <span v-else class="mono text-[10.5px] text-[var(--muted)]">空闲</span>
          </div>
        </div>
      </template>

      <div
        v-else
        class="col-span-full rounded-xl border border-dashed border-[var(--border)] px-4 py-8 text-center text-sm text-[var(--muted)]"
      >
        {{ singleNode.online ? '该节点未检测到加速卡设备（CPU 模式或驱动未就绪）' : '节点离线，暂无实时硬件快照' }}
      </div>
    </div>
  </section>
</template>
