<script setup lang="ts">
import { computed, reactive, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import {
  Activity,
  Cpu,
  Download,
  Gauge,
  KeyRound,
  LogOut,
  RefreshCw,
  Rocket,
  Server,
  ShieldCheck,
  Users,
  WifiOff,
  X,
} from 'lucide-vue-next'
import * as api from '@/api/client'
import type { NodeOverview } from '@/api/types'
import BrandMark from '@/components/BrandMark.vue'
import ThemeToggle from '@/components/ThemeToggle.vue'
import { useAuthStore } from '@/stores/auth'
import { useClusterStore } from '@/stores/cluster'
import { useToastStore } from '@/stores/toast'
import { accelDisplay, formatClock, mibToGiB } from '@/utils/format'
import {
  getNodeStatusMeta,
  nodeDisplayName,
  nodeLastSeenLabel,
  nodeOfflineDuration,
  sortNodesByAttention,
} from '@/utils/nodeStatus'

const props = withDefaults(
  defineProps<{
    crumbSection?: string
    crumbDetail?: string
    showSync?: boolean
  }>(),
  {
    crumbSection: '模型控制台',
    crumbDetail: '',
    showSync: true,
  },
)

const emit = defineEmits<{
  refresh: []
}>()

const route = useRoute()
const router = useRouter()
const auth = useAuthStore()
const cluster = useClusterStore()
const toast = useToastStore()

const pwdModalOpen = ref(false)
const pwdBusy = ref(false)
const pwdForm = reactive({
  oldPassword: '',
  newPassword: '',
  confirmPassword: '',
})

function openPwdModal() {
  pwdForm.oldPassword = ''
  pwdForm.newPassword = ''
  pwdForm.confirmPassword = ''
  pwdModalOpen.value = true
}

function closePwdModal() {
  if (pwdBusy.value) return
  pwdForm.oldPassword = ''
  pwdForm.newPassword = ''
  pwdForm.confirmPassword = ''
  pwdModalOpen.value = false
}

async function handleChangePassword() {
  if (!pwdForm.oldPassword) {
    toast.push('warn', '请输入当前密码')
    return
  }
  if (pwdForm.newPassword.length < 6) {
    toast.push('warn', '新密码至少需要 6 位字符')
    return
  }
  if (pwdForm.newPassword !== pwdForm.confirmPassword) {
    toast.push('warn', '两次输入的新密码不一致')
    return
  }
  pwdBusy.value = true
  try {
    const resp = await api.changePassword(pwdForm.oldPassword, pwdForm.newPassword)
    if (resp.token) auth.replaceToken(resp.token)
    toast.push('success', '密码修改成功')
    pwdForm.oldPassword = ''
    pwdForm.newPassword = ''
    pwdForm.confirmPassword = ''
    pwdModalOpen.value = false
  } catch (err) {
    toast.push('error', '修改密码失败', err instanceof Error ? err.message : String(err))
  } finally {
    pwdBusy.value = false
  }
}

const nodeSummary = computed(() => cluster.nodeSummary)

const sortedNodes = computed<NodeOverview[]>(() => sortNodesByAttention(cluster.nodes))

const allNodesUnreachable = computed(
  () => nodeSummary.value.offline > 0 && nodeSummary.value.reachable === 0,
)

const showGlobalOfflineBanner = computed(() => {
  if (cluster.alertOfflineCount === 0) return false
  if (allNodesUnreachable.value) return true
  return cluster.dismissedOfflineSig !== cluster.offlineBannerSignature
})

const singleOfflineAlert = computed<NodeOverview | null>(() =>
  cluster.alertOfflineNodes.length === 1 ? cluster.alertOfflineNodes[0] : null,
)

const multiOfflineNames = computed(() => {
  const list = cluster.alertOfflineNodes
  const head = list.slice(0, 3).map((n) => n.node.display_name || n.node.id).join('、')
  return list.length > 3 ? `${head} 等 ${list.length} 台` : head
})

const clusterStats = computed(() => {
  let cards = 0
  let usedMiB = 0
  let totalMiB = 0
  for (const no of cluster.nodes) {
    const hw = no.hardware
    if (hw && hw.cards.length > 0) {
      cards += hw.cards.length
      usedMiB += hw.total_vram_used_mib
      totalMiB += hw.total_vram_total_mib
    } else if (no.node.gpu_count > 0) {
      cards += no.node.gpu_count
      totalMiB += no.node.gpu_count * no.node.gpu_vram_mib
    }
  }
  return { cards, usedMiB, totalMiB }
})

function nodeVramPct(no: NodeOverview): number {
  if (!no.hardware || no.hardware.total_vram_total_mib <= 0) return 0
  return Math.min(100, Math.round((no.hardware.total_vram_used_mib / no.hardware.total_vram_total_mib) * 100))
}

function nodeRailTitle(no: NodeOverview): string {
  const meta = getNodeStatusMeta(no)
  const name = nodeDisplayName(no)
  if (meta.isOffline) {
    const dur = nodeOfflineDuration(no, cluster.nowMs)
    const suffix = dur ? `已离线 ${dur} · 最后上报 ${nodeLastSeenLabel(no)}` : `最后上报 ${nodeLastSeenLabel(no)}`
    return `${name} · ${meta.label}（${suffix}）`
  }
  return `${name} · ${meta.label} · 显存 ${nodeVramPct(no)}%`
}

function handleOfflinePillClick() {
  if (auth.isAdmin) {
    void router.push('/nodes')
    return
  }
  const first = cluster.alertOfflineNodes[0]
  if (first) {
    selectNodeScope(first.node.id)
  } else if (route.name !== 'workbench') {
    void router.push('/')
  }
}

function selectNodeScope(nodeId: string) {
  cluster.setScope(nodeId)
  if (route.name !== 'workbench') {
    void router.push('/')
  }
}

function handleLogout() {
  cluster.stopStream(true)
  auth.logout()
  void router.push('/login')
}

function handleRefresh() {
  if (route.name === 'workbench') {
    void cluster.refreshNow(true)
  } else {
    emit('refresh')
  }
}
</script>

<template>
  <div class="min-h-screen bg-[var(--bg)] text-[var(--fg)] lg:grid lg:grid-cols-[256px_minmax(0,1fr)]">
    <!-- Left Sidebar -->
    <aside
      class="sticky top-0 z-30 flex flex-row items-center gap-3 overflow-x-auto border-b border-[var(--border)] bg-[var(--bg-elev)] px-4 py-2.5 lg:h-screen lg:flex-col lg:items-stretch lg:gap-5 lg:overflow-y-auto lg:border-r lg:border-b-0 lg:px-4 lg:py-5"
    >
      <!-- Brand -->
      <RouterLink to="/" class="flex shrink-0 items-center gap-2.5 rounded-lg px-1.5 py-0.5 no-underline">
        <BrandMark :size="32" />
        <span class="hidden min-w-0 lg:grid">
          <span class="truncate text-[14px] font-semibold tracking-tight text-[var(--fg)]">
            AlcorOps
          </span>
          <span class="mono text-[10px] font-medium tracking-[0.12em] text-[var(--muted)] uppercase">
            Cluster &amp; Model Ops
          </span>
        </span>
      </RouterLink>

      <!-- Main Nav -->
      <nav class="flex shrink-0 flex-row gap-1 lg:grid lg:gap-1" aria-label="主导航">
        <RouterLink
          to="/"
          class="flex h-9 items-center gap-2.5 rounded-lg px-2.5 text-[13.5px] font-medium no-underline transition-colors whitespace-nowrap"
          :class="
            route.name === 'workbench'
              ? 'bg-[#7042B3]/16 text-[var(--accent-ink)]'
              : 'text-[var(--fg-2)] hover:bg-[var(--surface-2)] hover:text-[var(--fg)]'
          "
        >
          <Cpu :size="16" class="shrink-0" />
          <span class="flex-1">模型控制台</span>
          <span class="mono rounded-full bg-[var(--surface-3)] px-2 py-0.5 text-[11px] text-[var(--muted)]">
            {{ cluster.totalInstances }}
          </span>
        </RouterLink>

        <RouterLink
          v-if="auth.canOperate"
          to="/deploy"
          class="flex h-9 items-center gap-2.5 rounded-lg px-2.5 text-[13.5px] font-medium no-underline transition-colors whitespace-nowrap"
          :class="
            route.name === 'deploy'
              ? 'bg-[#7042B3]/16 text-[var(--accent-ink)]'
              : 'text-[var(--fg-2)] hover:bg-[var(--surface-2)] hover:text-[var(--fg)]'
          "
        >
          <Rocket :size="16" class="shrink-0" />
          <span class="flex-1">部署新模型</span>
        </RouterLink>

        <RouterLink
          to="/benchmarks"
          class="flex h-9 items-center gap-2.5 rounded-lg px-2.5 text-[13.5px] font-medium no-underline transition-colors whitespace-nowrap"
          :class="
            route.name === 'benchmarks'
              ? 'bg-[#7042B3]/16 text-[var(--accent-ink)]'
              : 'text-[var(--fg-2)] hover:bg-[var(--surface-2)] hover:text-[var(--fg)]'
          "
        >
          <Gauge :size="16" class="shrink-0" />
          <span class="flex-1">性能压测</span>
        </RouterLink>

        <RouterLink
          to="/tasks"
          class="flex h-9 items-center gap-2.5 rounded-lg px-2.5 text-[13.5px] font-medium no-underline transition-colors whitespace-nowrap"
          :class="
            route.name === 'tasks'
              ? 'bg-[#7042B3]/16 text-[var(--accent-ink)]'
              : 'text-[var(--fg-2)] hover:bg-[var(--surface-2)] hover:text-[var(--fg)]'
          "
        >
          <Activity :size="16" class="shrink-0" />
          <span class="flex-1">任务与审计</span>
          <span
            v-if="cluster.runningTaskCount > 0"
            class="mono rounded-full bg-amber-500/20 px-2 py-0.5 text-[11px] text-amber-300 dot-pulse"
          >
            {{ cluster.runningTaskCount }}
          </span>
        </RouterLink>

        <RouterLink
          v-if="auth.isAdmin"
          to="/nodes"
          class="flex h-9 items-center gap-2.5 rounded-lg px-2.5 text-[13.5px] font-medium no-underline transition-colors whitespace-nowrap"
          :class="
            route.name === 'nodes'
              ? 'bg-[#7042B3]/16 text-[var(--accent-ink)]'
              : 'text-[var(--fg-2)] hover:bg-[var(--surface-2)] hover:text-[var(--fg)]'
          "
        >
          <Server :size="16" class="shrink-0" />
          <span class="flex-1">节点管理</span>
          <span
            v-if="nodeSummary.offline > 0"
            class="mono rounded-full border border-red-500/45 bg-red-500/15 px-2 py-0.5 text-[10.5px] font-semibold text-red-300"
          >
            {{ nodeSummary.offline }} 离线
          </span>
          <span
            v-else
            class="mono rounded-full bg-[var(--surface-3)] px-2 py-0.5 text-[11px] text-[var(--muted)]"
          >
            {{ cluster.nodes.length }}
          </span>
        </RouterLink>

        <RouterLink
          v-if="auth.isAdmin"
          to="/users"
          class="flex h-9 items-center gap-2.5 rounded-lg px-2.5 text-[13.5px] font-medium no-underline transition-colors whitespace-nowrap"
          :class="
            route.name === 'users'
              ? 'bg-[#7042B3]/16 text-[var(--accent-ink)]'
              : 'text-[var(--fg-2)] hover:bg-[var(--surface-2)] hover:text-[var(--fg)]'
          "
        >
          <Users :size="16" class="shrink-0" />
          <span class="flex-1">用户管理</span>
        </RouterLink>
      </nav>

      <!-- Node Rail (Desktop) -->
      <div class="mt-auto hidden lg:grid lg:gap-2.5 lg:border-t lg:border-[var(--border-soft)] lg:pt-3.5">
        <div class="flex items-baseline justify-between px-1">
          <span class="mono text-[10.5px] font-semibold tracking-[0.1em] text-[var(--muted)] uppercase">
            算力节点
          </span>
          <span
            class="mono text-[11px]"
            :class="
              nodeSummary.offline > 0
                ? 'font-semibold text-red-300'
                : nodeSummary.maintenance > 0
                  ? 'text-amber-300'
                  : 'text-[var(--muted)]'
            "
          >
            {{ nodeSummary.online }}/{{ nodeSummary.total }} 在线
          </span>
        </div>

        <div class="grid gap-1">
          <button
            v-for="no in sortedNodes"
            :key="no.node.id"
            type="button"
            :title="nodeRailTitle(no)"
            class="grid w-full grid-cols-[12px_minmax(0,1fr)_auto] items-center gap-x-2 gap-y-1 rounded-lg border px-2.5 py-2 text-left transition-colors"
            :class="[
              getNodeStatusMeta(no).isAlert
                ? route.name === 'workbench' && cluster.selectedScope === no.node.id
                  ? 'border-red-500/55 bg-red-500/12 text-[var(--fg)]'
                  : 'border-red-500/25 bg-red-500/[0.05] text-[var(--fg-2)] hover:border-red-500/45 hover:bg-red-500/10'
                : route.name === 'workbench' && cluster.selectedScope === no.node.id
                  ? 'border-[#7042B3]/45 bg-[#7042B3]/14 text-[var(--accent-ink)]'
                  : 'border-transparent bg-transparent text-[var(--fg-2)] hover:bg-[var(--surface-2)] hover:text-[var(--fg)]',
            ]"
            @click="selectNodeScope(no.node.id)"
          >
            <WifiOff
              v-if="getNodeStatusMeta(no).kind === 'offline'"
              :size="12"
              class="shrink-0 text-red-400"
              aria-hidden="true"
            />
            <span
              v-else
              class="h-2 w-2 justify-self-center rounded-full"
              :class="getNodeStatusMeta(no).dotClass"
            />
            <span class="min-w-0 truncate">
              <span class="mono block truncate text-[12.5px] font-medium leading-tight">
                {{ no.node.display_name || no.node.id }}
              </span>
              <span class="mono block truncate text-[10.5px] text-[var(--muted)]">
                {{ accelDisplay(no.hardware?.accelerator || no.node.accelerator) }} ·
                {{ no.hardware?.cards.length || no.node.gpu_count }} 卡
                <template v-if="getNodeStatusMeta(no).isOffline && no.hardware">
                  · 缓存 {{ nodeVramPct(no) }}%
                </template>
              </span>
            </span>
            <span
              v-if="getNodeStatusMeta(no).kind === 'offline'"
              class="mono rounded border border-red-500/45 bg-red-500/14 px-1.5 py-px text-[10px] font-semibold text-red-300"
            >
              离线
            </span>
            <span
              v-else-if="getNodeStatusMeta(no).kind === 'maintenance'"
              class="mono rounded border border-amber-500/40 bg-amber-500/14 px-1.5 py-px text-[10px] text-amber-300"
            >
              维护
            </span>
            <span
              v-else-if="getNodeStatusMeta(no).kind === 'uninstalled'"
              class="mono rounded border border-[var(--border)] bg-[var(--surface-2)] px-1.5 py-px text-[10px] text-[var(--muted)]"
            >
              {{ getNodeStatusMeta(no).label }}
            </span>
            <span v-else class="mono text-[11px] text-[var(--muted)]">
              {{ nodeVramPct(no) }}%
            </span>
            <span class="alcor-bar col-span-full h-1.5">
              <span
                class="alcor-bar-fill"
                :class="{
                  'alcor-bar-fill-stale': getNodeStatusMeta(no).isOffline,
                  'bg-[var(--danger)]': !getNodeStatusMeta(no).isOffline && nodeVramPct(no) >= 95,
                  'bg-[var(--warn)]': !getNodeStatusMeta(no).isOffline && nodeVramPct(no) >= 85 && nodeVramPct(no) < 95,
                  'bg-[var(--meter)]': !getNodeStatusMeta(no).isOffline && nodeVramPct(no) < 85,
                }"
                :style="{ width: `${nodeVramPct(no)}%` }"
              />
            </span>
          </button>

          <p v-if="cluster.nodes.length === 0" class="px-2 py-2 text-xs text-[var(--muted)]">
            暂无注册节点
          </p>
        </div>

        <p class="border-t border-[var(--border-soft)] px-1 pt-2 text-[11px] text-[var(--muted)]">
          共 <span class="mono text-[var(--fg-2)]">{{ clusterStats.cards }}</span> 张加速卡 · 已用
          <span class="mono text-[var(--fg-2)]">{{ mibToGiB(clusterStats.usedMiB, 0) }}</span> /
          <span class="mono">{{ mibToGiB(clusterStats.totalMiB, 0) }}</span> GiB
          <span v-if="nodeSummary.offline > 0" class="mt-0.5 block text-[10.5px] text-red-300">
            含 {{ nodeSummary.offline }} 台离线节点缓存
          </span>
        </p>

        <!-- Download Deploy Skill -->
        <a
          href="/api/v1/skills/alcorops-model-deploy.zip"
          download="alcorops-model-deploy.zip"
          class="flex items-center gap-2.5 rounded-xl border border-[var(--border)] bg-[var(--surface)] px-3 py-2.5 text-left no-underline transition-colors hover:border-[#7042B3]/60 hover:bg-[var(--surface-2)]"
        >
          <span class="grid h-7 w-7 shrink-0 place-items-center rounded-lg bg-[#7042B3]/18 text-[var(--accent-ink)]">
            <Download :size="14" />
          </span>
          <span class="min-w-0 flex-1">
            <span class="block text-[12.5px] font-medium text-[var(--fg)]">下载部署 Skill</span>
            <span class="mono block truncate text-[10.5px] text-[var(--muted)]">alcorops-model-deploy.zip</span>
          </span>
        </a>

        <!-- User Footer -->
        <div class="flex items-center justify-between gap-2 rounded-xl border border-[var(--border-soft)] bg-[var(--surface)] px-2.5 py-2">
          <div class="min-w-0 flex-1">
            <div class="flex items-center gap-1.5">
              <ShieldCheck :size="13" class="shrink-0 text-[var(--accent-ink)]" />
              <span class="mono truncate text-[12.5px] font-medium text-[var(--fg)]">
                {{ auth.user?.username || '-' }}
              </span>
            </div>
            <span class="mono block pl-[19px] text-[10.5px] uppercase text-[var(--muted)]">
              {{ auth.user?.role || 'viewer' }}
            </span>
          </div>
          <div class="flex items-center gap-1">
            <button
              type="button"
              class="grid h-7 w-7 shrink-0 place-items-center rounded-lg text-[var(--muted)] transition-colors hover:bg-[var(--surface-3)] hover:text-[var(--fg)]"
              title="修改密码"
              aria-label="修改密码"
              @click="openPwdModal"
            >
              <KeyRound :size="14" />
            </button>
            <button
              type="button"
              class="grid h-7 w-7 shrink-0 place-items-center rounded-lg text-[var(--muted)] transition-colors hover:bg-[var(--surface-3)] hover:text-[var(--fg)]"
              title="退出登录"
              aria-label="退出登录"
              @click="handleLogout"
            >
              <LogOut :size="14" />
            </button>
          </div>
        </div>
      </div>

      <!-- Mobile Skill + Logout quick action -->
      <div class="ml-auto flex shrink-0 items-center gap-1.5 lg:hidden">
        <a
          href="/api/v1/skills/alcorops-model-deploy.zip"
          download="alcorops-model-deploy.zip"
          class="inline-flex h-8 items-center gap-1.5 rounded-lg border border-[var(--border)] bg-[var(--surface)] px-2.5 text-xs font-medium text-[var(--fg-2)] no-underline"
        >
          <Download :size="13" />
          <span>Skill</span>
        </a>
        <button
          type="button"
          class="grid h-8 w-8 place-items-center rounded-lg border border-[var(--border)] text-[var(--muted)]"
          title="修改密码"
          aria-label="修改密码"
          @click="openPwdModal"
        >
          <KeyRound :size="14" />
        </button>
        <button
          type="button"
          class="grid h-8 w-8 place-items-center rounded-lg border border-[var(--border)] text-[var(--muted)]"
          title="退出登录"
          @click="handleLogout"
        >
          <LogOut :size="14" />
        </button>
      </div>
    </aside>

    <!-- Main Column -->
    <div class="flex min-w-0 flex-col">
      <header
        class="sticky top-0 z-20 flex items-center justify-between gap-4 border-b border-[var(--border-soft)] bg-[var(--bg)]/95 px-4 py-2.5 backdrop-blur-sm sm:px-7"
      >
        <div class="mono flex items-center gap-1.5 text-xs tracking-wide text-[var(--muted)]">
          <strong class="font-medium text-[var(--fg-2)]">{{ props.crumbSection }}</strong>
          <template v-if="props.crumbDetail">
            <span class="text-[var(--border-strong)]">/</span>
            <span>{{ props.crumbDetail }}</span>
          </template>
        </div>

        <div class="flex items-center gap-2 sm:gap-2.5">
          <button
            v-if="props.showSync && cluster.overview && nodeSummary.total > 0 && nodeSummary.offline > 0"
            type="button"
            class="inline-flex items-center gap-1.5 rounded-full border border-red-500/45 bg-red-500/12 px-2.5 py-1 text-[11px] font-semibold text-red-300 transition-colors hover:border-red-500/65 hover:bg-red-500/18"
            :title="auth.isAdmin ? '前往节点管理排查离线节点' : '查看离线节点'"
            @click="handleOfflinePillClick"
          >
            <WifiOff :size="12" class="shrink-0" aria-hidden="true" />
            <span class="mono whitespace-nowrap">
              {{
                nodeSummary.online === 0
                  ? `0/${nodeSummary.total} 节点在线`
                  : `${nodeSummary.online}/${nodeSummary.total} 在线 · ${nodeSummary.offline} 离线`
              }}
            </span>
          </button>
          <span
            v-else-if="props.showSync && cluster.overview && nodeSummary.total > 0"
            class="hidden items-center gap-1.5 rounded-full border border-[var(--border-soft)] bg-[var(--surface)] px-2.5 py-1 text-[11px] sm:inline-flex"
            title="集群算力节点在线状态"
          >
            <span
              class="h-1.5 w-1.5 rounded-full"
              :class="
                nodeSummary.maintenance > 0
                  ? 'bg-amber-400'
                  : nodeSummary.online > 0
                    ? 'bg-emerald-400'
                    : 'border border-[var(--muted)]'
              "
            />
            <span class="mono text-[var(--fg-2)]">
              {{ nodeSummary.online }}/{{ nodeSummary.total }} 节点在线
            </span>
          </span>

          <span
            v-if="props.showSync"
            class="inline-flex items-center gap-1.5 rounded-full border border-[var(--border-soft)] bg-[var(--surface)] px-2.5 py-1 text-[11px]"
            title="浏览器与控制面的 SSE 推送连接状态（不代表算力节点在线）"
          >
            <span
              class="h-1.5 w-1.5 rounded-full"
              :class="{
                'bg-emerald-400 dot-live-ring': cluster.sseState === 'live' && nodeSummary.offline === 0,
                'bg-emerald-400/65': cluster.sseState === 'live' && nodeSummary.offline > 0,
                'bg-amber-400 dot-pulse': cluster.sseState === 'connecting' || cluster.sseState === 'reconnecting',
                'bg-[var(--muted)]': cluster.sseState === 'disconnected',
              }"
            />
            <span class="text-[var(--muted)]">
              {{
                cluster.sseState === 'live'
                  ? '控制面已连'
                  : cluster.sseState === 'reconnecting'
                    ? '重连中'
                    : cluster.sseState === 'connecting'
                      ? '连接中'
                      : '未连接'
              }}
            </span>
            <span class="mono text-[var(--fg-2)]">
              {{ formatClock(cluster.lastSyncedAt) }}
            </span>
          </span>

          <ThemeToggle />

          <button
            type="button"
            class="grid h-8 w-8 place-items-center rounded-lg border border-[var(--border)] bg-transparent text-[var(--fg-2)] transition-colors hover:border-[var(--border-strong)] hover:bg-[var(--surface-2)] hover:text-[var(--fg)]"
            title="立即同步状态"
            aria-label="立即同步状态"
            @click="handleRefresh"
          >
            <RefreshCw :size="15" :class="{ 'animate-spin': cluster.refreshing }" />
          </button>
        </div>
      </header>

      <!-- Global Abnormal-Offline Alert Bar -->
      <div
        v-if="showGlobalOfflineBanner"
        role="alert"
        class="border-b border-red-500/35 bg-red-500/10 px-4 py-2 text-xs text-red-300 sm:px-7"
      >
        <div class="mx-auto flex w-full max-w-[1280px] flex-wrap items-center justify-between gap-x-4 gap-y-2">
          <div class="flex min-w-0 items-center gap-2">
            <WifiOff :size="14" class="shrink-0 text-red-400" aria-hidden="true" />
            <p class="min-w-0 leading-snug">
              <template v-if="singleOfflineAlert">
                算力节点
                <strong class="font-semibold text-[var(--fg)]">{{ nodeDisplayName(singleOfflineAlert) }}</strong>
                <template v-if="nodeOfflineDuration(singleOfflineAlert, cluster.nowMs)">
                  已离线
                  <strong class="mono font-semibold">{{ nodeOfflineDuration(singleOfflineAlert, cluster.nowMs) }}</strong>
                  <span class="mono ml-1 text-[11px] opacity-85">（最后上报 {{ nodeLastSeenLabel(singleOfflineAlert) }}）</span>
                </template>
                <template v-else>
                  当前离线（尚未上报心跳）
                </template>
              </template>
              <template v-else>
                <strong class="font-semibold text-[var(--fg)]">{{ cluster.alertOfflineCount }} 台算力节点异常离线</strong>：
                <span>{{ multiOfflineNames }}</span>，离线节点的监控与服务状态均为断联前缓存。
              </template>
            </p>
          </div>

          <div class="flex shrink-0 items-center gap-2">
            <button
              v-if="singleOfflineAlert && !(route.name === 'workbench' && cluster.selectedScope === singleOfflineAlert.node.id)"
              type="button"
              class="inline-flex h-7 items-center rounded-md border border-red-500/40 bg-[var(--surface)]/75 px-2.5 text-[11.5px] font-medium text-red-300 transition-colors hover:border-red-500/65 hover:bg-red-500/15"
              @click="selectNodeScope(singleOfflineAlert.node.id)"
            >
              查看节点
            </button>
            <RouterLink
              v-if="auth.isAdmin && route.name !== 'nodes'"
              to="/nodes"
              class="inline-flex h-7 items-center rounded-md border border-red-500/45 bg-red-500/16 px-2.5 text-[11.5px] font-semibold text-red-300 no-underline transition-colors hover:border-red-500/70 hover:bg-red-500/24"
            >
              前往节点管理
            </RouterLink>
            <button
              v-if="!allNodesUnreachable"
              type="button"
              class="grid h-6 w-6 place-items-center rounded text-red-300/80 transition-colors hover:bg-red-500/15 hover:text-red-300"
              title="本次会话暂时收起（有新节点离线时将再次提示）"
              aria-label="暂时收起离线提醒"
              @click="cluster.dismissOfflineBanner()"
            >
              <X :size="13" />
            </button>
          </div>
        </div>
      </div>

      <main class="mx-auto flex w-full max-w-[1280px] flex-1 flex-col gap-6 px-4 pt-6 pb-14 sm:px-7">
        <slot />
      </main>
    </div>

    <!-- Self-Service Change Password Modal -->
    <Teleport to="body">
      <Transition name="modal-fade">
        <div
          v-if="pwdModalOpen"
          class="fixed inset-0 z-[75] flex items-center justify-center bg-[var(--scrim)] p-4"
          @click.self="closePwdModal"
        >
          <form
            class="modal-panel w-full max-w-[400px] space-y-4 rounded-2xl border border-[var(--border)] bg-[var(--bg-elev)] p-5"
            @submit.prevent="handleChangePassword"
          >
            <div class="flex items-center justify-between">
              <h3 class="text-base font-semibold">修改密码 · {{ auth.user?.username }}</h3>
              <button
                type="button"
                class="text-[var(--muted)] hover:text-[var(--fg)]"
                :disabled="pwdBusy"
                @click="closePwdModal"
              >
                <X :size="16" />
              </button>
            </div>
            <div class="space-y-3">
              <div class="space-y-1">
                <label class="block text-xs font-medium text-[var(--fg-2)]">当前密码</label>
                <input
                  v-model="pwdForm.oldPassword"
                  type="password"
                  required
                  autocomplete="current-password"
                  class="h-9 w-full rounded-lg border border-[var(--border)] bg-[var(--field)] px-3 text-xs"
                />
              </div>
              <div class="space-y-1">
                <label class="block text-xs font-medium text-[var(--fg-2)]">新密码（≥6位）</label>
                <input
                  v-model="pwdForm.newPassword"
                  type="password"
                  required
                  minlength="6"
                  autocomplete="new-password"
                  class="h-9 w-full rounded-lg border border-[var(--border)] bg-[var(--field)] px-3 text-xs"
                />
              </div>
              <div class="space-y-1">
                <label class="block text-xs font-medium text-[var(--fg-2)]">确认新密码</label>
                <input
                  v-model="pwdForm.confirmPassword"
                  type="password"
                  required
                  minlength="6"
                  autocomplete="new-password"
                  class="h-9 w-full rounded-lg border border-[var(--border)] bg-[var(--field)] px-3 text-xs"
                />
              </div>
            </div>
            <div class="flex justify-end gap-2 pt-1">
              <button
                type="button"
                class="h-9 rounded-lg border border-[var(--border)] px-3.5 text-xs"
                :disabled="pwdBusy"
                @click="closePwdModal"
              >
                取消
              </button>
              <button
                type="submit"
                class="h-9 rounded-lg bg-[var(--accent-fill)] px-4 text-xs font-semibold text-white disabled:opacity-50"
                :disabled="pwdBusy"
              >
                {{ pwdBusy ? '保存中…' : '确认修改' }}
              </button>
            </div>
          </form>
        </div>
      </Transition>
    </Teleport>
  </div>
</template>
