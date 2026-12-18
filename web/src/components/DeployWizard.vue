<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import {
  AlertTriangle,
  ArrowLeft,
  ArrowRight,
  Check,
  CheckCircle2,
  Cpu,
  FileCode2,
  Layers,
  Loader2,
  RefreshCw,
  Rocket,
  Server,
  ShieldAlert,
  ShieldCheck,
  WifiOff,
  XCircle,
} from 'lucide-vue-next'
import * as api from '@/api/client'
import type {
  DeployAppRequest,
  DockerImageInfo,
  ModelDirInfo,
  NodeOverview,
  PreflightResponse,
  TemplateInfo,
} from '@/api/types'
import { useAuthStore } from '@/stores/auth'
import { useClusterStore } from '@/stores/cluster'
import { useToastStore } from '@/stores/toast'
import { accelDisplay, formatBytes, mibToGiB } from '@/utils/format'
import { getNodeStatusMeta, nodeOfflineDuration, sortNodesByAttention } from '@/utils/nodeStatus'

const router = useRouter()
const auth = useAuthStore()
const cluster = useClusterStore()
const toast = useToastStore()

const step = ref<1 | 2 | 3>(1)
const loadingMeta = ref(false)
const loadingNodeAssets = ref(false)
const submitting = ref(false)
const errorMsg = ref('')

const templates = ref<TemplateInfo[]>([])
const showAllTemplates = ref(false)
const selectedNodeId = ref('')
const selectedTemplateId = ref('')
const nodeImages = ref<DockerImageInfo[]>([])
const nodeModels = ref<ModelDirInfo[]>([])

const form = reactive({
  appId: '',
  appName: '',
  version: '1.0.0',
  image: '',
  modelHostDir: '',
  port: '8000',
  internalPort: '18100',
  containerPort: '8000',
  tpSize: '2',
  maxModelLen: '32768',
  gpuMemUtil: '0.90',
  restartPolicy: 'unless-stopped',
  startupTimeout: '900',
  servedModelName: '',
  apiKey: 'CHANGE_ME_BEFORE_START',
  pipeline: 'OCR',
  logHostDir: '',
  extraArgs: '',
  multiInstance: false,
  instanceCount: 1,
})

const selectedCards = ref<number[]>([])
const startNow = ref(false)
const stopConflicts = ref(false)

// Step 3 editable previews
const activeFileTab = ref<'service' | 'compose' | `env-${number}`>('service')
const editedServiceYaml = ref('')
const editedComposeYaml = ref('')
const editedEnvFiles = ref<string[]>([])
const userEditedFiles = ref(false)

const preflightLoading = ref(false)
const preflightResult = ref<PreflightResponse | null>(null)
const preflightError = ref('')
const preflightDirty = ref(true)

const onlineNodes = computed<NodeOverview[]>(() =>
  cluster.nodes.filter((n) => n.online && n.node.status !== 'maintenance'),
)

const sortedNodes = computed<NodeOverview[]>(() => sortNodesByAttention(cluster.nodes))

const selectedNode = computed<NodeOverview | null>(
  () => cluster.nodes.find((n) => n.node.id === selectedNodeId.value) ?? null,
)

const nodeAccel = computed(() => {
  const hw = selectedNode.value?.hardware?.accelerator
  const meta = selectedNode.value?.node.accelerator
  return (hw && hw !== 'none' ? hw : meta || 'cpu').toLowerCase()
})

const nodeCards = computed(() => selectedNode.value?.hardware?.cards ?? [])

const matchedTemplates = computed<TemplateInfo[]>(() => {
  if (showAllTemplates.value) return templates.value
  const accel = nodeAccel.value
  const filtered = templates.value.filter(
    (t) => t.accelerator.toLowerCase() === accel || t.accelerator.toLowerCase() === 'cpu',
  )
  return filtered.length > 0 ? filtered : templates.value
})

const selectedTemplate = computed<TemplateInfo | null>(
  () => templates.value.find((t) => t.id === selectedTemplateId.value) ?? null,
)

const templateEnvKeys = computed<Set<string>>(() => {
  const keys = new Set<string>()
  const raw = selectedTemplate.value?.env_example || ''
  for (const line of raw.split('\n')) {
    const trimmed = line.trim()
    if (!trimmed || trimmed.startsWith('#')) continue
    const idx = trimmed.indexOf('=')
    if (idx > 0) keys.add(trimmed.slice(0, idx).trim())
  }
  return keys
})

const needsModelDir = computed(() => templateEnvKeys.value.has('SVC_MODEL_HOST_DIR'))
const needsInternalPort = computed(() => templateEnvKeys.value.has('SVC_INTERNAL_PORT'))
const needsLLMParams = computed(
  () => templateEnvKeys.value.has('SVC_MAX_MODEL_LEN') || templateEnvKeys.value.has('SVC_GPU_MEM_UTIL'),
)
const needsPipeline = computed(() => templateEnvKeys.value.has('SVC_PIPELINE'))
const needsContainerPort = computed(() => templateEnvKeys.value.has('SVC_CONTAINER_PORT'))
const needsAccelCards = computed(() => (selectedTemplate.value?.accelerator || 'cpu').toLowerCase() !== 'cpu')

const imageOptions = computed(() => {
  const opts: { tag: string; sizeText: string }[] = []
  const seen = new Set<string>()
  for (const img of nodeImages.value) {
    for (const tag of img.repo_tags ?? []) {
      if (!tag || tag === '<none>:<none>' || seen.has(tag)) continue
      seen.add(tag)
      opts.push({ tag, sizeText: formatBytes(img.size_bytes) })
    }
  }
  return opts.sort((a, b) => a.tag.localeCompare(b.tag))
})

const modelDirOptions = computed(() => nodeModels.value.filter((m) => m.is_dir))

const existingAppIDs = computed(() => {
  const set = new Set<string>()
  for (const app of selectedNode.value?.apps ?? []) {
    set.add(app.id)
  }
  return set
})

const appIdError = computed(() => {
  const id = form.appId.trim()
  if (!id) return ''
  if (!/^[a-z0-9][a-z0-9-]{0,47}$/.test(id)) {
    return '仅支持小写字母、数字和连字符，且以字母或数字开头（≤48 字符）'
  }
  if (existingAppIDs.value.has(id)) {
    return `节点 ${selectedNodeId.value} 已存在服务 ${id}`
  }
  return ''
})

// Conflict detection on selected cards
const cardConflicts = computed(() => {
  const out: { index: number; owners: string[]; hasLegacy: boolean }[] = []
  for (const idx of selectedCards.value) {
    const card = nodeCards.value.find((c) => c.index === idx)
    if (card && card.owners && card.owners.length > 0) {
      out.push({
        index: idx,
        owners: card.owners,
        hasLegacy: card.owners.some((o) => o.endsWith('(legacy)')),
      })
    }
  }
  return out
})

const hasLegacyConflict = computed(() => cardConflicts.value.some((c) => c.hasLegacy))

const effectiveInstanceCount = computed(() => (form.multiInstance ? Math.max(1, Math.min(4, form.instanceCount)) : 1))

const multiInstanceSplitError = computed(() => {
  if (!needsAccelCards.value || !form.multiInstance || effectiveInstanceCount.value <= 1) return ''
  if (selectedCards.value.length === 0) return ''
  if (selectedCards.value.length < effectiveInstanceCount.value) {
    return `已选 ${selectedCards.value.length} 张卡，少于实例数 ${effectiveInstanceCount.value}`
  }
  if (selectedCards.value.length % effectiveInstanceCount.value !== 0) {
    return `已选 ${selectedCards.value.length} 张卡无法均分给 ${effectiveInstanceCount.value} 个实例`
  }
  return ''
})

interface PlannedInstance {
  instId: string
  project: string
  port: string
  internalPort: string
  devices: string
  tpSize: string
}

const plannedInstances = computed<PlannedInstance[]>(() => {
  const count = effectiveInstanceCount.value
  const id = form.appId.trim() || 'new-service'
  const basePort = Number(form.port) || 8000
  const baseInternal = Number(form.internalPort) || 18100
  const cards = [...selectedCards.value]
  const chunk = count > 0 && cards.length >= count ? Math.floor(cards.length / count) : 0

  const list: PlannedInstance[] = []
  for (let i = 0; i < count; i += 1) {
    const instId = String(i + 1)
    const slice = chunk > 0 ? cards.slice(i * chunk, (i + 1) * chunk) : cards
    const devices = slice.join(',')
    const tp = slice.length > 0 ? String(slice.length) : form.tpSize || '1'
    list.push({
      instId,
      project: form.multiInstance ? `${id}-${instId}` : id,
      port: String(basePort + i),
      internalPort: String(baseInternal + i),
      devices,
      tpSize: tp,
    })
  }
  return list
})

function suggestFreePort(basePort: number): string {
  const used = new Set<number>()
  for (const app of selectedNode.value?.apps ?? []) {
    for (const inst of app.instances ?? []) {
      const p = Number(inst.port)
      if (Number.isInteger(p) && p > 0) used.add(p)
    }
  }
  let candidate = basePort || 8000
  while (used.has(candidate) && candidate < 65535) {
    candidate += 1
  }
  return String(candidate)
}

function applyTemplateDefaults(tpl: TemplateInfo) {
  const defs = (tpl.defaults ?? {}) as Record<string, unknown>
  const defPort = Number(defs.port ?? 8000) || 8000
  form.port = suggestFreePort(defPort)
  if (defs.internal_port) form.internalPort = String(defs.internal_port)
  if (defs.tp_size) form.tpSize = String(defs.tp_size)
  if (defs.gpu_mem_util) form.gpuMemUtil = String(defs.gpu_mem_util)
  if (defs.max_model_len) form.maxModelLen = String(defs.max_model_len)
  if (defs.restart_policy) form.restartPolicy = String(defs.restart_policy)
  if (defs.startup_timeout) form.startupTimeout = String(defs.startup_timeout)
  form.multiInstance = Boolean(tpl.multi_instance)
  form.instanceCount = 1

  if (!form.image && imageOptions.value.length > 0) {
    const runtimeHint = tpl.runtime.toLowerCase()
    const hit = imageOptions.value.find((o) => o.tag.toLowerCase().includes(runtimeHint))
    form.image = hit ? hit.tag : imageOptions.value[0].tag
  }
  if (tpl.accelerator === 'cpu') {
    selectedCards.value = []
  }
}

async function fetchNodeAssets(nodeId: string) {
  if (!nodeId) return
  loadingNodeAssets.value = true
  try {
    const [imgs, models] = await Promise.all([
      api.listNodeImages(nodeId).catch(() => [] as DockerImageInfo[]),
      api.listNodeModels(nodeId).catch(() => [] as ModelDirInfo[]),
    ])
    nodeImages.value = imgs
    nodeModels.value = models

    if (!form.modelHostDir && models.length > 0) {
      const firstDir = models.find((m) => m.is_dir)
      if (firstDir) {
        form.modelHostDir = firstDir.path
      }
    }
    if (selectedTemplate.value) {
      applyTemplateDefaults(selectedTemplate.value)
    }
  } finally {
    loadingNodeAssets.value = false
  }
}

function pickDefaultTemplateForNode() {
  const accel = nodeAccel.value
  const match =
    templates.value.find((t) => t.accelerator.toLowerCase() === accel) ?? templates.value[0] ?? null
  if (match) {
    selectedTemplateId.value = match.id
    applyTemplateDefaults(match)
  }
}

function onSelectNode(nodeId: string) {
  const target = cluster.nodes.find((n) => n.node.id === nodeId)
  if (!target || !target.online || target.node.status === 'maintenance') {
    return
  }
  selectedNodeId.value = nodeId
  form.image = ''
  form.modelHostDir = ''
  selectedCards.value = []
  pickDefaultTemplateForNode()
  void fetchNodeAssets(nodeId)
}

function onSelectTemplate(tpl: TemplateInfo) {
  selectedTemplateId.value = tpl.id
  form.image = ''
  applyTemplateDefaults(tpl)
}

function onPickModelDir(pathVal: string) {
  form.modelHostDir = pathVal
  const baseName = pathVal.split('/').filter(Boolean).pop() || ''
  if (!baseName) return
  if (!form.appId) {
    const normalized = baseName
      .toLowerCase()
      .replace(/[^a-z0-9-]+/g, '-')
      .replace(/^-+|-+$/g, '')
      .slice(0, 40)
    if (normalized) {
      form.appId = normalized
    }
  }
  if (!form.appName) {
    form.appName = baseName
  }
  if (!form.servedModelName) {
    form.servedModelName = baseName
  }
}

function toggleCard(idx: number) {
  const set = new Set(selectedCards.value)
  if (set.has(idx)) set.delete(idx)
  else set.add(idx)
  selectedCards.value = Array.from(set).sort((a, b) => a - b)
  if (!form.multiInstance && selectedCards.value.length > 0) {
    form.tpSize = String(selectedCards.value.length)
  } else if (form.multiInstance && selectedCards.value.length >= effectiveInstanceCount.value) {
    form.tpSize = String(Math.floor(selectedCards.value.length / effectiveInstanceCount.value))
  }
}

function formatEnvValue(val: string): string {
  if (/[\s#]/.test(val)) {
    return `"${val.replace(/"/g, '\\"')}"`
  }
  return val
}

function buildEnvMapForInstance(p: PlannedInstance): Record<string, string> {
  const appId = form.appId.trim() || 'new-service'
  const keys = templateEnvKeys.value
  const map: Record<string, string> = {
    COMPOSE_PROJECT_NAME: p.project,
    SVC_INSTANCE_ID: p.instId,
    SVC_VERSION: form.version.trim() || '1.0.0',
    SVC_IMAGE: form.image.trim(),
    SVC_PORT: p.port,
  }
  if (keys.has('SVC_INTERNAL_PORT')) {
    map.SVC_INTERNAL_PORT = p.internalPort
  }
  if (keys.has('SVC_CONTAINER_PORT')) {
    map.SVC_CONTAINER_PORT = String(form.containerPort ?? '').trim() || '8000'
  }
  if (needsAccelCards.value || keys.has('SVC_DEVICES')) {
    map.SVC_DEVICES = p.devices
  }
  if (keys.has('SVC_TP_SIZE')) {
    map.SVC_TP_SIZE = p.tpSize
  }
  if (keys.has('SVC_MAX_MODEL_LEN')) {
    map.SVC_MAX_MODEL_LEN = String(form.maxModelLen ?? '').trim() || '32768'
  }
  if (keys.has('SVC_GPU_MEM_UTIL')) {
    map.SVC_GPU_MEM_UTIL = String(form.gpuMemUtil ?? '').trim() || '0.90'
  }
  if (keys.has('SVC_PIPELINE')) {
    map.SVC_PIPELINE = form.pipeline.trim() || 'OCR'
  }
  map.SVC_RESTART_POLICY = form.restartPolicy || 'unless-stopped'
  map.SVC_STARTUP_TIMEOUT = form.startupTimeout.trim() || '900'
  if (keys.has('SVC_MODEL_HOST_DIR')) {
    map.SVC_MODEL_HOST_DIR = form.modelHostDir.trim()
  }
  map.SVC_CACHE_ROOT = `/data/ai/cache/${appId}`
  if (keys.has('SVC_LOG_HOST_DIR')) {
    map.SVC_LOG_HOST_DIR = form.logHostDir.trim() || `/data/ai/logs/${appId}`
  }
  if (keys.has('SVC_SERVED_MODEL_NAME')) {
    map.SVC_SERVED_MODEL_NAME = form.servedModelName.trim() || appId
  }
  if (keys.has('SVC_API_KEY')) {
    map.SVC_API_KEY = form.apiKey.trim()
  }
  if (keys.has('SVC_EXTRA_ARGS')) {
    map.SVC_EXTRA_ARGS = form.extraArgs.trim()
  }
  return map
}

function serializeEnv(envMap: Record<string, string>, appId: string, instId: string): string {
  const lines = [`# Instance ${instId} configuration for ${appId} (chmod 0600)`]
  for (const [k, v] of Object.entries(envMap)) {
    lines.push(`${k}=${formatEnvValue(v)}`)
  }
  return lines.join('\n') + '\n'
}

function parseDotEnv(content: string): Record<string, string> {
  const out: Record<string, string> = {}
  for (const raw of content.split('\n')) {
    const line = raw.trim()
    if (!line || line.startsWith('#')) continue
    const eq = line.indexOf('=')
    if (eq <= 0) continue
    const k = line.slice(0, eq).trim()
    let v = line.slice(eq + 1).trim()
    if (
      v.length >= 2 &&
      ((v.startsWith('"') && v.endsWith('"')) || (v.startsWith("'") && v.endsWith("'")))
    ) {
      v = v.slice(1, -1)
    }
    if (k) out[k] = v
  }
  return out
}

function regeneratePreviews(force = false) {
  if (!selectedTemplate.value) return
  if (userEditedFiles.value && !force) return

  const appId = form.appId.trim() || 'new-service'
  const appName = form.appName.trim() || appId

  let svc = (selectedTemplate.value.service_yaml || '')
    .replaceAll('{{APP_ID}}', appId)
    .replaceAll('{{APP_NAME}}', appName)
  svc = svc.replace(/^multi_instance:\s*(true|false)/m, `multi_instance: ${form.multiInstance}`)

  const cmp = (selectedTemplate.value.compose_yaml || '')
    .replaceAll('{{APP_ID}}', appId)
    .replaceAll('{{APP_NAME}}', appName)

  editedServiceYaml.value = svc
  editedComposeYaml.value = cmp
  editedEnvFiles.value = plannedInstances.value.map((p) =>
    serializeEnv(buildEnvMapForInstance(p), appId, p.instId),
  )
  if (force) {
    userEditedFiles.value = false
  }
}

const complianceChecks = computed(() => {
  const cmp = editedComposeYaml.value
  return {
    pullNever: /pull_policy:\s*never/.test(cmp),
    offlineVars: cmp.includes('HF_HUB_OFFLINE'),
    alcorLabels: cmp.includes('alcorops.managed'),
  }
})

function validateStep2(): string {
  if (!selectedNodeId.value || !selectedNode.value?.online) {
    return '请选择一个在线算力节点'
  }
  if (selectedNode.value.node.status === 'maintenance') {
    return `节点 ${selectedNode.value.node.id} 当前处于维护模式，禁止新部署`
  }
  if (!selectedTemplate.value) {
    return '请选择部署模板'
  }
  if (!form.appId.trim()) {
    return '请填写服务 ID（例如 qwen3-32b）'
  }
  if (appIdError.value) {
    return appIdError.value
  }
  if (!form.image.trim()) {
    return '请选择或填写本地离线 Docker 镜像'
  }
  if (needsModelDir.value && !form.modelHostDir.trim()) {
    return '请选择或填写宿主机模型权重目录（/data/ai/models/...）'
  }
  const p = Number(form.port)
  if (!Number.isInteger(p) || p < 1 || p > 65535) {
    return '服务端口必须为 1–65535 之间的整数'
  }
  if (needsAccelCards.value && selectedCards.value.length === 0) {
    return '请至少勾选 1 张加速卡'
  }
  if (multiInstanceSplitError.value) {
    return multiInstanceSplitError.value
  }
  return ''
}

function buildDeployPayload(noWait: boolean): DeployAppRequest | null {
  const parsedInstances = editedEnvFiles.value.map((txt) => parseDotEnv(txt))
  if (parsedInstances.length === 0) {
    return null
  }
  return {
    app_id: form.appId.trim(),
    app_name: form.appName.trim() || form.appId.trim(),
    template_id: selectedTemplateId.value,
    service_yaml: editedServiceYaml.value,
    compose_yaml: editedComposeYaml.value,
    env: parsedInstances[0],
    instances: parsedInstances,
    start: startNow.value,
    no_wait: noWait,
    stop_conflicts: startNow.value && stopConflicts.value,
  }
}

async function runDeployPreflight(): Promise<PreflightResponse | null> {
  if (!selectedNodeId.value) return null
  const payload = buildDeployPayload(false)
  if (!payload) {
    preflightError.value = '实例配置为空'
    return null
  }
  preflightLoading.value = true
  preflightError.value = ''
  try {
    const res = await api.preflightDeploy(selectedNodeId.value, payload)
    preflightResult.value = res
    preflightDirty.value = false
    return res
  } catch (e) {
    preflightResult.value = null
    preflightError.value = e instanceof Error ? e.message : String(e)
    return null
  } finally {
    preflightLoading.value = false
  }
}

function goToStep(next: 1 | 2 | 3) {
  errorMsg.value = ''
  if (next >= 2 && (!selectedNodeId.value || !selectedTemplateId.value)) {
    errorMsg.value = '请先选择在线目标节点与部署模板'
    return
  }
  if (next >= 2 && (!selectedNode.value?.online || selectedNode.value.node.status === 'maintenance')) {
    errorMsg.value =
      selectedNode.value?.node.status === 'maintenance'
        ? `节点 ${selectedNode.value.node.id} 当前处于维护模式，禁止新部署`
        : '目标节点当前离线，请选择在线且未维护的节点'
    return
  }
  if (next === 3) {
    const err = validateStep2()
    if (err) {
      errorMsg.value = err
      return
    }
    regeneratePreviews(false)
    if (activeFileTab.value.startsWith('env-')) {
      const idx = Number(activeFileTab.value.slice(4))
      if (idx >= plannedInstances.value.length) {
        activeFileTab.value = 'env-0'
      }
    }
    preflightDirty.value = true
    step.value = next
    void runDeployPreflight()
    return
  }
  step.value = next
}

async function handleDeploy() {
  errorMsg.value = ''
  const err = validateStep2()
  if (err) {
    errorMsg.value = err
    return
  }
  if (hasLegacyConflict.value && startNow.value && stopConflicts.value) {
    errorMsg.value = '目标加速卡存在受保护的 (legacy) 容器，禁止自动停止冲突服务'
    return
  }

  const payload = buildDeployPayload(false)
  if (!payload) {
    errorMsg.value = '实例配置为空'
    return
  }

  if (preflightDirty.value || !preflightResult.value) {
    const pf = await runDeployPreflight()
    if (!pf || !pf.ok) {
      errorMsg.value = pf?.errors?.[0] || preflightError.value || '节点侧预检未通过，请先解决错误项'
      return
    }
  } else if (!preflightResult.value.ok) {
    errorMsg.value = preflightResult.value.errors?.[0] || '节点侧预检未通过，请先解决错误项'
    return
  }

  submitting.value = true
  try {
    const task = await api.deployAppAsync(selectedNodeId.value, payload)
    cluster.trackTask(task)
    toast.push(
      'info',
      `已提交部署任务 ${form.appId.trim()}`,
      startNow.value ? '正在任务中心追踪逐实例启动与健康状态' : '正在任务中心执行离线校验与写入配置',
    )
    cluster.setScope(selectedNodeId.value)
    void router.push({ path: '/tasks', query: { task: task.id } })
  } catch (e) {
    errorMsg.value = e instanceof Error ? e.message : String(e)
  } finally {
    submitting.value = false
  }
}

watch(
  () => [editedServiceYaml.value, editedComposeYaml.value, editedEnvFiles.value, startNow.value, stopConflicts.value],
  () => {
    if (step.value === 3) {
      preflightDirty.value = true
    }
  },
  { deep: true },
)

watch(
  () => [form.multiInstance, form.instanceCount],
  () => {
    if (form.multiInstance && selectedCards.value.length >= effectiveInstanceCount.value) {
      form.tpSize = String(Math.floor(selectedCards.value.length / effectiveInstanceCount.value))
    } else if (!form.multiInstance && selectedCards.value.length > 0) {
      form.tpSize = String(selectedCards.value.length)
    }
  },
)

onMounted(async () => {
  loadingMeta.value = true
  try {
    if (!cluster.overview) {
      await cluster.refreshNow(false)
    }
    templates.value = await api.listTemplates()
    const preferred =
      onlineNodes.value.find((n) => n.node.id === cluster.selectedScope) ??
      onlineNodes.value[0] ??
      null
    if (preferred) {
      selectedNodeId.value = preferred.node.id
      pickDefaultTemplateForNode()
      await fetchNodeAssets(preferred.node.id)
    }
  } catch (err) {
    toast.push('error', '加载模板失败', err instanceof Error ? err.message : String(err))
  } finally {
    loadingMeta.value = false
  }
})
</script>

<template>
  <div class="space-y-6">
    <!-- Header + Stepper -->
    <div class="flex flex-wrap items-end justify-between gap-4">
      <div>
        <h1 class="text-[26px] font-semibold tracking-tight text-[var(--fg)]">部署新模型</h1>
        <p class="mt-1 text-[13px] text-[var(--muted)]">
          纯离线向导式生成 <span class="mono">service.yaml</span>、<span class="mono">compose.yaml</span> 与实例
          <span class="mono">.env</span>，自动拉取节点本地镜像与模型权重并执行静态校验。
        </p>
      </div>

      <div class="flex items-center gap-1.5 rounded-xl border border-[var(--border)] bg-[var(--surface)] p-1">
        <button
          v-for="item in [
            { n: 1 as const, label: '1. 节点与模板' },
            { n: 2 as const, label: '2. 资源与实例' },
            { n: 3 as const, label: '3. 预览与部署' },
          ]"
          :key="item.n"
          type="button"
          class="h-8 rounded-lg px-3 text-xs font-medium transition-colors"
          :class="
            step === item.n
              ? 'bg-[#7042B3]/22 text-[var(--accent-ink)]'
              : step > item.n
                ? 'text-emerald-300 hover:bg-[var(--surface-2)]'
                : 'text-[var(--muted)] hover:bg-[var(--surface-2)]'
          "
          @click="goToStep(item.n)"
        >
          {{ item.label }}
        </button>
      </div>
    </div>

    <!-- Error Banner -->
    <div
      v-if="errorMsg"
      class="flex items-start gap-2.5 rounded-xl border border-red-500/45 bg-red-500/12 px-4 py-3 text-xs text-red-200"
    >
      <ShieldAlert :size="16" class="mt-0.5 shrink-0 text-red-400" />
      <span class="break-words">{{ errorMsg }}</span>
    </div>

    <!-- STEP 1: Target Node & Template -->
    <section v-if="step === 1" class="space-y-6">
      <!-- Target Node -->
      <div class="space-y-3 rounded-2xl border border-[var(--border)] bg-[var(--surface)] p-5">
        <div class="flex items-center justify-between">
          <h2 class="text-sm font-semibold text-[var(--fg)]">选择目标在线算力节点</h2>
          <span
            class="mono text-xs"
            :class="
              cluster.nodes.length > 0 && onlineNodes.length === 0 && cluster.alertOfflineCount > 0
                ? 'font-semibold text-red-300'
                : 'text-[var(--muted)]'
            "
          >
            {{ onlineNodes.length }}/{{ cluster.nodes.length }} 可部署
          </span>
        </div>

        <div v-if="cluster.nodes.length === 0" class="rounded-xl border border-dashed border-[var(--border)] p-6 text-center text-xs text-[var(--muted)]">
          暂无已注册算力节点，请先在「节点管理」中注册并上线节点。
        </div>

        <template v-else>
          <div
            v-if="onlineNodes.length === 0"
            class="flex flex-wrap items-center justify-between gap-2 rounded-xl border px-3.5 py-2.5 text-xs"
            :class="
              cluster.alertOfflineCount > 0
                ? 'border-red-500/35 bg-red-500/10 text-red-300'
                : 'border-amber-500/35 bg-amber-500/10 text-amber-300'
            "
          >
            <div class="flex items-center gap-2">
              <WifiOff :size="14" class="shrink-0" aria-hidden="true" />
              <span>
                {{
                  cluster.alertOfflineCount > 0
                    ? `当前暂无可部署的在线节点（${cluster.alertOfflineCount} 台异常离线），请等待节点恢复后再执行部署。`
                    : '当前节点均处于维护中或待接入状态，暂无可部署的在线节点。'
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

          <div class="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
            <button
              v-for="no in sortedNodes"
              :key="no.node.id"
              type="button"
              :disabled="!no.online || no.node.status === 'maintenance'"
              class="flex flex-col gap-2 rounded-xl border p-3.5 text-left transition-colors disabled:cursor-not-allowed disabled:opacity-65"
              :class="
                getNodeStatusMeta(no).isAlert
                  ? 'border-dashed border-red-500/40 bg-red-500/[0.04] text-[var(--muted)]'
                  : selectedNodeId === no.node.id
                    ? 'border-[#7042B3] bg-[#7042B3]/16 text-[var(--fg)]'
                    : 'border-[var(--border)] bg-[var(--field)] text-[var(--fg-2)] hover:border-[var(--border-strong)]'
              "
              @click="onSelectNode(no.node.id)"
            >
              <div class="flex items-center justify-between gap-2">
                <div class="flex min-w-0 items-center gap-2">
                  <WifiOff v-if="getNodeStatusMeta(no).kind === 'offline'" :size="15" class="shrink-0 text-red-400" aria-hidden="true" />
                  <Server v-else :size="15" class="shrink-0 text-[var(--accent-ink)]" />
                  <span class="mono truncate text-sm font-semibold">{{ no.node.id }}</span>
                </div>
                <span
                  class="mono shrink-0 rounded-full border px-2 py-0.5 text-[10.5px]"
                  :class="getNodeStatusMeta(no).badgeClass"
                >
                  {{ getNodeStatusMeta(no).label }}
                </span>
              </div>
              <div class="mono text-[11.5px] text-[var(--muted)]">
                {{ accelDisplay(no.hardware?.accelerator || no.node.accelerator) }} ×{{ no.hardware?.cards.length || no.node.gpu_count }} ·
                <template v-if="getNodeStatusMeta(no).isAlert && nodeOfflineDuration(no, cluster.nowMs)">
                  <span class="text-red-300">已离线 {{ nodeOfflineDuration(no, cluster.nowMs) }}</span>
                </template>
                <template v-else>
                  已用 {{ mibToGiB(no.hardware?.total_vram_used_mib || 0, 0) }} /
                  {{ mibToGiB(no.hardware?.total_vram_total_mib || no.node.gpu_count * no.node.gpu_vram_mib, 0) }} GiB<span v-if="!no.online && no.hardware"> (缓存)</span>
                </template>
              </div>
            </button>
          </div>
        </template>
      </div>

      <!-- Template Selection -->
      <div class="space-y-3 rounded-2xl border border-[var(--border)] bg-[var(--surface)] p-5">
        <div class="flex flex-wrap items-center justify-between gap-2">
          <div>
            <h2 class="text-sm font-semibold text-[var(--fg)]">
              匹配部署模板
              <span class="mono ml-1.5 rounded border border-[var(--border)] bg-[var(--surface-2)] px-1.5 py-0.5 text-[11px] font-normal text-[var(--accent-ink)]">
                节点加速卡：{{ accelDisplay(nodeAccel) }}
              </span>
            </h2>
            <p class="mt-0.5 text-xs text-[var(--muted)]">
              控制面已按目标节点加速卡类型自动筛选推荐模板（模板来自 <span class="mono">GET /api/v1/templates</span>）。
            </p>
          </div>
          <label class="flex items-center gap-2 text-xs text-[var(--fg-2)] cursor-pointer select-none">
            <input v-model="showAllTemplates" type="checkbox" class="h-4 w-4 rounded border-[var(--border)] bg-[var(--field)]" />
            <span>显示全部模板 ({{ templates.length }})</span>
          </label>
        </div>

        <div v-if="loadingMeta" class="py-8 text-center text-xs text-[var(--muted)]">正在加载模板列表…</div>

        <div v-else class="grid gap-3 md:grid-cols-2">
          <button
            v-for="tpl in matchedTemplates"
            :key="tpl.id"
            type="button"
            class="flex flex-col gap-2 rounded-xl border p-4 text-left transition-colors"
            :class="
              selectedTemplateId === tpl.id
                ? 'border-[#7042B3] bg-[#7042B3]/16'
                : 'border-[var(--border)] bg-[var(--field)] hover:border-[var(--border-strong)]'
            "
            @click="onSelectTemplate(tpl)"
          >
            <div class="flex flex-wrap items-center justify-between gap-2">
              <span class="text-sm font-semibold text-[var(--fg)]">{{ tpl.name }}</span>
              <div class="mono flex items-center gap-1.5 text-[10.5px]">
                <span class="rounded border border-[var(--border)] bg-[var(--surface-2)] px-1.5 py-0.5 text-[var(--accent-ink)]">
                  {{ accelDisplay(tpl.accelerator) }}
                </span>
                <span class="rounded border border-[var(--border)] bg-[var(--surface-2)] px-1.5 py-0.5 text-[var(--muted)]">
                  {{ tpl.runtime }}
                </span>
                <span
                  v-if="tpl.multi_instance"
                  class="rounded border border-emerald-500/30 bg-emerald-500/10 px-1.5 py-0.5 text-emerald-300"
                >
                  支持多实例
                </span>
              </div>
            </div>
            <p class="text-xs leading-relaxed text-[var(--muted)]">{{ tpl.description }}</p>
          </button>
        </div>
      </div>

      <div class="flex justify-end">
        <button
          type="button"
          class="inline-flex h-10 items-center gap-2 rounded-xl border border-white/15 bg-[var(--accent-fill)] px-5 text-[13px] font-semibold text-white hover:bg-[#8253C7] disabled:opacity-50"
          :disabled="!selectedNodeId || !selectedTemplateId || !selectedNode?.online"
          @click="goToStep(2)"
        >
          <span>下一步：配置资源与实例</span>
          <ArrowRight :size="15" />
        </button>
      </div>
    </section>

    <!-- STEP 2: Resources, Cards & Instances -->
    <section v-else-if="step === 2" class="space-y-5">
      <div class="grid gap-5 lg:grid-cols-[minmax(0,1.3fr)_minmax(280px,0.9fr)]">
        <!-- Left Form -->
        <div class="space-y-5 rounded-2xl border border-[var(--border)] bg-[var(--surface)] p-5">
          <div class="flex items-center justify-between">
            <h2 class="text-sm font-semibold text-[var(--fg)]">镜像、权重与服务参数</h2>
            <button
              type="button"
              class="inline-flex h-7 items-center gap-1.5 rounded-md border border-[var(--border)] px-2.5 text-xs text-[var(--fg-2)] hover:bg-[var(--surface-2)]"
              :disabled="loadingNodeAssets"
              @click="fetchNodeAssets(selectedNodeId)"
            >
              <RefreshCw :size="12" :class="{ 'animate-spin': loadingNodeAssets }" />
              <span>刷新节点镜像/模型</span>
            </button>
          </div>

          <!-- Offline Image & Model Dir -->
          <div class="grid gap-4 sm:grid-cols-2">
            <div class="space-y-1.5 sm:col-span-2">
              <label for="wiz-image-select" class="flex items-center justify-between text-xs font-semibold text-[var(--fg-2)]">
                <span>本地离线 Docker 镜像（--pull never）</span>
                <span class="mono text-[10.5px] font-normal text-[var(--muted)]">{{ imageOptions.length }} 个可用镜像</span>
              </label>
              <div class="grid gap-2 sm:grid-cols-2">
                <select
                  id="wiz-image-select"
                  :value="imageOptions.some((o) => o.tag === form.image) ? form.image : ''"
                  class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[var(--field)] px-3 text-xs text-[var(--fg)]"
                  @change="form.image = ($event.target as HTMLSelectElement).value"
                >
                  <option value="" disabled>选择节点本地离线镜像…</option>
                  <option v-for="opt in imageOptions" :key="opt.tag" :value="opt.tag">
                    {{ opt.tag }} ({{ opt.sizeText }})
                  </option>
                </select>
                <input
                  v-model="form.image"
                  type="text"
                  placeholder="或输入本地镜像 Tag，如 local/vllm:latest"
                  class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[var(--field)] px-3 text-xs text-[var(--fg)]"
                />
              </div>
            </div>

            <div v-if="needsModelDir" class="space-y-1.5 sm:col-span-2">
              <label for="wiz-model-select" class="flex items-center justify-between text-xs font-semibold text-[var(--fg-2)]">
                <span>模型权重目录（/data/ai/models）</span>
                <span class="mono text-[10.5px] font-normal text-[var(--muted)]">{{ modelDirOptions.length }} 个权重目录</span>
              </label>
              <div class="grid gap-2 sm:grid-cols-2">
                <select
                  id="wiz-model-select"
                  :value="modelDirOptions.some((m) => m.path === form.modelHostDir) ? form.modelHostDir : ''"
                  class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[var(--field)] px-3 text-xs text-[var(--fg)]"
                  @change="onPickModelDir(($event.target as HTMLSelectElement).value)"
                >
                  <option value="" disabled>选择节点模型权重目录…</option>
                  <option v-for="m in modelDirOptions" :key="m.path" :value="m.path">
                    {{ m.name }} ({{ m.path }})
                  </option>
                </select>
                <input
                  v-model="form.modelHostDir"
                  type="text"
                  placeholder="/data/ai/models/..."
                  class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[var(--field)] px-3 text-xs text-[var(--fg)]"
                />
              </div>
            </div>

            <div class="space-y-1">
              <label for="wiz-app-id" class="block text-xs font-semibold text-[var(--fg-2)]">服务 ID（目录名，不含 tp/实例号）</label>
              <input
                id="wiz-app-id"
                v-model="form.appId"
                type="text"
                placeholder="例如 qwen3-32b"
                class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[var(--field)] px-3 text-xs text-[var(--fg)]"
              />
              <p v-if="appIdError" class="text-[11px] text-red-400">{{ appIdError }}</p>
            </div>

            <div class="space-y-1">
              <label for="wiz-app-name" class="block text-xs font-semibold text-[var(--fg-2)]">显示名称</label>
              <input
                id="wiz-app-name"
                v-model="form.appName"
                type="text"
                placeholder="例如 Qwen3-32B (vLLM)"
                class="h-9 w-full rounded-lg border border-[var(--border)] bg-[var(--field)] px-3 text-xs text-[var(--fg)]"
              />
            </div>

            <div class="space-y-1">
              <label for="wiz-port" class="block text-xs font-semibold text-[var(--fg-2)]">服务端口 (SVC_PORT)</label>
              <input
                id="wiz-port"
                v-model="form.port"
                type="text"
                inputmode="numeric"
                class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[var(--field)] px-3 text-xs text-[var(--fg)]"
              />
            </div>

            <div v-if="needsInternalPort" class="space-y-1">
              <label for="wiz-internal-port" class="block text-xs font-semibold text-[var(--fg-2)]">内部通信端口 (SVC_INTERNAL_PORT)</label>
              <input
                id="wiz-internal-port"
                v-model="form.internalPort"
                type="text"
                inputmode="numeric"
                class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[var(--field)] px-3 text-xs text-[var(--fg)]"
              />
            </div>

            <div v-if="needsContainerPort" class="space-y-1">
              <label for="wiz-container-port" class="block text-xs font-semibold text-[var(--fg-2)]">容器内部端口 (SVC_CONTAINER_PORT)</label>
              <input
                id="wiz-container-port"
                v-model="form.containerPort"
                type="text"
                inputmode="numeric"
                class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[var(--field)] px-3 text-xs text-[var(--fg)]"
              />
            </div>

            <div v-if="needsPipeline" class="space-y-1">
              <label for="wiz-pipeline" class="block text-xs font-semibold text-[var(--fg-2)]">PaddleX 管线 (SVC_PIPELINE)</label>
              <input
                id="wiz-pipeline"
                v-model="form.pipeline"
                type="text"
                placeholder="OCR"
                class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[var(--field)] px-3 text-xs text-[var(--fg)]"
              />
            </div>

            <div v-if="templateEnvKeys.has('SVC_SERVED_MODEL_NAME')" class="space-y-1">
              <label for="wiz-served-name" class="block text-xs font-semibold text-[var(--fg-2)]">对外模型名 (SVC_SERVED_MODEL_NAME)</label>
              <input
                id="wiz-served-name"
                v-model="form.servedModelName"
                type="text"
                placeholder="默认同服务 ID"
                class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[var(--field)] px-3 text-xs text-[var(--fg)]"
              />
            </div>

            <div v-if="templateEnvKeys.has('SVC_API_KEY')" class="space-y-1">
              <label for="wiz-api-key" class="block text-xs font-semibold text-[var(--fg-2)]">API Key (SVC_API_KEY)</label>
              <input
                id="wiz-api-key"
                v-model="form.apiKey"
                type="text"
                class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[var(--field)] px-3 text-xs text-[var(--fg)]"
              />
            </div>

            <template v-if="needsLLMParams">
              <div class="space-y-1">
                <label for="wiz-maxlen" class="block text-xs font-semibold text-[var(--fg-2)]">上下文长度 (SVC_MAX_MODEL_LEN)</label>
                <input
                  id="wiz-maxlen"
                  v-model="form.maxModelLen"
                  type="text"
                  inputmode="numeric"
                  class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[var(--field)] px-3 text-xs text-[var(--fg)]"
                />
              </div>

              <div class="space-y-1">
                <label for="wiz-gpu-util" class="block text-xs font-semibold text-[var(--fg-2)]">显存利用率 (SVC_GPU_MEM_UTIL)</label>
                <input
                  id="wiz-gpu-util"
                  v-model="form.gpuMemUtil"
                  type="text"
                  class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[var(--field)] px-3 text-xs text-[var(--fg)]"
                />
              </div>
            </template>

            <div class="space-y-1">
              <label for="wiz-version" class="block text-xs font-semibold text-[var(--fg-2)]">版本号 (SVC_VERSION)</label>
              <input
                id="wiz-version"
                v-model="form.version"
                type="text"
                class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[var(--field)] px-3 text-xs text-[var(--fg)]"
              />
            </div>

            <div class="space-y-1">
              <label for="wiz-restart" class="block text-xs font-semibold text-[var(--fg-2)]">重启策略 (SVC_RESTART_POLICY)</label>
              <select
                id="wiz-restart"
                v-model="form.restartPolicy"
                class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[var(--field)] px-3 text-xs text-[var(--fg)]"
              >
                <option value="unless-stopped">unless-stopped</option>
                <option value="no">no</option>
              </select>
            </div>

            <div v-if="templateEnvKeys.has('SVC_EXTRA_ARGS')" class="space-y-1 sm:col-span-2">
              <label for="wiz-extra-args" class="block text-xs font-semibold text-[var(--fg-2)]">额外启动参数 (SVC_EXTRA_ARGS)</label>
              <input
                id="wiz-extra-args"
                v-model="form.extraArgs"
                type="text"
                placeholder="例如 --enable-chunked-prefill"
                class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[var(--field)] px-3 text-xs text-[var(--fg)]"
              />
            </div>
          </div>
        </div>

        <!-- Right: Multi-instance & Card Picker -->
        <div class="space-y-4">
          <!-- Instance Topology -->
          <div class="space-y-3 rounded-2xl border border-[var(--border)] bg-[var(--surface)] p-5">
            <div class="flex items-center justify-between">
              <div class="flex items-center gap-2">
                <Layers :size="15" class="text-[var(--accent-ink)]" />
                <h2 class="text-sm font-semibold text-[var(--fg)]">单 / 多实例模式</h2>
              </div>
              <span class="mono text-xs text-[var(--muted)]">TP = {{ plannedInstances[0]?.tpSize || form.tpSize }}</span>
            </div>

            <div class="grid grid-cols-2 gap-2">
              <button
                type="button"
                class="h-9 rounded-lg border text-xs font-medium transition-colors"
                :class="
                  !form.multiInstance
                    ? 'border-[#7042B3] bg-[#7042B3]/20 text-[var(--accent-ink)]'
                    : 'border-[var(--border)] bg-[var(--field)] text-[var(--fg-2)]'
                "
                @click="form.multiInstance = false; form.instanceCount = 1"
              >
                单实例部署
              </button>
              <button
                type="button"
                class="h-9 rounded-lg border text-xs font-medium transition-colors"
                :class="
                  form.multiInstance
                    ? 'border-[#7042B3] bg-[#7042B3]/20 text-[var(--accent-ink)]'
                    : 'border-[var(--border)] bg-[var(--field)] text-[var(--fg-2)]'
                "
                @click="form.multiInstance = true"
              >
                多实例模式
              </button>
            </div>

            <div v-if="form.multiInstance" class="flex items-center justify-between gap-3 pt-1">
              <label for="wiz-inst-count" class="text-xs text-[var(--fg-2)]">初始实例数 (1–4)</label>
              <input
                id="wiz-inst-count"
                v-model.number="form.instanceCount"
                type="number"
                min="1"
                max="4"
                class="mono h-8 w-24 rounded-lg border border-[var(--border)] bg-[var(--field)] px-2.5 text-xs text-[var(--fg)]"
              />
            </div>

            <div v-if="plannedInstances.length > 0" class="space-y-1.5 border-t border-[var(--border-soft)] pt-3">
              <p class="mono text-[10.5px] tracking-wider text-[var(--muted)] uppercase">实例分配预览</p>
              <div
                v-for="inst in plannedInstances"
                :key="inst.instId"
                class="mono flex items-center justify-between rounded-lg border border-[var(--border-soft)] bg-[var(--field)] px-2.5 py-1.5 text-[11px]"
              >
                <span class="text-[var(--fg)]">#{{ inst.instId }} ({{ inst.project }})</span>
                <span class="text-[var(--muted)]">
                  :{{ inst.port }}{{ needsAccelCards ? ` · ${accelDisplay(nodeAccel)} ${inst.devices || '未选'} · TP=${inst.tpSize}` : '' }}
                </span>
              </div>
              <p v-if="multiInstanceSplitError" class="text-[11px] text-amber-300">{{ multiInstanceSplitError }}</p>
            </div>
          </div>

          <!-- Accelerator Card Picker -->
          <div v-if="needsAccelCards" class="space-y-3 rounded-2xl border border-[var(--border)] bg-[var(--surface)] p-5">
            <div class="flex items-center justify-between">
              <div class="flex items-center gap-2">
                <Cpu :size="15" class="text-[var(--accent-ink)]" />
                <h2 class="text-sm font-semibold text-[var(--fg)]">勾选加速卡</h2>
              </div>
              <span class="mono text-xs text-[var(--muted)]">已选 {{ selectedCards.length }} 张</span>
            </div>

            <div v-if="nodeCards.length === 0" class="text-xs text-[var(--muted)]">当前节点未上报加速卡明细</div>

            <div v-else class="grid grid-cols-2 gap-2">
              <button
                v-for="card in nodeCards"
                :key="card.index"
                type="button"
                class="flex flex-col gap-1.5 rounded-xl border p-2.5 text-left transition-colors"
                :class="
                  selectedCards.includes(card.index)
                    ? 'border-[#7042B3] bg-[#7042B3]/20 text-[var(--fg)]'
                    : 'border-[var(--border)] bg-[var(--field)] text-[var(--fg-2)] hover:border-[var(--border-strong)]'
                "
                @click="toggleCard(card.index)"
              >
                <div class="flex items-center justify-between gap-1.5">
                  <span class="mono text-xs font-semibold">{{ accelDisplay(nodeAccel) }} {{ card.index }}</span>
                  <span
                    class="grid h-4 w-4 place-items-center rounded border"
                    :class="selectedCards.includes(card.index) ? 'border-[var(--accent-ink)] bg-[var(--accent-fill)] text-white' : 'border-[var(--border-strong)]'"
                  >
                    <Check v-if="selectedCards.includes(card.index)" :size="11" />
                  </span>
                </div>
                <div class="alcor-bar h-1.5">
                  <span
                    class="alcor-bar-fill"
                    :class="card.vram_pct >= 85 ? 'bg-[var(--warn)]' : 'bg-[var(--meter)]'"
                    :style="{ width: `${Math.min(100, Math.round(card.vram_pct))}%` }"
                  />
                </div>
                <div class="mono flex items-center justify-between text-[10px] text-[var(--muted)]">
                  <span>{{ mibToGiB(card.vram_used_mib) }}/{{ mibToGiB(card.vram_total_mib, 0) }}G</span>
                  <span class="truncate max-w-[96px]" :class="card.owners?.length ? 'text-amber-300' : 'text-emerald-400'">
                    {{ card.owners?.length ? card.owners.join(',') : '空闲' }}
                  </span>
                </div>
              </button>
            </div>

            <!-- Card Conflict Warning -->
            <div
              v-if="cardConflicts.length > 0"
              class="space-y-1.5 rounded-xl border border-amber-500/45 bg-amber-500/10 p-3 text-xs text-amber-200"
            >
              <div class="flex items-center gap-1.5 font-semibold text-amber-300">
                <AlertTriangle :size="14" />
                <span>卡冲突预警（所选加速卡当前正被占用）</span>
              </div>
              <ul class="mono space-y-0.5 pl-4 text-[11px]">
                <li v-for="c in cardConflicts" :key="c.index">
                  {{ accelDisplay(nodeAccel) }} {{ c.index }}: {{ c.owners.join(', ') }}
                </li>
              </ul>
              <p v-if="hasLegacyConflict" class="text-[11px] text-amber-300">
                检测到 <span class="mono">(legacy)</span> 存量业务容器，平台严格禁止自动停止；建议换卡或仅保存配置不立即启动。
              </p>
            </div>
          </div>
        </div>
      </div>

      <div class="flex items-center justify-between">
        <button
          type="button"
          class="inline-flex h-10 items-center gap-1.5 rounded-xl border border-[var(--border)] px-4 text-xs font-medium text-[var(--fg-2)] hover:bg-[var(--surface)]"
          @click="goToStep(1)"
        >
          <ArrowLeft :size="14" />
          <span>上一步</span>
        </button>
        <button
          type="button"
          class="inline-flex h-10 items-center gap-2 rounded-xl border border-white/15 bg-[var(--accent-fill)] px-5 text-[13px] font-semibold text-white hover:bg-[#8253C7]"
          @click="goToStep(3)"
        >
          <span>下一步：预览与离线校验</span>
          <ArrowRight :size="15" />
        </button>
      </div>
    </section>

    <!-- STEP 3: Preview, Fine-tune & Deploy -->
    <section v-else class="space-y-5">
      <div class="grid gap-5 lg:grid-cols-[minmax(0,1.4fr)_minmax(280px,0.8fr)]">
        <!-- File Preview & Editor -->
        <div class="flex flex-col overflow-hidden rounded-2xl border border-[var(--border)] bg-[var(--surface)]">
          <div class="flex flex-wrap items-center justify-between gap-2 border-b border-[var(--border-soft)] bg-[var(--surface-2)]/60 px-4 py-2.5">
            <div class="flex flex-wrap items-center gap-1">
              <button
                type="button"
                class="mono inline-flex h-7 items-center gap-1.5 rounded-md px-2.5 text-xs transition-colors"
                :class="activeFileTab === 'service' ? 'bg-[#7042B3]/22 text-[var(--accent-ink)]' : 'text-[var(--muted)] hover:text-[var(--fg)]'"
                @click="activeFileTab = 'service'"
              >
                <FileCode2 :size="13" />
                <span>service.yaml</span>
              </button>
              <button
                type="button"
                class="mono inline-flex h-7 items-center gap-1.5 rounded-md px-2.5 text-xs transition-colors"
                :class="activeFileTab === 'compose' ? 'bg-[#7042B3]/22 text-[var(--accent-ink)]' : 'text-[var(--muted)] hover:text-[var(--fg)]'"
                @click="activeFileTab = 'compose'"
              >
                <FileCode2 :size="13" />
                <span>compose.yaml</span>
              </button>
              <button
                v-for="(p, idx) in plannedInstances"
                :key="p.instId"
                type="button"
                class="mono inline-flex h-7 items-center gap-1.5 rounded-md px-2.5 text-xs transition-colors"
                :class="activeFileTab === `env-${idx}` ? 'bg-[#7042B3]/22 text-[var(--accent-ink)]' : 'text-[var(--muted)] hover:text-[var(--fg)]'"
                @click="activeFileTab = `env-${idx}`"
              >
                <span>instances/{{ p.instId }}.env</span>
              </button>
            </div>

            <button
              type="button"
              class="inline-flex h-7 items-center gap-1 rounded-md border border-[var(--border)] px-2.5 text-[11px] text-[var(--fg-2)] hover:bg-[var(--surface-3)]"
              @click="regeneratePreviews(true); preflightDirty = true"
            >
              <RefreshCw :size="11" />
              <span>按表单重新生成</span>
            </button>
          </div>

          <textarea
            v-if="activeFileTab === 'service'"
            v-model="editedServiceYaml"
            rows="22"
            spellcheck="false"
            class="mono w-full flex-1 resize-y bg-[var(--code)] p-4 text-xs leading-relaxed text-[var(--fg-2)] focus:outline-none"
            @input="userEditedFiles = true"
          />
          <textarea
            v-else-if="activeFileTab === 'compose'"
            v-model="editedComposeYaml"
            rows="22"
            spellcheck="false"
            class="mono w-full flex-1 resize-y bg-[var(--code)] p-4 text-xs leading-relaxed text-[var(--fg-2)] focus:outline-none"
            @input="userEditedFiles = true"
          />
          <textarea
            v-else
            v-model="editedEnvFiles[Number(activeFileTab.slice(4))]"
            rows="22"
            spellcheck="false"
            class="mono w-full flex-1 resize-y bg-[var(--code)] p-4 text-xs leading-relaxed text-[var(--fg-2)] focus:outline-none"
            @input="userEditedFiles = true"
          />
        </div>

        <!-- Deploy Summary & Options -->
        <aside class="flex flex-col gap-4 rounded-2xl border border-[var(--border)] bg-[var(--surface)] p-5">
          <h2 class="text-sm font-semibold text-[var(--fg)]">离线规范核查与下发选项</h2>

          <div class="space-y-2 rounded-xl border border-[var(--border-soft)] bg-[var(--field)] p-3.5 text-xs">
            <div class="flex items-center justify-between">
              <span class="text-[var(--muted)]">目标节点</span>
              <span class="mono text-[var(--fg)]">{{ selectedNodeId }}</span>
            </div>
            <div class="flex items-center justify-between">
              <span class="text-[var(--muted)]">部署目录</span>
              <span class="mono text-[var(--fg)]">/data/ai/apps/{{ form.appId.trim() }}</span>
            </div>
            <div class="flex items-center justify-between">
              <span class="text-[var(--muted)]">实例数量</span>
              <span class="mono text-[var(--fg)]">{{ plannedInstances.length }} ({{ form.multiInstance ? '多实例' : '单实例' }})</span>
            </div>
          </div>

          <div class="space-y-1.5 text-xs">
            <div class="flex items-center gap-2" :class="complianceChecks.pullNever ? 'text-emerald-300' : 'text-red-300'">
              <CheckCircle2 :size="14" />
              <span class="mono">pull_policy: never</span>
            </div>
            <div class="flex items-center gap-2" :class="complianceChecks.offlineVars ? 'text-emerald-300' : 'text-amber-300'">
              <CheckCircle2 :size="14" />
              <span class="mono">HF_HUB_OFFLINE=1 / TRANSFORMERS_OFFLINE=1</span>
            </div>
            <div class="flex items-center gap-2" :class="complianceChecks.alcorLabels ? 'text-emerald-300' : 'text-amber-300'">
              <CheckCircle2 :size="14" />
              <span class="mono">alcorops.managed / devices / port 标签</span>
            </div>
          </div>

          <div class="space-y-3 border-t border-[var(--border-soft)] pt-3">
            <label class="flex items-start gap-2 text-xs text-[var(--fg-2)] cursor-pointer select-none">
              <input v-model="startNow" type="checkbox" class="mt-0.5 h-4 w-4 rounded border-[var(--border)] bg-[var(--field)]" />
              <span>部署并通过离线静态校验后立即启动（使用 <span class="mono">--pull never</span>）</span>
            </label>

            <div
              v-if="startNow && cardConflicts.length > 0"
              class="space-y-2 rounded-xl border border-amber-500/45 bg-amber-500/10 p-3 text-xs"
            >
              <p class="font-semibold text-amber-300">检测到卡冲突</p>
              <label
                class="flex items-start gap-2 select-none"
                :class="hasLegacyConflict ? 'cursor-not-allowed opacity-60' : 'cursor-pointer text-amber-100'"
              >
                <input
                  v-model="stopConflicts"
                  type="checkbox"
                  :disabled="hasLegacyConflict"
                  class="mt-0.5 h-4 w-4 rounded border-[var(--border)] bg-[var(--field)]"
                />
                <span>
                  启动前自动停止冲突的 AlcorOps 纳管服务（<span class="mono">stop_conflicts</span>）
                </span>
              </label>
              <p v-if="hasLegacyConflict" class="text-[11px] text-amber-300">
                因冲突中包含 <span class="mono">(legacy)</span> 存量容器，已强制禁用自动停止。
              </p>
            </div>
          </div>

          <!-- Node-side Preflight Check -->
          <div class="space-y-2.5 rounded-xl border border-[var(--border)] bg-[var(--field)] p-3.5 text-xs">
            <div class="flex items-center justify-between gap-2">
              <div class="flex items-center gap-1.5 font-semibold text-[var(--fg)]">
                <Loader2 v-if="preflightLoading" :size="14" class="animate-spin text-amber-300" />
                <ShieldCheck v-else-if="preflightResult?.ok && !preflightDirty" :size="14" class="text-emerald-400" />
                <XCircle v-else-if="preflightResult && !preflightResult.ok" :size="14" class="text-red-400" />
                <ShieldAlert v-else :size="14" class="text-amber-300" />
                <span>节点侧预检</span>
              </div>
              <button
                type="button"
                class="inline-flex h-6 items-center gap-1 rounded border border-[var(--border)] px-2 text-[11px] text-[var(--fg-2)] hover:bg-[var(--surface-2)] disabled:opacity-50"
                :disabled="preflightLoading"
                @click="runDeployPreflight"
              >
                <RefreshCw :size="11" :class="{ 'animate-spin': preflightLoading }" />
                <span>{{ preflightLoading ? '检查中…' : '重新预检' }}</span>
              </button>
            </div>

            <p v-if="preflightDirty && preflightResult" class="text-[11px] text-amber-300">
              配置已修改，提交前将自动或手动重新预检。
            </p>
            <p v-if="preflightError" class="text-[11px] text-red-300 break-words">
              预检调用失败：{{ preflightError }}
            </p>
            <template v-else-if="preflightResult">
              <ul v-if="preflightResult.errors?.length" class="space-y-1 text-[11px] text-red-300">
                <li v-for="(msg, i) in preflightResult.errors" :key="`err-${i}`">• {{ msg }}</li>
              </ul>
              <div class="space-y-1.5">
                <div
                  v-for="inst in preflightResult.instances"
                  :key="inst.instance_id"
                  class="rounded-lg border px-2.5 py-2"
                  :class="inst.ok ? 'border-emerald-500/25 bg-emerald-500/5' : 'border-red-500/35 bg-red-500/10'"
                >
                  <div class="mono flex items-center justify-between text-[11px]">
                    <span class="font-medium text-[var(--fg)]">{{ inst.ref }}</span>
                    <span :class="inst.ok ? 'text-emerald-300' : 'text-red-300'">
                      {{ inst.ok ? '通过' : '阻断' }}
                    </span>
                  </div>
                  <p v-if="inst.port || inst.devices" class="mono mt-0.5 text-[10.5px] text-[var(--muted)]">
                    {{ inst.port ? `:${inst.port}` : '' }}{{ inst.port && inst.devices ? ' · ' : '' }}{{ inst.devices ? `卡 ${inst.devices}` : '' }}
                  </p>
                  <ul v-if="inst.errors?.length" class="mt-1 space-y-0.5 text-[11px] text-red-300">
                    <li v-for="(e, idx) in inst.errors" :key="idx">• {{ e }}</li>
                  </ul>
                  <ul v-if="inst.warnings?.length" class="mt-1 space-y-0.5 text-[11px] text-amber-300">
                    <li v-for="(w, idx) in inst.warnings" :key="idx">! {{ w }}</li>
                  </ul>
                </div>
              </div>
            </template>
          </div>

          <p class="mt-auto text-[11px] leading-relaxed text-[var(--muted)]">
            若本地离线镜像不存在、权重目录缺失或 <span class="mono">docker compose config --quiet</span> 不通过，节点代理将自动回滚清理目录并报告错误。
          </p>
        </aside>
      </div>

      <div class="flex items-center justify-between">
        <button
          type="button"
          class="inline-flex h-10 items-center gap-1.5 rounded-xl border border-[var(--border)] px-4 text-xs font-medium text-[var(--fg-2)] hover:bg-[var(--surface)]"
          :disabled="submitting"
          @click="goToStep(2)"
        >
          <ArrowLeft :size="14" />
          <span>上一步</span>
        </button>

        <button
          type="button"
          class="inline-flex h-10 items-center gap-2 rounded-xl border border-white/15 bg-[var(--accent-fill)] px-6 text-[13px] font-semibold text-white hover:bg-[#8253C7] disabled:opacity-50"
          :disabled="submitting"
          @click="handleDeploy"
        >
          <Rocket :size="15" />
          <span>{{ submitting ? '正在离线校验并下发…' : startNow ? '部署校验并立即启动' : '仅离线校验并写入配置' }}</span>
        </button>
      </div>
    </section>
  </div>
</template>
