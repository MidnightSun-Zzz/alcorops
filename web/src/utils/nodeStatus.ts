import type { NodeOverview } from '@/api/types'
import { formatDateTime, formatRelativeDuration } from '@/utils/format'

export type NodeStatusKind = 'online' | 'offline' | 'maintenance' | 'uninstalled'

export interface NodeStatusMeta {
  kind: NodeStatusKind
  label: string
  dotClass: string
  badgeClass: string
  sortOrder: number
  /** Abnormal offline state that should raise global alerts. */
  isAlert: boolean
  /** True when the agent tunnel is currently unreachable (offline or uninstalled). */
  isOffline: boolean
}

export interface NodeStatusCounts {
  total: number
  online: number
  offline: number
  maintenance: number
  uninstalled: number
  reachable: number
}

export const OFFLINE_ACTION_HINT = '节点离线，无法下发操作'

export function getNodeStatusKind(no: NodeOverview): NodeStatusKind {
  if (no.node.status === 'maintenance') return 'maintenance'
  if (no.online) return 'online'
  if (no.node.agent_uninstalled) return 'uninstalled'
  return 'offline'
}

export function getNodeStatusMeta(no: NodeOverview): NodeStatusMeta {
  const kind = getNodeStatusKind(no)
  switch (kind) {
    case 'online':
      return {
        kind,
        label: '在线',
        dotClass: 'bg-emerald-400 shadow-[0_0_0_3px_rgba(16,185,129,0.2)]',
        badgeClass: 'border-emerald-500/35 bg-emerald-500/12 text-emerald-300',
        sortOrder: 2,
        isAlert: false,
        isOffline: false,
      }
    case 'offline':
      return {
        kind,
        label: '离线',
        dotClass: 'bg-red-500 shadow-[0_0_0_3px_rgba(239,68,68,0.24)]',
        badgeClass: 'border-red-500/45 bg-red-500/14 text-red-300 font-semibold',
        sortOrder: 0,
        isAlert: true,
        isOffline: true,
      }
    case 'maintenance':
      return {
        kind,
        label: no.online ? '维护中' : '维护 · 离线',
        dotClass: 'bg-amber-400 dot-pulse',
        badgeClass: 'border-amber-500/40 bg-amber-500/14 text-amber-300',
        sortOrder: 1,
        isAlert: false,
        isOffline: !no.online,
      }
    case 'uninstalled':
      return {
        kind,
        label: no.node.last_seen_at ? '已卸载' : '待接入',
        dotClass: 'border-[1.5px] border-[var(--muted)] bg-transparent',
        badgeClass: 'border-[var(--border)] bg-[var(--surface-2)] text-[var(--muted)]',
        sortOrder: 3,
        isAlert: false,
        isOffline: true,
      }
  }
}

export function nodeCounts(nodes: NodeOverview[]): NodeStatusCounts {
  const counts: NodeStatusCounts = {
    total: nodes.length,
    online: 0,
    offline: 0,
    maintenance: 0,
    uninstalled: 0,
    reachable: 0,
  }
  for (const no of nodes) {
    if (no.online) counts.reachable += 1
    const kind = getNodeStatusKind(no)
    counts[kind] += 1
  }
  return counts
}

export function sortNodesByAttention(nodes: NodeOverview[]): NodeOverview[] {
  return [...nodes].sort((a, b) => getNodeStatusMeta(a).sortOrder - getNodeStatusMeta(b).sortOrder)
}

export function nodeDisplayName(no: NodeOverview): string {
  const name = no.node.display_name?.trim()
  if (name && name !== no.node.id) {
    return `${name} (${no.node.id})`
  }
  return no.node.id
}

/** Prefer server-recorded last_seen_at over agent-reported collected_at to avoid node clock skew. */
export function nodeLastSeenTimestamp(no: NodeOverview): string | undefined {
  return no.node.last_seen_at || no.hardware?.collected_at
}

export function nodeOfflineDuration(no: NodeOverview, nowMs = Date.now()): string {
  return formatRelativeDuration(nodeLastSeenTimestamp(no), nowMs)
}

export function nodeLastSeenLabel(no: NodeOverview): string {
  const ts = nodeLastSeenTimestamp(no)
  return ts ? formatDateTime(ts) : '从未上报'
}
