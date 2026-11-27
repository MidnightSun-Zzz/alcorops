<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import {
  AlertTriangle,
  Copy,
  History,
  Layers,
  OctagonX,
  Play,
  Plus,
  RotateCcw,
  RotateCw,
  Settings2,
  Square,
  Wrench,
  X,
} from 'lucide-vue-next'
import * as api from '@/api/client'
import type { AppSummary, InstanceActionType, InstanceSummary, RevisionInfo } from '@/api/types'
import { useAuthStore } from '@/stores/auth'
import { useClusterStore } from '@/stores/cluster'
import { useToastStore } from '@/stores/toast'
import { copyText, formatDateTime, formatDeviceLabel, healthMeta, instanceStatusMeta } from '@/utils/format'
import LogViewer from './LogViewer.vue'
import ConfirmDialog from './ConfirmDialog.vue'

const props = defineProps<{
  open: boolean
  nodeId: string
  appId: string
  instanceId: string
}>()

const emit = defineEmits<{
  close: []
  openConfig: [payload: { nodeId: string; app: AppSummary; instance: InstanceSummary }]
  openAddInstance: [payload: { nodeId: string; app: AppSummary }]
  confirmAction: [payload: { nodeId: string; app: AppSummary; instance: InstanceSummary; action: InstanceActionType; force?: boolean }]
}>()

const auth = useAuthStore()
const cluster = useClusterStore()
const toast = useToastStore()

const activeTab = ref<'overview' | 'revisions'>('overview')
const showMaskedEnv = ref(false)
const revisions = ref<RevisionInfo[]>([])
const loadingRevisions = ref(false)
const rollbackTarget = ref<string | null>(null)
const rollingBack = ref(false)
const togglingMulti = ref(false)
const settingsError = ref('')

const liveTarget = computed(() => cluster.findInstance(props.nodeId, props.appId, props.instanceId))
const app = computed(() => liveTarget.value?.app ?? null)
const instance = computed(() => liveTarget.value?.instance ?? null)

const hasDrift = computed(() =>
  (instance.value?.drift ?? []).some((d) => d !== 'legacy-container'),
)

const isLegacy = computed(() => Boolean(instance.value && !instance.value.managed && instance.value.status === 'running'))

const containerNames = computed(() => (instance.value?.containers ?? []).map((c) => c.name))

const opsCommands = computed(() => {
  if (!instance.value || !app.value) return []
  const primary = instance.value.containers?.[0]?.name || instance.value.project
  const cmds: { label: string; cmd: string }[] = [
    { label: '查看实时日志', cmd: `docker logs -f --tail 200 ${primary}` },
    { label: 'svcctl 状态检查', cmd: `svcctl status ${instance.value.ref}` },
  ]
  if (instance.value.port && app.value.network?.health_path) {
    cmds.push({
      label: '健康检查 curl',
      cmd: `curl -fsS http://127.0.0.1:${instance.value.port}${app.value.network.health_path}`,
    })
  }
  return cmds
})

const envEntries = computed(() => {
  const raw = instance.value?.env_masked ?? {}
  return Object.entries(raw).sort(([a], [b]) => a.localeCompare(b))
})

async function copyCmd(label: string, cmd: string) {
  const ok = await copyText(cmd)
  toast.push(ok ? 'success' : 'error', ok ? `已复制：${label}` : '复制失败')
}

async function fetchRevisions() {
  if (!props.nodeId || !props.appId) return
  loadingRevisions.value = true
  try {
    revisions.value = await api.listRevisions(props.nodeId, props.appId)
  } catch (err) {
    toast.push('error', '加载历史快照失败', err instanceof Error ? err.message : String(err))
  } finally {
    loadingRevisions.value = false
  }
}

async function executeRollback() {
  if (!rollbackTarget.value) return
  rollingBack.value = true
  try {
    const res = await api.rollbackApp(props.nodeId, props.appId, {
      revision: rollbackTarget.value,
      no_wait: true,
    })
    toast.push('success', `已触发回滚 ${props.appId}`, res.message || `目标快照 ${rollbackTarget.value}`)
    rollbackTarget.value = null
    await cluster.refreshNow(false)
    await fetchRevisions()
  } catch (err) {
    toast.push('error', '回滚失败', err instanceof Error ? err.message : String(err))
  } finally {
    rollingBack.value = false
  }
}

const isStopped = computed(() => {
  const st = instance.value?.status
  return st === 'exited' || st === 'not-created' || st === 'stopped'
})

function handleAction(action: InstanceActionType, force = false) {
  if (!app.value || !instance.value) return
  if (action === 'start' || action === 'stop' || action === 'recreate') {
    emit('confirmAction', { nodeId: props.nodeId, app: app.value, instance: instance.value, action, force })
    return
  }
  void cluster.triggerInstanceAction(props.nodeId, app.value.id, instance.value.instance_id, action)
}

async function handleToggleMultiInstance() {
  if (!app.value || togglingMulti.value) return
  settingsError.value = ''
  togglingMulti.value = true
  const nextVal = !app.value.multi_instance
  try {
    const resp = await api.updateAppSettings(props.nodeId, app.value.id, {
      multi_instance: nextVal,
    })
    toast.push(
      'success',
      resp.multi_instance ? `已开启 ${app.value.id} 多实例模式` : `已关闭 ${app.value.id} 多实例模式`,
      resp.multi_instance ? '现已解锁「+ 新增实例」扩容入口' : '',
    )
    await cluster.refreshNow(false)
  } catch (err) {
    const msg = err instanceof Error ? err.message : String(err)
    settingsError.value = msg
    toast.push('error', '切换多实例模式失败', msg, 6000)
  } finally {
    togglingMulti.value = false
  }
}

function onKeydown(e: KeyboardEvent) {
  if (e.key === 'Escape' && props.open && !rollbackTarget.value) {
    emit('close')
  }
}

watch(
  () => [props.open, props.nodeId, props.appId, props.instanceId],
  ([isOpen]) => {
    if (isOpen) {
      activeTab.value = 'overview'
      settingsError.value = ''
      window.addEventListener('keydown', onKeydown)
      document.body.style.overflow = 'hidden'
      void fetchRevisions()
    } else {
      window.removeEventListener('keydown', onKeydown)
      document.body.style.overflow = ''
    }
  },
)

watch(activeTab, (tab) => {
  if (tab === 'revisions' && props.open) {
    void fetchRevisions()
  }
})

onBeforeUnmount(() => {
  window.removeEventListener('keydown', onKeydown)
  document.body.style.overflow = ''
})
</script>

<template>
  <Teleport to="body">
    <Transition name="drawer-scrim">
      <div
        v-if="open"
        class="fixed inset-0 z-50 bg-black/60 backdrop-blur-[1px]"
        @click="emit('close')"
      />
    </Transition>

    <Transition name="drawer-slide">
      <aside
        v-if="open"
        class="fixed top-0 right-0 z-[55] flex h-dvh w-full max-w-[680px] flex-col border-l border-[var(--border)] bg-[var(--bg-elev)] shadow-[-24px_0_60px_rgba(0,0,0,0.55)]"
        role="dialog"
        aria-modal="true"
        aria-label="服务实例详情"
      >
        <!-- Drawer Head -->
        <div class="flex items-start justify-between gap-4 border-b border-[var(--border)] px-5 py-4">
          <div class="min-w-0 space-y-1">
            <p class="mono text-[10.5px] font-semibold tracking-[0.12em] text-[var(--muted)] uppercase">
              服务实例详情 · {{ nodeId }}
            </p>
            <h2 class="truncate text-[19px] font-semibold tracking-tight text-[var(--fg)]">
              {{ app?.name || appId }}
              <span class="mono ml-1 text-sm font-normal text-[var(--muted)]">#{{ instanceId }}</span>
            </h2>
            <p v-if="instance && app" class="mono truncate text-xs text-[var(--muted)]">
              {{ instance.ref }} · {{ app.runtime }} · {{ instance.port ? `:${instance.port}` : '无端口' }} ·
              {{ formatDeviceLabel(instance.devices, app.accelerator?.type) }}
            </p>
          </div>

          <button
            type="button"
            class="grid h-8 w-8 shrink-0 place-items-center rounded-lg border border-[var(--border)] text-[var(--fg-2)] transition-colors hover:border-[var(--border-strong)] hover:bg-[var(--surface-2)] hover:text-[var(--fg)]"
            aria-label="关闭抽屉"
            @click="emit('close')"
          >
            <X :size="16" />
          </button>
        </div>

        <!-- Tabs -->
        <div class="flex items-center gap-1 border-b border-[var(--border-soft)] bg-[var(--surface)]/60 px-5 py-2">
          <button
            type="button"
            class="h-8 rounded-lg px-3 text-[13px] font-medium transition-colors"
            :class="
              activeTab === 'overview'
                ? 'bg-[#1565BF]/20 text-[var(--accent-ink)]'
                : 'text-[var(--muted)] hover:bg-[var(--surface-2)] hover:text-[var(--fg)]'
            "
            @click="activeTab = 'overview'"
          >
            概览与实时日志
          </button>
          <button
            type="button"
            class="inline-flex h-8 items-center gap-1.5 rounded-lg px-3 text-[13px] font-medium transition-colors"
            :class="
              activeTab === 'revisions'
                ? 'bg-[#1565BF]/20 text-[var(--accent-ink)]'
                : 'text-[var(--muted)] hover:bg-[var(--surface-2)] hover:text-[var(--fg)]'
            "
            @click="activeTab = 'revisions'"
          >
            <History :size="14" />
            <span>历史快照 ({{ revisions.length }})</span>
          </button>
        </div>

        <!-- Drawer Body -->
        <div v-if="instance && app" class="flex-1 space-y-5 overflow-y-auto p-5">
          <!-- Tab 1: Overview & SSE Logs -->
          <template v-if="activeTab === 'overview'">
            <!-- Quick Actions -->
            <div v-if="auth.canOperate" class="flex flex-wrap items-center gap-2">
              <button
                type="button"
                class="inline-flex h-8 items-center gap-1.5 rounded-lg border border-[var(--border)] px-3 text-xs font-medium text-[var(--fg-2)] transition-colors hover:border-[var(--border-strong)] hover:bg-[var(--surface-2)] hover:text-[var(--fg)]"
                @click="emit('openConfig', { nodeId, app, instance })"
              >
                <Settings2 :size="14" />
                <span>编辑配置</span>
              </button>

              <button
                v-if="app.multi_instance"
                type="button"
                class="inline-flex h-8 items-center gap-1.5 rounded-lg border border-[#1565BF]/45 bg-[#1565BF]/14 px-3 text-xs font-medium text-[var(--accent-ink)] transition-colors hover:bg-[#1565BF]/24"
                @click="emit('openAddInstance', { nodeId, app })"
              >
                <Plus :size="14" />
                <span>新增实例</span>
              </button>

              <button
                v-if="isStopped"
                type="button"
                class="inline-flex h-8 items-center gap-1.5 rounded-lg border border-white/15 bg-[var(--accent-fill)] px-3 text-xs font-semibold text-white hover:bg-[#1d72d3]"
                @click="handleAction('start')"
              >
                <Play :size="13" />
                <span>启动实例</span>
              </button>

              <template v-else>
                <button
                  type="button"
                  class="inline-flex h-8 items-center gap-1.5 rounded-lg border border-[var(--border)] px-3 text-xs font-medium text-[var(--fg-2)] hover:bg-[var(--surface-2)]"
                  @click="handleAction('restart')"
                >
                  <RotateCw :size="13" />
                  <span>重启</span>
                </button>
                <button
                  type="button"
                  class="inline-flex h-8 items-center gap-1.5 rounded-lg border border-[var(--border)] px-3 text-xs font-medium text-[var(--fg-2)] hover:bg-[var(--surface-2)] disabled:opacity-40"
                  :disabled="!instance.managed"
                  @click="handleAction('recreate')"
                >
                  <Wrench :size="13" />
                  <span>强制重建</span>
                </button>
                <button
                  type="button"
                  class="inline-flex h-8 items-center gap-1.5 rounded-lg border border-red-500/40 px-3 text-xs font-medium text-red-400 hover:bg-red-500/12 disabled:opacity-40"
                  :disabled="!instance.managed"
                  @click="handleAction('stop', false)"
                >
                  <Square :size="12" />
                  <span>停止实例</span>
                </button>
                <button
                  type="button"
                  class="inline-flex h-8 items-center gap-1.5 rounded-lg border border-red-500/55 bg-red-500/15 px-3 text-xs font-semibold text-red-300 hover:bg-red-500/25 disabled:opacity-40"
                  :disabled="!instance.managed"
                  :title="instance.managed ? '立即发送 SIGKILL 强制终止容器并释放显存' : '老业务 legacy 容器受保护，禁止直接停止'"
                  @click="handleAction('stop', true)"
                >
                  <OctagonX :size="13" />
                  <span>强制停止</span>
                </button>
              </template>
            </div>

            <!-- Pending Drift Banner -->
            <div
              v-if="hasDrift"
              class="space-y-2.5 rounded-xl border border-amber-500/45 bg-amber-500/10 p-3.5"
            >
              <div class="flex items-center gap-2 text-[13px] font-semibold text-amber-300">
                <AlertTriangle :size="15" />
                <span>检测到配置漂移（待重建生效）</span>
              </div>
              <div class="flex flex-wrap gap-1.5">
                <span
                  v-for="d in instance.drift"
                  :key="d"
                  class="mono rounded border border-amber-500/35 bg-black/25 px-2 py-0.5 text-[11px] text-amber-200"
                >
                  {{ d }}
                </span>
              </div>
              <div v-if="auth.canOperate && instance.managed" class="flex items-center gap-3 pt-0.5">
                <button
                  type="button"
                  class="inline-flex h-8 items-center gap-1.5 rounded-lg bg-amber-500 px-3 text-xs font-semibold text-black transition-colors hover:bg-amber-400"
                  @click="handleAction('recreate')"
                >
                  <Wrench :size="13" />
                  <span>立即重建生效</span>
                </button>
                <span class="text-xs text-amber-200/80">将基于最新 .env 与 compose.yaml 执行 --pull never 重建</span>
              </div>
            </div>

            <!-- Legacy container info banner -->
            <div
              v-else-if="isLegacy"
              class="rounded-xl border border-amber-500/35 bg-amber-500/8 px-3.5 py-2.5 text-xs leading-relaxed text-amber-200/90"
            >
              当前实例运行着平台外启动的 <span class="mono font-semibold">(legacy)</span> 容器，AlcorOps 已自动锁定停止/重建操作，避免意外中断现网业务。
            </div>

            <!-- Multi-Instance Toggle Card -->
            <div class="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-[var(--border)] bg-[var(--surface)] px-3.5 py-2.5">
              <div class="min-w-0 flex-1 space-y-0.5">
                <div class="flex items-center gap-2 text-xs font-semibold text-[var(--fg)]">
                  <Layers :size="14" class="text-[var(--accent-ink)]" />
                  <span>多实例模式（<span class="mono">service.yaml · multi_instance</span>）</span>
                  <span
                    class="mono rounded-full border px-2 py-0.5 text-[10px]"
                    :class="app.multi_instance ? 'border-emerald-500/35 bg-emerald-500/12 text-emerald-300' : 'border-[var(--border)] bg-[var(--surface-2)] text-[var(--muted)]'"
                  >
                    {{ app.multi_instance ? '已开启' : '单实例' }}
                  </span>
                </div>
                <p class="text-[11px] text-[var(--muted)]">
                  开启前自动校验 <span class="mono">compose.yaml</span> 已参数化 <span class="mono">${COMPOSE_PROJECT_NAME}</span> 与端口变量，免 SSH 解锁「+ 新增实例」。
                </p>
                <p v-if="settingsError" class="text-[11px] text-red-300">{{ settingsError }}</p>
              </div>
              <button
                v-if="auth.canOperate"
                type="button"
                class="h-8 shrink-0 rounded-lg border px-3 text-xs font-medium transition-colors disabled:opacity-50"
                :class="
                  app.multi_instance
                    ? 'border-[var(--border)] bg-[var(--surface-2)] text-[var(--fg-2)] hover:border-amber-500/50 hover:text-amber-200'
                    : 'border-[#1565BF]/55 bg-[#1565BF]/18 text-[var(--accent-ink)] hover:bg-[#1565BF]/30'
                "
                :disabled="togglingMulti"
                @click="handleToggleMultiInstance"
              >
                {{ togglingMulti ? '更新中…' : app.multi_instance ? '切回单实例' : '开启多实例' }}
              </button>
            </div>

            <!-- Real-time SSE Log Stream -->
            <section class="space-y-2">
              <h3 class="mono text-[10.5px] font-semibold tracking-[0.1em] text-[var(--muted)] uppercase">
                实时容器日志（SSE）
              </h3>
              <LogViewer
                :node-id="nodeId"
                :app-id="appId"
                :instance-id="instanceId"
                :container-names="containerNames"
              />
            </section>

            <!-- Container Breakdown -->
            <section class="space-y-2">
              <h3 class="mono text-[10.5px] font-semibold tracking-[0.1em] text-[var(--muted)] uppercase">
                容器明细 ({{ instance.containers.length }})
              </h3>
              <div class="divide-y divide-[var(--border-soft)] overflow-hidden rounded-xl border border-[var(--border)] bg-[var(--surface)]">
                <div
                  v-for="c in instance.containers"
                  :key="c.name"
                  class="space-y-1.5 px-3.5 py-3"
                >
                  <div class="flex flex-wrap items-center justify-between gap-2">
                    <div class="flex items-center gap-2 min-w-0">
                      <span class="mono truncate text-[13px] font-semibold text-[var(--fg)]">{{ c.name }}</span>
                      <span class="mono rounded border border-[var(--border)] bg-[var(--surface-2)] px-1.5 py-0.5 text-[10px] text-[var(--muted)]">
                        {{ c.role }} / {{ c.compose_service }}
                      </span>
                      <span
                        v-if="!c.managed && c.status === 'running'"
                        class="mono rounded border border-dashed border-amber-500/40 px-1.5 py-0.5 text-[10px] text-amber-300"
                      >
                        legacy
                      </span>
                    </div>

                    <div class="mono flex items-center gap-2 text-[11px]">
                      <span
                        :class="{
                          'text-emerald-400': instanceStatusMeta(c.status).tone === 'running',
                          'text-amber-300': instanceStatusMeta(c.status).tone === 'pending',
                          'text-red-400': instanceStatusMeta(c.status).tone === 'error',
                          'text-[var(--muted)]': instanceStatusMeta(c.status).tone === 'stopped',
                        }"
                      >
                        {{ c.status }}
                      </span>
                      <span v-if="c.status === 'running' && healthMeta(c.health).tone !== 'none'" class="text-[var(--muted)]">
                        · {{ c.health }}
                      </span>
                      <span v-if="c.uptime && c.uptime !== '-'" class="text-[var(--muted)]">
                        · {{ c.uptime }}
                      </span>
                    </div>
                  </div>

                  <p v-if="c.image" class="mono truncate text-[11px] text-[var(--muted)]">
                    镜像：{{ c.image }}
                  </p>
                  <p v-if="c.oom_killed || (c.exit_code && c.exit_code !== 0)" class="mono text-[11px] text-red-300">
                    exit_code={{ c.exit_code }}{{ c.oom_killed ? ' · OOMKilled' : '' }}
                  </p>
                  <p v-if="c.last_health_log" class="mono rounded bg-black/35 p-2 text-[11px] text-[var(--fg-2)] break-all">
                    {{ c.last_health_log }}
                  </p>
                </div>
              </div>
            </section>

            <!-- Common Ops Commands -->
            <section class="space-y-2">
              <h3 class="mono text-[10.5px] font-semibold tracking-[0.1em] text-[var(--muted)] uppercase">
                常用运维命令
              </h3>
              <div class="grid gap-2">
                <div
                  v-for="item in opsCommands"
                  :key="item.label"
                  class="flex items-center gap-2 rounded-lg border border-[var(--border)] bg-[#08080A] px-3 py-2"
                >
                  <div class="min-w-0 flex-1">
                    <span class="block text-[10.5px] text-[var(--muted)]">{{ item.label }}</span>
                    <code class="mono block overflow-x-auto text-xs text-[var(--fg-2)] whitespace-nowrap">{{ item.cmd }}</code>
                  </div>
                  <button
                    type="button"
                    class="grid h-7 w-7 shrink-0 place-items-center rounded-md text-[var(--muted)] transition-colors hover:bg-[var(--surface-3)] hover:text-[var(--fg)]"
                    :title="`复制${item.label}`"
                    @click="copyCmd(item.label, item.cmd)"
                  >
                    <Copy :size="14" />
                  </button>
                </div>
              </div>
            </section>

            <!-- Masked Env -->
            <section class="space-y-2">
              <button
                type="button"
                class="mono text-[11px] font-medium text-[var(--accent-ink)] hover:underline"
                @click="showMaskedEnv = !showMaskedEnv"
              >
                {{ showMaskedEnv ? '收起当前环境变量（已脱敏）' : `展开当前环境变量（${envEntries.length} 项 · 已脱敏）` }}
              </button>
              <div
                v-if="showMaskedEnv"
                class="divide-y divide-[var(--border-soft)] overflow-hidden rounded-xl border border-[var(--border)] bg-[var(--surface)]"
              >
                <div
                  v-for="[k, v] in envEntries"
                  :key="k"
                  class="grid grid-cols-[170px_minmax(0,1fr)] gap-3 px-3 py-1.5 text-xs"
                >
                  <span class="mono truncate text-[var(--muted)]">{{ k }}</span>
                  <span class="mono break-all text-[var(--fg-2)]">{{ v || '""' }}</span>
                </div>
              </div>
            </section>
          </template>

          <!-- Tab 2: Revisions & Rollback -->
          <template v-else>
            <div class="flex items-center justify-between">
              <p class="text-xs text-[var(--muted)]">
                配置变更或重建前自动归档节点 <span class="mono text-[var(--fg-2)]">.revisions/</span> 快照，回滚将恢复全部实例配置并重建。
              </p>
              <button
                type="button"
                class="inline-flex h-7 items-center gap-1 rounded-md border border-[var(--border)] px-2.5 text-xs text-[var(--fg-2)] hover:bg-[var(--surface-2)]"
                @click="fetchRevisions"
              >
                <RotateCw :size="12" :class="{ 'animate-spin': loadingRevisions }" />
                <span>刷新</span>
              </button>
            </div>

            <div v-if="loadingRevisions" class="py-8 text-center text-sm text-[var(--muted)]">
              加载快照列表…
            </div>

            <div
              v-else-if="revisions.length === 0"
              class="rounded-xl border border-dashed border-[var(--border)] px-4 py-10 text-center text-sm text-[var(--muted)]"
            >
              该服务暂无历史配置快照
            </div>

            <div v-else class="space-y-3">
              <div
                v-for="rev in revisions"
                :key="rev.tag"
                class="space-y-2.5 rounded-xl border border-[var(--border)] bg-[var(--surface)] p-3.5"
              >
                <div class="flex flex-wrap items-center justify-between gap-2">
                  <div class="space-y-0.5">
                    <div class="flex items-center gap-2">
                      <span class="mono text-[13px] font-semibold text-[var(--fg)]">{{ rev.tag }}</span>
                      <span
                        v-if="rev.version"
                        class="mono rounded border border-[var(--border)] bg-[var(--surface-2)] px-1.5 py-0.5 text-[10.5px] text-[var(--fg-2)]"
                      >
                        {{ rev.version }}
                      </span>
                    </div>
                    <p class="mono text-[11px] text-[var(--muted)]">{{ formatDateTime(rev.created_at) }}</p>
                  </div>

                  <button
                    v-if="auth.canOperate"
                    type="button"
                    class="inline-flex h-8 items-center gap-1.5 rounded-lg border border-[var(--border)] bg-[var(--surface-2)] px-2.5 text-xs font-medium text-[var(--fg-2)] transition-colors hover:border-amber-500/50 hover:text-amber-200"
                    @click="rollbackTarget = rev.tag"
                  >
                    <RotateCcw :size="13" />
                    <span>回滚到此版本</span>
                  </button>
                </div>

                <details v-if="rev.env_masked" class="text-xs">
                  <summary class="cursor-pointer text-[var(--accent-ink)] select-none">
                    查看快照配置摘要 ({{ Object.keys(rev.env_masked).length }} 项)
                  </summary>
                  <div class="mono mt-2 max-h-44 overflow-y-auto rounded-lg border border-[var(--border-soft)] bg-[#08080A] p-2.5 text-[11px] text-[var(--fg-2)]">
                    <div v-for="(val, key) in rev.env_masked" :key="key" class="truncate">
                      <span class="text-[var(--muted)]">{{ key }}=</span>{{ val }}
                    </div>
                  </div>
                </details>
              </div>
            </div>
          </template>
        </div>

        <div v-else class="flex flex-1 items-center justify-center p-6 text-sm text-[var(--muted)]">
          未找到实例信息，可能已被删除或节点已离线。
        </div>
      </aside>
    </Transition>

    <ConfirmDialog
      :open="Boolean(rollbackTarget)"
      title="确认回滚服务配置？"
      :message="`将把 ${appId} 的配置回滚至快照 ${rollbackTarget} 并自动保存当前状态为 pre-rollback 快照，随后重建全部实例容器。`"
      confirm-text="确认回滚"
      :danger="true"
      :busy="rollingBack"
      @cancel="rollbackTarget = null"
      @confirm="executeRollback"
    />
  </Teleport>
</template>
