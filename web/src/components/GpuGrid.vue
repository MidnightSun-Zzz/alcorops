<script setup lang="ts">
import { computed } from 'vue'
import { WifiOff } from 'lucide-vue-next'
import type { CardMetrics, NodeOverview } from '@/api/types'
import { useAuthStore } from '@/stores/auth'
import { useClusterStore } from '@/stores/cluster'
import { accelDisplay, accelFullLabel, instanceStatusMeta, mibToGiB } from '@/utils/format'
import {
  getNodeStatusMeta,
  nodeLastSeenLabel,
  nodeOfflineDuration,
  sortNodesByAttention,
} from '@/utils/nodeStatus'

const auth = useAuthStore()
const cluster = useClusterStore()

const isAllScope = computed(() => cluster.selectedScope === 'all')

const sortedNodes = computed<NodeOverview[]>(() => sortNodesByAttention(cluster.nodes))

const activeNodes = computed<NodeOverview[]>(() => {
  if (isAllScope.value) return cluster.nodes
  return cluster.nodes.filter((n) => n.node.id === cluster.selectedScope)
})

const singleNode = computed<NodeOverview | null>(() =>
  !isAllScope.value && activeNodes.value.length === 1 ? activeNodes.value[0] : null,
)

const singleNodeMeta = computed(() =>
  singleNode.value ? getNodeStatusMeta(singleNode.value) : null,
)

const isSingleOffline = computed(() => Boolean(singleNode.value && !singleNode.value.online))

const singleOfflineDuration = computed(() =>
  singleNode.value && !singleNode.value.online
    ? nodeOfflineDuration(singleNode.value, cluster.nowMs)
    : '',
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

function cardTooltip(card: CardMetrics, accel: string, offline: boolean): string {
  const prefix = accelDisplay(accel)
  const owners = card.owners?.length ? card.owners.join(', ') : '当前空闲'
  const tag = offline ? '[离线缓存] ' : ''
  return `${tag}${prefix} ${card.index}${card.name ? ` (${card.name})` : ''} · 显存 ${mibToGiB(card.vram_used_mib)} / ${mibToGiB(card.vram_total_mib)} GiB · 占用: ${owners}`
}
</script>

<template>
  <section
    class="overflow-hidden rounded-2xl border bg-[var(--surface)] transition-colors"
    :class="
      singleNodeMeta?.isAlert
        ? 'border-red-500/45 border-l-[3px] border-l-red-500'
        : isSingleOffline && singleNodeMeta?.kind === 'maintenance'
          ? 'border-amber-500/45 border-l-[3px] border-l-amber-500'
          : 'border-[var(--border)]'
    "
    aria-labelledby="gpu-panel-title"
  >
    <div class="flex flex-wrap items-start justify-between gap-4 px-5 pt-4 pb-3.5">
      <div class="space-y-0.5">
        <div class="flex flex-wrap items-center gap-2">
          <h2 id="gpu-panel-title" class="text-[15px] font-semibold tracking-tight text-[var(--fg)]">
            {{
              isAllScope
                ? '加速卡资源 · 全集群'
                : `${accelDisplay(singleNode?.hardware?.accelerator || singleNode?.node.accelerator)} ${isSingleOffline ? '离线快照' : '实时监控'} · ${singleNode?.node.display_name || singleNode?.node.id}`
            }}
          </h2>
          <span
            v-if="singleNode && singleNodeMeta && !singleNode.online"
            class="mono inline-flex items-center gap-1 rounded-full border px-2 py-0.5 text-[11px]"
            :class="singleNodeMeta.badgeClass"
          >
            <WifiOff v-if="singleNodeMeta.kind === 'offline'" :size="11" aria-hidden="true" />
            <span>{{ singleNodeMeta.kind === 'offline' ? '已离线' : singleNodeMeta.label }}</span>
            <span v-if="singleOfflineDuration && singleNodeMeta.kind !== 'uninstalled'">
              · {{ singleOfflineDuration }}
            </span>
          </span>
        </div>
        <p class="text-[12.5px] text-[var(--muted)]">
          <template v-if="isAllScope">
            {{ cluster.nodes.length }} 台节点
            <template v-if="cluster.nodes.length > 0">
              （{{ cluster.nodeSummary.online }} 在线<span v-if="cluster.nodeSummary.offline > 0" class="font-medium text-red-300">，{{ cluster.nodeSummary.offline }} 离线</span><span v-if="cluster.nodeSummary.maintenance > 0" class="text-amber-300">，{{ cluster.nodeSummary.maintenance }} 维护</span><span v-if="cluster.nodeSummary.uninstalled > 0">，{{ cluster.nodeSummary.uninstalled }} 待接入/已卸载</span>）
            </template>
            · {{ totals.cards }} 张加速卡 · 点击节点下钻单卡详情
          </template>
          <template v-else-if="singleNode">
            {{ singleNode.node.id }} ({{ singleNode.node.ssh_host }}) · {{ totals.cards }} 张
            {{ accelFullLabel(singleNode.hardware?.accelerator || singleNode.node.accelerator) }}
            ·
            {{
              singleNode.online
                ? '实时采集在线'
                : singleNodeMeta?.kind === 'uninstalled'
                  ? `节点代理${singleNodeMeta.label}`
                  : `最后上报 ${nodeLastSeenLabel(singleNode)}`
            }}
          </template>
        </p>
      </div>

      <div class="text-left sm:text-right">
        <div
          class="mono text-[15px] font-semibold"
          :class="isSingleOffline ? 'text-[var(--muted)]' : 'text-[var(--fg)]'"
        >
          {{ mibToGiB(totals.usedMiB) }} / {{ mibToGiB(totals.totalMiB, 0) }} GiB
          <span
            class="ml-1.5 rounded-full px-2 py-0.5 text-[11px] font-semibold"
            :class="
              isSingleOffline
                ? 'border border-[var(--border)] bg-[var(--surface-2)] text-[var(--muted)]'
                : 'bg-[#9D7AE8]/15 text-[var(--accent-ink)]'
            "
          >
            {{ totals.pct }}%
          </span>
        </div>
        <div class="text-[11.5px] text-[var(--muted)]">
          <template v-if="isSingleOffline">离线前缓存 · 仅供参考</template>
          <template v-else>
            已用显存 · 剩余 <span class="mono">{{ mibToGiB(totals.freeMiB) }}</span> GiB
            <span v-if="isAllScope && cluster.nodeSummary.offline > 0" class="text-red-300">
              （含离线缓存）
            </span>
          </template>
        </div>
      </div>
    </div>

    <!-- Single-node offline cache notice (non-dismissible) -->
    <div
      v-if="singleNode && isSingleOffline && singleNodeMeta?.kind !== 'uninstalled'"
      class="mx-5 mb-3.5 flex flex-wrap items-center justify-between gap-2 rounded-xl border px-3.5 py-2.5 text-xs"
      :class="
        singleNodeMeta?.kind === 'maintenance'
          ? 'border-amber-500/35 bg-amber-500/10 text-amber-300'
          : 'border-red-500/35 bg-red-500/10 text-red-300'
      "
    >
      <div class="flex min-w-0 items-center gap-2">
        <WifiOff :size="14" class="shrink-0" aria-hidden="true" />
        <span>
          以下展示的是断联前最后一次上报的缓存快照（<span class="mono">{{ nodeLastSeenLabel(singleNode) }}</span>），并非当前实时显存、温度与功耗状态。
        </span>
      </div>
      <RouterLink
        v-if="auth.isAdmin"
        to="/nodes"
        class="inline-flex h-7 shrink-0 items-center rounded-md border px-2.5 text-[11.5px] font-semibold no-underline transition-colors"
        :class="
          singleNodeMeta?.kind === 'maintenance'
            ? 'border-amber-500/45 bg-amber-500/15 text-amber-300 hover:bg-amber-500/24'
            : 'border-red-500/45 bg-red-500/15 text-red-300 hover:bg-red-500/24'
        "
      >
        排查 / 管理节点
      </RouterLink>
    </div>

    <!-- Cluster overview mode -->
    <div v-if="isAllScope" class="grid gap-2 px-5 pb-5">
      <button
        v-for="no in sortedNodes"
        :key="no.node.id"
        type="button"
        class="grid grid-cols-1 items-center gap-x-4 gap-y-2.5 rounded-xl border px-4 py-3.5 text-left transition-colors md:grid-cols-[minmax(0,1fr)_minmax(180px,1.25fr)_auto]"
        :class="
          getNodeStatusMeta(no).isAlert
            ? 'border-dashed border-red-500/45 bg-red-500/[0.06] hover:border-red-500/65 hover:bg-red-500/10'
            : getNodeStatusMeta(no).kind === 'maintenance'
              ? 'border-amber-500/35 bg-amber-500/[0.04] hover:border-amber-500/55'
              : 'border-[var(--border-soft)] bg-[var(--surface-2)] hover:border-[var(--border-strong)] hover:bg-[var(--surface-3)]'
        "
        @click="cluster.setScope(no.node.id)"
      >
        <div class="flex flex-wrap items-center gap-2 min-w-0">
          <WifiOff
            v-if="getNodeStatusMeta(no).kind === 'offline'"
            :size="13"
            class="shrink-0 text-red-400"
            aria-hidden="true"
          />
          <span
            v-else
            class="h-2 w-2 shrink-0 rounded-full"
            :class="getNodeStatusMeta(no).dotClass"
          />
          <span class="mono text-[13.5px] font-medium text-[var(--fg)]">{{ no.node.id }}</span>
          <span class="mono truncate text-[11.5px] text-[var(--muted)]">{{ no.node.ssh_host }}</span>
          <span class="mono rounded border border-[var(--border)] bg-[var(--surface)] px-1.5 py-0.5 text-[10px] text-[var(--fg-2)]">
            {{ accelDisplay(no.hardware?.accelerator || no.node.accelerator) }} ×{{ nodeCardSummary(no).cardCount }}
          </span>
          <span
            v-if="getNodeStatusMeta(no).kind !== 'online'"
            class="mono rounded border px-1.5 py-0.5 text-[10px]"
            :class="getNodeStatusMeta(no).badgeClass"
            :title="!no.online ? `最后上报 ${nodeLastSeenLabel(no)}` : undefined"
          >
            {{ getNodeStatusMeta(no).label }}
            <template v-if="getNodeStatusMeta(no).kind === 'offline' && nodeOfflineDuration(no, cluster.nowMs)">
              · {{ nodeOfflineDuration(no, cluster.nowMs) }}
            </template>
          </span>
        </div>

        <div class="grid gap-1.5">
          <div class="alcor-bar h-2">
            <span
              class="alcor-bar-fill"
              :class="{
                'alcor-bar-fill-stale': !no.online,
                'bg-[var(--danger)]': no.online && nodeCardSummary(no).pct >= 95,
                'bg-[var(--warn)]': no.online && nodeCardSummary(no).pct >= 85 && nodeCardSummary(no).pct < 95,
                'bg-[var(--meter)]': no.online && nodeCardSummary(no).pct < 85,
              }"
              :style="{ width: `${nodeCardSummary(no).pct}%` }"
            />
          </div>
          <div class="mono flex items-center justify-between text-[11px] text-[var(--muted)]">
            <span>
              <strong :class="no.online ? 'text-[var(--fg)]' : 'font-medium text-[var(--muted)]'">
                {{ mibToGiB(nodeCardSummary(no).usedMiB) }}
              </strong>
              / {{ mibToGiB(nodeCardSummary(no).totalMiB, 0) }} GiB
              <span v-if="!no.online && no.hardware" class="ml-0.5">(缓存)</span>
            </span>
            <span>{{ nodeCardSummary(no).pct }}%</span>
          </div>
        </div>

        <div
          class="mono text-xs whitespace-nowrap"
          :class="
            getNodeStatusMeta(no).isAlert
              ? 'text-red-300/90'
              : !no.online && getNodeStatusMeta(no).kind === 'maintenance'
                ? 'text-amber-300'
                : 'text-[var(--muted)]'
          "
        >
          <template v-if="no.online">
            {{ nodeCardSummary(no).runningInstances }} 运行 · {{ nodeCardSummary(no).totalInstances }} 实例
          </template>
          <template v-else-if="getNodeStatusMeta(no).kind === 'uninstalled'">
            {{ getNodeStatusMeta(no).label }}
          </template>
          <template v-else>
            {{ nodeCardSummary(no).totalInstances }} 实例 · 状态未知
          </template>
        </div>

        <div v-if="no.apps.length > 0" class="col-span-full flex flex-wrap gap-1.5 pt-0.5">
          <template v-for="app in no.apps" :key="app.id">
            <span
              v-for="inst in app.instances"
              :key="inst.ref"
              :title="!no.online ? `节点离线，当前状态未知（离线前：${instanceStatusMeta(inst.status).label}）` : undefined"
              class="inline-flex items-center gap-1.5 rounded-md border border-[var(--border-soft)] bg-[var(--surface)] px-2 py-0.5 text-[11px]"
              :class="!no.online ? 'text-[var(--muted)] opacity-75' : inst.status === 'running' ? 'text-[var(--fg-2)]' : 'text-[var(--muted)]'"
            >
              <span
                class="h-1.5 w-1.5 rounded-full"
                :class="
                  !no.online
                    ? 'border border-dashed border-[var(--muted)]'
                    : {
                        'bg-emerald-400': instanceStatusMeta(inst.status).tone === 'running',
                        'bg-amber-400': instanceStatusMeta(inst.status).tone === 'pending',
                        'bg-red-400': instanceStatusMeta(inst.status).tone === 'error',
                        'border border-[var(--muted)]': instanceStatusMeta(inst.status).tone === 'stopped',
                      }
                "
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
      :class="{ 'alcor-stale-grid': isSingleOffline }"
    >
      <template v-if="singleNode.hardware && singleNode.hardware.cards.length > 0">
        <div
          v-for="card in singleNode.hardware.cards"
          :key="card.index"
          :title="cardTooltip(card, singleNode.hardware.accelerator, isSingleOffline)"
          class="group flex min-w-0 flex-col gap-2 rounded-xl border bg-[var(--surface-2)] px-3.5 py-3 transition-colors"
          :class="
            isSingleOffline
              ? 'border-dashed border-[var(--border)]'
              : 'border-[var(--border-soft)] hover:border-[var(--border-strong)]'
          "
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
                  'alcor-bar-fill-stale': isSingleOffline,
                  'bg-[var(--danger)]': !isSingleOffline && cardTone(card.vram_pct) === 'danger',
                  'bg-[var(--warn)]': !isSingleOffline && cardTone(card.vram_pct) === 'warn',
                  'bg-[var(--meter)]': !isSingleOffline && cardTone(card.vram_pct) === 'normal',
                }"
                :style="{ width: `${Math.min(100, Math.max(0, card.vram_pct))}%` }"
              />
            </div>
            <div class="mono flex items-baseline justify-between text-[11.5px]">
              <span :class="isSingleOffline ? 'text-[var(--muted)]' : 'font-medium text-[var(--fg-2)]'">
                {{ mibToGiB(card.vram_used_mib) }} / {{ mibToGiB(card.vram_total_mib, 0) }} GiB
              </span>
              <span
                class="font-semibold"
                :class="
                  isSingleOffline
                    ? 'text-[var(--muted)]'
                    : {
                        'text-red-300': cardTone(card.vram_pct) === 'danger',
                        'text-amber-300': cardTone(card.vram_pct) === 'warn',
                        'text-[var(--accent-ink)]': cardTone(card.vram_pct) === 'normal',
                      }
                "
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
                class="alcor-bar-fill"
                :class="isSingleOffline ? 'bg-[var(--faint)]/60' : 'bg-emerald-400/80'"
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
        {{
          singleNode.online
            ? '该节点未检测到加速卡设备（CPU 模式或驱动未就绪）'
            : singleNodeMeta?.kind === 'uninstalled'
              ? `节点代理${singleNodeMeta.label}，暂无硬件快照`
              : '节点离线，暂无缓存硬件快照（恢复在线后将自动采集）'
        }}
      </div>
    </div>
  </section>
</template>
