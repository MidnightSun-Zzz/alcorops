<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { ArrowDown, Copy, Eraser, Pause, Play, RotateCw, Search } from 'lucide-vue-next'
import * as api from '@/api/client'
import type { LogEvent } from '@/api/types'
import { useAuthStore } from '@/stores/auth'
import { useToastStore } from '@/stores/toast'
import { copyText, formatDateTime, formatLogTime } from '@/utils/format'

interface LogEntry extends LogEvent {
  id: number
  level: 'error' | 'warn' | 'info'
}

const props = withDefaults(
  defineProps<{
    nodeId: string
    appId: string
    instanceId: string
    containerNames: string[]
    instanceStatus?: string
    nodeOnline?: boolean
  }>(),
  {
    nodeOnline: true,
  },
)

const auth = useAuthStore()
const toast = useToastStore()

const tail = ref(200)
const paused = ref(false)
const autoScroll = ref(true)
const keyword = ref('')
const selectedContainer = ref('all')
const streamStatus = ref<'connecting' | 'live' | 'ended' | 'error' | 'offline'>('connecting')

const shouldFollow = computed(() => {
  if (!props.instanceStatus) return true
  return ['running', 'starting', 'restarting', 'stopping'].includes(props.instanceStatus)
})

const entries = ref<LogEntry[]>([])
const buffered = ref<LogEntry[]>([])
const logBoxRef = ref<HTMLElement | null>(null)

let seq = 1
let sub: api.StreamSubscription | null = null
let resetOnNextOpen = false

const MAX_LINES = 1000

const CONTAINER_COLORS = [
  'text-sky-300 border-sky-500/30 bg-sky-500/10',
  'text-emerald-300 border-emerald-500/30 bg-emerald-500/10',
  'text-violet-300 border-violet-500/30 bg-violet-500/10',
  'text-amber-300 border-amber-500/30 bg-amber-500/10',
]

function detectLevel(line: string, stream: string): 'error' | 'warn' | 'info' {
  const upper = line.toUpperCase()
  if (upper.includes('ERROR') || upper.includes('EXCEPTION') || upper.includes('TRACEBACK') || upper.includes('FATAL')) {
    return 'error'
  }
  if (upper.includes('WARN') || stream === 'stderr') {
    return 'warn'
  }
  return 'info'
}

function containerColor(name: string): string {
  const idx = props.containerNames.indexOf(name)
  return CONTAINER_COLORS[(idx >= 0 ? idx : 0) % CONTAINER_COLORS.length]
}

const filteredEntries = computed(() => {
  const q = keyword.value.trim().toLowerCase()
  return entries.value.filter((item) => {
    if (selectedContainer.value !== 'all' && item.container !== selectedContainer.value) {
      return false
    }
    if (q && !item.line.toLowerCase().includes(q) && !item.container.toLowerCase().includes(q)) {
      return false
    }
    return true
  })
})

function appendEntry(raw: LogEvent) {
  const item: LogEntry = {
    ...raw,
    id: seq++,
    level: detectLevel(raw.line, raw.stream),
  }
  if (paused.value) {
    buffered.value.push(item)
    if (buffered.value.length > MAX_LINES) {
      buffered.value.shift()
    }
    return
  }
  entries.value.push(item)
  if (entries.value.length > MAX_LINES) {
    entries.value.splice(0, entries.value.length - MAX_LINES)
  }
  if (autoScroll.value) {
    void scrollToBottom()
  }
}

async function scrollToBottom() {
  await nextTick()
  const el = logBoxRef.value
  if (el) {
    el.scrollTop = el.scrollHeight
  }
}

function handleScroll() {
  const el = logBoxRef.value
  if (!el) return
  const atBottom = el.scrollHeight - el.scrollTop - el.clientHeight < 28
  autoScroll.value = atBottom
}

function togglePause() {
  paused.value = !paused.value
  if (!paused.value && buffered.value.length > 0) {
    entries.value.push(...buffered.value)
    buffered.value = []
    if (entries.value.length > MAX_LINES) {
      entries.value.splice(0, entries.value.length - MAX_LINES)
    }
    autoScroll.value = true
    void scrollToBottom()
  }
}

function clearLogs() {
  entries.value = []
  buffered.value = []
}

async function copyAllLogs() {
  const text = filteredEntries.value.map((e) => `[${e.container}] ${e.line}`).join('\n')
  if (!text) {
    toast.push('info', '当前无可复制的日志')
    return
  }
  const ok = await copyText(text)
  toast.push(ok ? 'success' : 'error', ok ? `已复制 ${filteredEntries.value.length} 行日志` : '复制失败')
}

function connect(clearEntries = true) {
  disconnect()
  if (!auth.token) return
  if (!props.nodeOnline) {
    if (clearEntries) {
      entries.value = []
      buffered.value = []
    }
    paused.value = false
    streamStatus.value = 'offline'
    return
  }
  if (clearEntries) {
    entries.value = []
    buffered.value = []
  }
  paused.value = false
  resetOnNextOpen = false
  const follow = shouldFollow.value
  streamStatus.value = 'connecting'
  sub = api.subscribeInstanceLogs(
    props.nodeId,
    props.appId,
    props.instanceId,
    { tail: tail.value, follow },
    {
      onOpen: () => {
        if (resetOnNextOpen) {
          entries.value = []
          buffered.value = []
          resetOnNextOpen = false
        }
        if (follow) {
          streamStatus.value = 'live'
        }
      },
      onLog: (evt) => {
        if (follow) {
          streamStatus.value = 'live'
        }
        appendEntry(evt)
      },
      onEnd: () => {
        resetOnNextOpen = false
        streamStatus.value = 'ended'
      },
      onError: () => {
        resetOnNextOpen = true
        streamStatus.value = 'error'
      },
    },
  )
}

function disconnect() {
  if (sub) {
    sub.close()
    sub = null
  }
}

watch(
  () => [props.nodeId, props.appId, props.instanceId, tail.value],
  () => {
    autoScroll.value = true
    paused.value = false
    selectedContainer.value = 'all'
    connect(true)
  },
  { immediate: true },
)

watch(
  () => props.nodeOnline,
  (online, prev) => {
    if (online === prev) return
    if (!online) {
      disconnect()
      streamStatus.value = 'offline'
    } else {
      autoScroll.value = true
      connect(true)
    }
  },
)

watch(shouldFollow, (next, prev) => {
  if (next === prev || !props.nodeOnline) return
  if (next) {
    autoScroll.value = true
    connect(true)
  } else if (streamStatus.value !== 'ended') {
    connect(true)
  }
})

onBeforeUnmount(() => {
  disconnect()
})
</script>

<template>
  <div class="space-y-2.5">
    <!-- Controls -->
    <div class="flex flex-wrap items-center justify-between gap-2">
      <div class="flex items-center gap-2">
        <span class="inline-flex items-center gap-1.5 text-xs text-[var(--muted)]">
          <span
            class="h-1.5 w-1.5 rounded-full"
            :class="{
              'bg-emerald-400 dot-live-ring': streamStatus === 'live' && !paused,
              'bg-amber-400': paused || streamStatus === 'connecting',
              'bg-[var(--muted)]': streamStatus === 'ended',
              'bg-red-400': streamStatus === 'error' || streamStatus === 'offline',
            }"
          />
          <span :class="{ 'text-red-300': streamStatus === 'offline' }">
            {{
              streamStatus === 'offline'
                ? '节点离线（已停止拉取）'
                : paused
                  ? `已暂停 (+${buffered.length})`
                  : streamStatus === 'live'
                    ? '实时流'
                    : streamStatus === 'connecting'
                      ? '连接中…'
                      : streamStatus === 'ended'
                        ? shouldFollow
                          ? '日志流已结束'
                          : '历史日志（已停止）'
                        : '流已断开'
            }}
          </span>
        </span>

        <select
          v-model.number="tail"
          aria-label="初始行数"
          :disabled="!nodeOnline"
          class="mono h-7 rounded-md border border-[var(--border)] bg-[var(--code)] px-2 text-[11.5px] text-[var(--fg-2)] disabled:cursor-not-allowed disabled:opacity-45"
        >
          <option :value="100">tail 100</option>
          <option :value="200">tail 200</option>
          <option :value="500">tail 500</option>
        </select>
      </div>

      <div class="flex items-center gap-1.5">
        <button
          v-if="shouldFollow && streamStatus !== 'ended' && streamStatus !== 'offline'"
          type="button"
          class="inline-flex h-7 items-center gap-1 rounded-md border border-[var(--border)] bg-[var(--surface-2)] px-2 text-[11.5px] text-[var(--fg-2)] transition-colors hover:border-[var(--border-strong)] hover:text-[var(--fg)]"
          @click="togglePause"
        >
          <Play v-if="paused" :size="12" />
          <Pause v-else :size="12" />
          <span>{{ paused ? '继续' : '暂停' }}</span>
        </button>

        <button
          type="button"
          class="inline-flex h-7 items-center gap-1 rounded-md border border-[var(--border)] bg-[var(--surface-2)] px-2 text-[11.5px] text-[var(--fg-2)] transition-colors hover:border-[var(--border-strong)] hover:text-[var(--fg)] disabled:cursor-not-allowed disabled:opacity-40"
          :disabled="!nodeOnline"
          @click="connect(true)"
        >
          <RotateCw :size="12" />
          <span>刷新</span>
        </button>

        <button
          type="button"
          class="inline-flex h-7 items-center gap-1 rounded-md border border-[var(--border)] bg-[var(--surface-2)] px-2 text-[11.5px] text-[var(--fg-2)] transition-colors hover:border-[var(--border-strong)] hover:text-[var(--fg)]"
          @click="clearLogs"
        >
          <Eraser :size="12" />
          <span>清屏</span>
        </button>

        <button
          type="button"
          class="inline-flex h-7 items-center gap-1 rounded-md border border-[var(--border)] bg-[var(--surface-2)] px-2 text-[11.5px] text-[var(--fg-2)] transition-colors hover:border-[var(--border-strong)] hover:text-[var(--fg)]"
          @click="copyAllLogs"
        >
          <Copy :size="12" />
          <span>复制</span>
        </button>
      </div>
    </div>

    <!-- Container tabs & keyword filter -->
    <div class="flex flex-wrap items-center gap-1.5">
      <div v-if="containerNames.length > 1" class="flex flex-wrap items-center gap-1">
        <button
          type="button"
          class="mono h-6 rounded-md border px-2 text-[11px] transition-colors"
          :class="
            selectedContainer === 'all'
              ? 'border-[#7042B3]/60 bg-[#7042B3]/18 text-[var(--accent-ink)]'
              : 'border-[var(--border)] bg-[var(--surface)] text-[var(--muted)] hover:text-[var(--fg)]'
          "
          @click="selectedContainer = 'all'"
        >
          全部容器
        </button>
        <button
          v-for="cname in containerNames"
          :key="cname"
          type="button"
          class="mono h-6 rounded-md border px-2 text-[11px] transition-colors"
          :class="
            selectedContainer === cname
              ? 'border-[#7042B3]/60 bg-[#7042B3]/18 text-[var(--accent-ink)]'
              : 'border-[var(--border)] bg-[var(--surface)] text-[var(--muted)] hover:text-[var(--fg)]'
          "
          @click="selectedContainer = cname"
        >
          {{ cname }}
        </button>
      </div>

      <div class="relative ml-auto min-w-[180px] flex-1 sm:max-w-[240px]">
        <Search :size="12" class="pointer-events-none absolute top-1/2 left-2.5 -translate-y-1/2 text-[var(--muted)]" />
        <input
          v-model="keyword"
          type="search"
          placeholder="过滤日志关键字…"
          class="h-7 w-full rounded-md border border-[var(--border)] bg-[var(--code)] pr-2 pl-7 text-[11.5px] text-[var(--fg)] placeholder:text-[var(--muted)]"
        />
      </div>
    </div>

    <!-- Log Terminal -->
    <div class="relative">
      <div
        ref="logBoxRef"
        role="log"
        tabindex="0"
        class="mono h-[330px] overflow-y-auto rounded-lg border border-[var(--border)] bg-[var(--code)] p-3 text-[11.5px] leading-[1.6]"
        @scroll="handleScroll"
      >
        <div v-if="filteredEntries.length === 0" class="flex h-full items-center justify-center text-xs text-[var(--muted)]">
          {{
            streamStatus === 'offline'
              ? '节点当前离线，无法拉取容器实时日志；节点恢复在线后将自动重连。'
              : streamStatus === 'connecting'
                ? '正在连接容器日志流…'
                : streamStatus === 'ended'
                  ? '暂无历史日志（容器无输出或过滤条件无匹配）'
                  : '暂无日志输出（等待新日志或调整过滤条件）'
          }}
        </div>

        <div
          v-for="entry in filteredEntries"
          :key="entry.id"
          class="flex items-start gap-2 rounded px-1 py-0.5 hover:bg-white/[0.03]"
        >
          <span class="shrink-0 text-[var(--faint)]" :title="formatDateTime(entry.ts)">{{ formatLogTime(entry.ts) }}</span>
          <span
            v-if="containerNames.length > 1 || entry.container"
            class="shrink-0 rounded border px-1 py-0 text-[10px]"
            :class="containerColor(entry.container)"
          >
            {{ entry.container }}
          </span>
          <span
            class="min-w-0 flex-1 break-all whitespace-pre-wrap"
            :class="{
              'text-red-300': entry.level === 'error',
              'text-amber-200': entry.level === 'warn',
              'text-[var(--fg-2)]': entry.level === 'info',
            }"
          >{{ entry.line }}</span>
        </div>
      </div>

      <button
        v-if="!autoScroll"
        type="button"
        class="absolute right-3 bottom-3 inline-flex items-center gap-1 rounded-full border border-[#7042B3]/60 bg-[var(--accent-tint)]/95 px-2.5 py-1 text-[11px] font-medium text-[var(--accent-ink)] shadow-lg backdrop-blur-sm transition-transform hover:scale-[1.03]"
        @click="autoScroll = true; scrollToBottom()"
      >
        <ArrowDown :size="12" />
        <span>跳至最新</span>
      </button>
    </div>
  </div>
</template>
