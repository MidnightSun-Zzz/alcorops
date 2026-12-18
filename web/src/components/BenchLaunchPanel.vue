<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { AlertTriangle, Lock, Play, Plus, Server, Sliders, Trash2, WifiOff, Zap } from 'lucide-vue-next'
import * as api from '@/api/client'
import type {
  AppSummary,
  BenchCaseSpec,
  BenchPreset,
  BenchPresetsResponse,
  BenchRunDetail,
  InstanceSummary,
  NodeOverview,
  StartBenchRequest,
} from '@/api/types'
import { useAuthStore } from '@/stores/auth'
import { useClusterStore } from '@/stores/cluster'
import { useToastStore } from '@/stores/toast'
import { accelDisplay, formatDeviceLabel } from '@/utils/format'

const emit = defineEmits<{
  started: [run: BenchRunDetail]
}>()

const auth = useAuthStore()
const cluster = useClusterStore()
const toast = useToastStore()

const onlineNodes = computed<NodeOverview[]>(() =>
  cluster.nodes.filter((n) => n.online && n.node.status !== 'maintenance'),
)

const selectedNodeId = ref('')
const selectedInstanceKey = ref('')
const selectedPreset = ref('smoke')
const customParallelList = ref('1,4,8')
const customNum = ref(16)
const customInLen = ref(1024)
const customOutLen = ref(512)
const customCases = ref<BenchCaseSpec[]>([
  { parallel: 1, number: 8, min_prompt_length: 1024, max_prompt_length: 1024, min_tokens: 512, max_tokens: 512 },
  { parallel: 4, number: 16, min_prompt_length: 1024, max_prompt_length: 1024, min_tokens: 512, max_tokens: 512 },
])
const endpointOverride = ref('')
const modelOverride = ref('')
const note = ref('')
const showAdvanced = ref(false)

const presetsLoading = ref(false)
const presetsResp = ref<BenchPresetsResponse | null>(null)
const presetsErr = ref('')
const starting = ref(false)

const PRESET_ZH_DESC: Record<string, string> = {
  smoke: '快速连通性与基础生成验证',
  'concurrency-matrix': '标准多并发吞吐与延迟梯度摸底',
  'long-context': '长上下文首字延迟与显存压测',
}

function presetDescription(p: BenchPreset): string {
  return PRESET_ZH_DESC[p.id] || p.description || p.name
}

interface InstanceOption {
  key: string
  nodeId: string
  app: AppSummary
  inst: InstanceSummary
  isLLM: boolean
  endpoint: string
  modelName: string
}

const selectedNode = computed(() =>
  cluster.nodes.find((n) => n.node.id === selectedNodeId.value) ?? null,
)

const selectedNodeAccel = computed(() =>
  selectedNode.value?.hardware?.accelerator || selectedNode.value?.node.accelerator || '',
)

const runningInstances = computed<InstanceOption[]>(() => {
  const no = selectedNode.value
  if (!no || !no.online || no.node.status === 'maintenance') return []
  const out: InstanceOption[] = []
  for (const app of no.apps ?? []) {
    const isLLM = app.category === 'llm' || app.api?.protocol === 'openai-chat'
    for (const inst of app.instances ?? []) {
      if (inst.status !== 'running') continue
      const modelEnv = app.api?.served_model_env || 'SVC_SERVED_MODEL_NAME'
      const modelName = inst.env_masked?.[modelEnv] || inst.env_masked?.SVC_SERVED_MODEL_NAME || app.name
      const endpoint = inst.port ? `http://127.0.0.1:${inst.port}/v1/chat/completions` : ''
      out.push({
        key: `${app.id}#${inst.instance_id}`,
        nodeId: no.node.id,
        app,
        inst,
        isLLM,
        endpoint,
        modelName,
      })
    }
  }
  return out.sort((a, b) => {
    if (a.isLLM !== b.isLLM) return a.isLLM ? -1 : 1
    return a.key.localeCompare(b.key)
  })
})

const currentOption = computed(() =>
  runningInstances.value.find((o) => o.key === selectedInstanceKey.value) ?? null,
)

const activePresetObj = computed(() =>
  presetsResp.value?.presets.find((p) => p.id === selectedPreset.value) ?? null,
)

watch(
  onlineNodes,
  (list) => {
    if (list.length === 0) {
      selectedNodeId.value = ''
      presetsResp.value = null
      presetsErr.value = ''
      return
    }
    if (!list.some((n) => n.node.id === selectedNodeId.value)) {
      selectedNodeId.value = list[0].node.id
    }
  },
  { immediate: true },
)

watch(
  selectedNodeId,
  async (nodeId) => {
    if (!nodeId) {
      presetsResp.value = null
      return
    }
    presetsLoading.value = true
    presetsErr.value = ''
    try {
      presetsResp.value = await api.getBenchPresets(nodeId)
      if (
        selectedPreset.value !== 'custom' &&
        presetsResp.value.presets.length > 0 &&
        !presetsResp.value.presets.some((p) => p.id === selectedPreset.value)
      ) {
        selectedPreset.value = presetsResp.value.presets[0].id
      }
    } catch (err) {
      presetsErr.value = err instanceof Error ? err.message : String(err)
      presetsResp.value = null
    } finally {
      presetsLoading.value = false
    }
  },
  { immediate: true },
)

watch(
  runningInstances,
  (opts) => {
    if (opts.length === 0) {
      selectedInstanceKey.value = ''
      return
    }
    if (!opts.some((o) => o.key === selectedInstanceKey.value)) {
      selectedInstanceKey.value = opts[0].key
    }
  },
  { immediate: true },
)

watch(currentOption, (opt) => {
  if (!opt) {
    endpointOverride.value = ''
    modelOverride.value = ''
    return
  }
  endpointOverride.value = opt.endpoint
  modelOverride.value = opt.modelName
})

function generateCasesFromMatrix() {
  const parallels = customParallelList.value
    .split(',')
    .map((s) => parseInt(s.trim(), 10))
    .filter((n) => Number.isFinite(n) && n >= 1 && n <= 512)
  if (parallels.length === 0) {
    toast.push('error', '并发列表无效', '请输入正整数并发度，例如 1,4,8')
    return
  }
  const unique = Array.from(new Set(parallels))
  customCases.value = unique.map((p) => ({
    parallel: p,
    number: Math.max(p, customNum.value || p * 4),
    min_prompt_length: Math.max(1, customInLen.value),
    max_prompt_length: Math.max(1, customInLen.value),
    min_tokens: Math.max(1, customOutLen.value),
    max_tokens: Math.max(1, customOutLen.value),
  }))
}

function addCustomRow() {
  const last = customCases.value[customCases.value.length - 1]
  customCases.value.push({
    parallel: last ? Math.min(512, last.parallel * 2) : 1,
    number: last ? last.number * 2 : 8,
    min_prompt_length: last ? last.min_prompt_length : 1024,
    max_prompt_length: last ? last.max_prompt_length : 1024,
    min_tokens: last ? last.min_tokens : 512,
    max_tokens: last ? last.max_tokens : 512,
  })
}

function removeCustomRow(idx: number) {
  if (customCases.value.length <= 1) return
  customCases.value.splice(idx, 1)
}

const formState = reactive({ error: '' })

async function submitBenchmark() {
  formState.error = ''
  if (!selectedNodeId.value || !currentOption.value) {
    formState.error = '请选择在线节点和运行中的模型实例'
    return
  }
  if (presetsResp.value && !presetsResp.value.available) {
    formState.error = presetsResp.value.error || '节点离线 EvalScope 镜像或运行器未就绪'
    return
  }
  if (presetsResp.value?.active_run_id) {
    formState.error = `当前节点已有压测任务运行中 (${presetsResp.value.active_run_id})，请等待完成或先取消`
    return
  }

  const req: StartBenchRequest = {
    node_id: selectedNodeId.value,
    app_id: currentOption.value.app.id,
    instance_id: currentOption.value.inst.instance_id,
    preset: selectedPreset.value,
    model_name: modelOverride.value.trim(),
    endpoint: endpointOverride.value.trim(),
    note: note.value.trim(),
  }
  if (selectedPreset.value === 'custom') {
    req.cases = customCases.value.map((c) => ({
      ...c,
      max_prompt_length: Math.max(c.min_prompt_length, c.max_prompt_length),
      max_tokens: Math.max(c.min_tokens, c.max_tokens),
    }))
  }

  starting.value = true
  try {
    const created = await api.startBenchmark(req)
    toast.push('success', '压测任务已启动', `${created.app_id}#${created.instance_id} (${created.preset})`)
    emit('started', created)
  } catch (err) {
    const msg = err instanceof Error ? err.message : String(err)
    formState.error = msg
    toast.push('error', '发起压测失败', msg, 7000)
  } finally {
    starting.value = false
  }
}
</script>

<template>
  <section class="min-w-0 rounded-2xl border border-[var(--border)] bg-[var(--surface)] p-5 shadow-lg">
    <div class="flex flex-wrap items-center justify-between gap-3 border-b border-[var(--border-soft)] pb-4">
      <div class="flex items-center gap-2.5">
        <span class="grid h-8 w-8 shrink-0 place-items-center rounded-lg bg-[#7042B3]/18 text-[var(--accent-ink)]">
          <Zap :size="16" />
        </span>
        <div class="min-w-0">
          <h2 class="text-[15px] font-semibold text-[var(--fg)]">发起 EvalScope 离线压测</h2>
          <p class="text-xs text-[var(--muted)]">
            基于节点本地
            <code class="mono rounded bg-[var(--surface-3)] px-1 py-0.5 text-[11px] text-[var(--fg-2)]">--pull=never</code>
            离线镜像执行多路并发压测，自动引用并脱敏实例 API Key
          </p>
        </div>
      </div>
    </div>

    <div
      v-if="cluster.overview && onlineNodes.length === 0"
      class="mt-4 flex flex-wrap items-center justify-between gap-2 rounded-xl border px-3.5 py-2.5 text-xs"
      :class="
        cluster.alertOfflineCount > 0
          ? 'border-red-500/35 bg-red-500/10 text-red-300'
          : cluster.nodes.length === 0
            ? 'border-[var(--border)] bg-[var(--surface-2)] text-[var(--muted)]'
            : 'border-amber-500/35 bg-amber-500/10 text-amber-300'
      "
    >
      <div class="flex items-center gap-2">
        <WifiOff :size="14" class="shrink-0" aria-hidden="true" />
        <span>
          {{
            cluster.nodes.length === 0
              ? '暂无已注册算力节点，请先注册并上线节点。'
              : cluster.alertOfflineCount > 0
                ? `当前无在线节点（${cluster.alertOfflineCount} 台异常离线），无法发起压测。`
                : '当前节点均处于维护中或待接入状态，暂无可用于压测的节点。'
          }}
        </span>
      </div>
      <RouterLink
        v-if="auth.isAdmin"
        to="/nodes"
        class="inline-flex h-7 shrink-0 items-center rounded-md border border-red-500/45 bg-red-500/15 px-2.5 text-[11.5px] font-semibold text-red-300 no-underline hover:bg-red-500/24"
      >
        前往节点管理
      </RouterLink>
    </div>

    <div class="mt-4 grid gap-5 lg:grid-cols-[minmax(0,1fr)_minmax(0,1fr)]">
      <!-- Target Node & Instance -->
      <div class="grid min-w-0 gap-4 content-start">
        <div class="grid min-w-0 gap-1.5">
          <label class="text-xs font-medium text-[var(--fg-2)]">目标算力节点</label>
          <select
            v-model="selectedNodeId"
            :disabled="onlineNodes.length === 0"
            class="h-9 w-full min-w-0 rounded-lg border border-[var(--border)] bg-[var(--bg)] px-3 text-sm text-[var(--fg)] focus:border-[#7042B3] disabled:cursor-not-allowed disabled:opacity-50"
          >
            <option v-if="onlineNodes.length === 0" value="" disabled>暂无在线算力节点</option>
            <option v-for="no in onlineNodes" :key="no.node.id" :value="no.node.id">
              {{ no.node.id }} · {{ accelDisplay(no.hardware?.accelerator || no.node.accelerator) }} ({{ no.hardware?.cards.length || no.node.gpu_count }} 卡)
            </option>
          </select>

          <div v-if="presetsResp" class="flex flex-wrap items-center gap-2 text-[11px]">
            <span
              class="inline-flex items-center gap-1 rounded-full px-2 py-0.5 font-medium"
              :class="presetsResp.available ? 'bg-emerald-500/15 text-emerald-300' : 'bg-red-500/15 text-red-300'"
            >
              <Server :size="11" />
              {{ presetsResp.engine || 'evalscope' }} {{ presetsResp.engine_version }} ·
              {{ presetsResp.image_ready ? '离线镜像就绪' : '离线镜像缺失' }}
            </span>
            <span
              v-if="presetsResp.active_run_id"
              class="inline-flex items-center gap-1 rounded-full bg-amber-500/15 px-2 py-0.5 text-amber-300"
            >
              <AlertTriangle :size="11" />
              节点忙碌中: {{ presetsResp.active_run_id }}
            </span>
          </div>
          <p v-else-if="presetsLoading" class="text-[11px] text-[var(--muted)]">正在检测节点 EvalScope 运行时...</p>
          <p v-else-if="presetsErr" class="text-[11px] text-red-400">{{ presetsErr }}</p>
        </div>

        <div class="grid min-w-0 gap-1.5">
          <label class="text-xs font-medium text-[var(--fg-2)]">压测目标模型实例（运行中）</label>
          <select
            v-model="selectedInstanceKey"
            :disabled="onlineNodes.length === 0 || runningInstances.length === 0"
            class="h-9 w-full min-w-0 rounded-lg border border-[var(--border)] bg-[var(--bg)] px-3 text-sm text-[var(--fg)] focus:border-[#7042B3] disabled:cursor-not-allowed disabled:opacity-50"
          >
            <option v-if="onlineNodes.length === 0" value="" disabled>请先恢复在线节点</option>
            <option v-else-if="runningInstances.length === 0" value="" disabled>暂无运行中的模型实例</option>
            <option v-for="opt in runningInstances" :key="opt.key" :value="opt.key">
              {{ opt.key }} · {{ opt.modelName }} (:{{ opt.inst.port || '-' }}, {{ formatDeviceLabel(opt.inst.devices, selectedNodeAccel) }})
            </option>
          </select>
          <p v-if="onlineNodes.length > 0 && runningInstances.length === 0" class="text-xs text-amber-300">
            该节点暂无运行中的模型实例，请先在模型控制台启动目标服务。
          </p>
        </div>

        <div
          v-if="currentOption"
          class="grid min-w-0 gap-2 rounded-xl border border-[var(--border-soft)] bg-[var(--bg-elev)] p-3 text-xs"
        >
          <div class="flex flex-wrap items-center justify-between gap-2">
            <span class="mono truncate font-medium text-[var(--fg)]">{{ currentOption.app.name }} #{{ currentOption.inst.instance_id }}</span>
            <span class="inline-flex shrink-0 items-center gap-1 rounded-full bg-[#7042B3]/18 px-2 py-0.5 text-[11px] text-[var(--accent-ink)]">
              <Lock :size="11" />
              自动引用实例密钥 · 脱敏保护
            </span>
          </div>
          <div class="grid grid-cols-2 gap-2 text-[11.5px] text-[var(--muted)] sm:grid-cols-3">
            <div class="truncate">版本: <span class="mono text-[var(--fg-2)]">{{ currentOption.inst.version }}</span></div>
            <div class="truncate">卡位: <span class="mono text-[var(--fg-2)]">{{ currentOption.inst.devices || '-' }}</span></div>
            <div>健康: <span class="mono text-emerald-300">{{ currentOption.inst.health }}</span></div>
          </div>
          <div class="flex items-center justify-between gap-2 pt-1">
            <span class="mono min-w-0 truncate text-[11px] text-[var(--muted)]">{{ endpointOverride || currentOption.endpoint }}</span>
            <button
              type="button"
              class="inline-flex shrink-0 items-center gap-1 text-[11px] text-[var(--accent-ink)] hover:underline"
              @click="showAdvanced = !showAdvanced"
            >
              <Sliders :size="11" />
              {{ showAdvanced ? '收起覆盖参数' : '覆盖 Endpoint/模型名' }}
            </button>
          </div>
          <div v-if="showAdvanced" class="grid gap-2 border-t border-[var(--border-soft)] pt-2 sm:grid-cols-2">
            <label class="grid min-w-0 gap-1">
              <span class="text-[11px] text-[var(--muted)]">Endpoint URL</span>
              <input
                v-model="endpointOverride"
                type="text"
                class="mono h-8 w-full min-w-0 rounded border border-[var(--border)] bg-[var(--bg)] px-2 text-xs text-[var(--fg)]"
              />
            </label>
            <label class="grid min-w-0 gap-1">
              <span class="text-[11px] text-[var(--muted)]">Model Name</span>
              <input
                v-model="modelOverride"
                type="text"
                class="mono h-8 w-full min-w-0 rounded border border-[var(--border)] bg-[var(--bg)] px-2 text-xs text-[var(--fg)]"
              />
            </label>
          </div>
        </div>

        <label class="grid min-w-0 gap-1.5">
          <span class="text-xs font-medium text-[var(--fg-2)]">压测备注（可选）</span>
          <input
            v-model="note"
            type="text"
            placeholder="例如：对比 vLLM vs SGLang 并发 1~32 吞吐"
            class="h-9 w-full min-w-0 rounded-lg border border-[var(--border)] bg-[var(--bg)] px-3 text-sm text-[var(--fg)] placeholder:text-[var(--muted)]"
          />
        </label>
      </div>

      <!-- Preset / Custom Cases -->
      <div class="grid min-w-0 gap-3 content-start">
        <label class="text-xs font-medium text-[var(--fg-2)]">压测预设模板 / 自定义并发矩阵</label>
        <div class="grid min-w-0 gap-2 sm:grid-cols-2">
          <button
            v-for="p in presetsResp?.presets ?? []"
            :key="p.id"
            type="button"
            class="min-w-0 rounded-xl border p-3 text-left transition-colors"
            :class="
              selectedPreset === p.id
                ? 'border-[#7042B3] bg-[#7042B3]/14 text-[var(--fg)]'
                : 'border-[var(--border)] bg-[var(--bg-elev)] text-[var(--fg-2)] hover:border-[var(--border-strong)]'
            "
            @click="selectedPreset = p.id"
          >
            <div class="flex items-center justify-between gap-2">
              <span class="mono truncate text-xs font-semibold">{{ p.id }}</span>
              <span class="mono shrink-0 rounded bg-[var(--surface-3)] px-1.5 py-0.5 text-[10px] text-[var(--muted)]">
                {{ p.cases.length }} 用例
              </span>
            </div>
            <p class="mt-1 truncate text-[11px] text-[var(--muted)]" :title="presetDescription(p)">
              {{ presetDescription(p) }}
            </p>
          </button>

          <button
            type="button"
            class="min-w-0 rounded-xl border p-3 text-left transition-colors"
            :class="
              selectedPreset === 'custom'
                ? 'border-[#7042B3] bg-[#7042B3]/14 text-[var(--fg)]'
                : 'border-[var(--border)] bg-[var(--bg-elev)] text-[var(--fg-2)] hover:border-[var(--border-strong)]'
            "
            @click="selectedPreset = 'custom'"
          >
            <div class="flex items-center justify-between gap-2">
              <span class="mono truncate text-xs font-semibold">custom</span>
              <span class="mono shrink-0 rounded bg-[var(--surface-3)] px-1.5 py-0.5 text-[10px] text-[var(--muted)]">
                自定义
              </span>
            </div>
            <p class="mt-1 truncate text-[11px] text-[var(--muted)]">自定义并发、请求数与输入输出长度</p>
          </button>
        </div>

        <!-- Preset preview -->
        <div
          v-if="selectedPreset !== 'custom' && activePresetObj"
          class="min-w-0 overflow-x-auto rounded-xl border border-[var(--border-soft)] bg-[var(--bg-elev)]"
        >
          <table class="w-full text-left text-[11.5px]">
            <thead class="border-b border-[var(--border-soft)] text-[var(--muted)]">
              <tr>
                <th class="px-3 py-2 font-medium">#</th>
                <th class="px-3 py-2 font-medium">并发</th>
                <th class="px-3 py-2 font-medium">请求数</th>
                <th class="px-3 py-2 font-medium">输入长度</th>
                <th class="px-3 py-2 font-medium">输出长度</th>
              </tr>
            </thead>
            <tbody class="mono divide-y divide-[var(--border-soft)] text-[var(--fg-2)]">
              <tr v-for="(c, idx) in activePresetObj.cases" :key="idx">
                <td class="px-3 py-1.5 text-[var(--muted)]">C{{ idx + 1 }}</td>
                <td class="px-3 py-1.5">{{ c.parallel }}</td>
                <td class="px-3 py-1.5">{{ c.number }}</td>
                <td class="px-3 py-1.5">{{ c.min_prompt_length }}</td>
                <td class="px-3 py-1.5">{{ c.max_tokens }}</td>
              </tr>
            </tbody>
          </table>
        </div>

        <!-- Custom matrix editor -->
        <div
          v-if="selectedPreset === 'custom'"
          class="grid min-w-0 gap-2.5 overflow-hidden rounded-xl border border-[var(--border-soft)] bg-[var(--bg-elev)] p-3"
        >
          <div class="grid min-w-0 grid-cols-2 gap-2 sm:grid-cols-[minmax(0,1.4fr)_repeat(3,minmax(0,1fr))]">
            <label class="grid min-w-0 gap-1">
              <span class="truncate text-[10.5px] text-[var(--muted)]">并发梯度</span>
              <input
                v-model="customParallelList"
                type="text"
                class="mono h-7 w-full min-w-0 rounded border border-[var(--border)] bg-[var(--bg)] px-2 text-xs text-[var(--fg)]"
              />
            </label>
            <label class="grid min-w-0 gap-1">
              <span class="truncate text-[10.5px] text-[var(--muted)]">请求数</span>
              <input
                v-model.number="customNum"
                type="number"
                min="1"
                class="mono h-7 w-full min-w-0 rounded border border-[var(--border)] bg-[var(--bg)] px-2 text-xs text-[var(--fg)]"
              />
            </label>
            <label class="grid min-w-0 gap-1">
              <span class="truncate text-[10.5px] text-[var(--muted)]">输入 Tok</span>
              <input
                v-model.number="customInLen"
                type="number"
                min="1"
                class="mono h-7 w-full min-w-0 rounded border border-[var(--border)] bg-[var(--bg)] px-2 text-xs text-[var(--fg)]"
              />
            </label>
            <label class="grid min-w-0 gap-1">
              <span class="truncate text-[10.5px] text-[var(--muted)]">输出 Tok</span>
              <input
                v-model.number="customOutLen"
                type="number"
                min="1"
                class="mono h-7 w-full min-w-0 rounded border border-[var(--border)] bg-[var(--bg)] px-2 text-xs text-[var(--fg)]"
              />
            </label>
          </div>
          <div class="flex flex-wrap items-center justify-between gap-2">
            <button
              type="button"
              class="rounded border border-[var(--border)] px-2.5 py-1 text-[11px] text-[var(--fg-2)] hover:bg-[var(--surface-2)]"
              @click="generateCasesFromMatrix"
            >
              按梯度生成用例
            </button>
            <button
              type="button"
              class="inline-flex items-center gap-1 rounded border border-[var(--border)] px-2.5 py-1 text-[11px] text-[var(--accent-ink)] hover:bg-[var(--surface-2)]"
              @click="addCustomRow"
            >
              <Plus :size="12" /> 新增一行
            </button>
          </div>
          <div class="grid min-w-0 gap-1.5">
            <div class="grid grid-cols-[26px_repeat(4,minmax(0,1fr))_28px] items-center gap-1.5 text-[10.5px] text-[var(--muted)]">
              <span>#</span>
              <span>并发</span>
              <span>请求数</span>
              <span>输入 Tok</span>
              <span>输出 Tok</span>
              <span />
            </div>
            <div
              v-for="(c, idx) in customCases"
              :key="idx"
              class="grid grid-cols-[26px_repeat(4,minmax(0,1fr))_28px] items-center gap-1.5 text-xs"
            >
              <span class="mono text-[11px] text-[var(--muted)]">C{{ idx + 1 }}</span>
              <input
                v-model.number="c.parallel"
                type="number"
                min="1"
                max="512"
                title="并发"
                class="mono h-7 w-full min-w-0 rounded border border-[var(--border)] bg-[var(--bg)] px-1.5 text-xs text-[var(--fg)]"
              />
              <input
                v-model.number="c.number"
                type="number"
                min="1"
                title="请求数"
                class="mono h-7 w-full min-w-0 rounded border border-[var(--border)] bg-[var(--bg)] px-1.5 text-xs text-[var(--fg)]"
              />
              <input
                v-model.number="c.min_prompt_length"
                type="number"
                min="1"
                title="输入长度"
                class="mono h-7 w-full min-w-0 rounded border border-[var(--border)] bg-[var(--bg)] px-1.5 text-xs text-[var(--fg)]"
                @change="c.max_prompt_length = c.min_prompt_length"
              />
              <input
                v-model.number="c.max_tokens"
                type="number"
                min="1"
                title="输出长度"
                class="mono h-7 w-full min-w-0 rounded border border-[var(--border)] bg-[var(--bg)] px-1.5 text-xs text-[var(--fg)]"
                @change="c.min_tokens = c.max_tokens"
              />
              <button
                type="button"
                class="grid h-7 w-7 place-items-center rounded text-[var(--muted)] hover:bg-red-500/15 hover:text-red-300 disabled:opacity-35"
                :disabled="customCases.length <= 1"
                @click="removeCustomRow(idx)"
              >
                <Trash2 :size="13" />
              </button>
            </div>
          </div>
        </div>
      </div>
    </div>

    <div v-if="formState.error" class="mt-4 rounded-xl border border-red-500/40 bg-red-500/10 px-3.5 py-2 text-xs text-red-300">
      {{ formState.error }}
    </div>

    <div class="mt-4 flex items-center justify-end gap-3 border-t border-[var(--border-soft)] pt-4">
      <button
        type="button"
        class="inline-flex h-9 items-center gap-2 rounded-lg bg-[#7042B3] px-4 text-sm font-medium text-white transition-colors hover:bg-[#5A3494] disabled:opacity-45"
        :disabled="starting || !currentOption || Boolean(presetsResp && !presetsResp.available) || Boolean(presetsResp?.active_run_id)"
        @click="submitBenchmark"
      >
        <Play :size="15" />
        <span>{{ starting ? '正在下发压测...' : '开始离线压测' }}</span>
      </button>
    </div>
  </section>
</template>
