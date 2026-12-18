<script setup lang="ts">
import { computed, onBeforeUnmount, reactive, ref, watch } from 'vue'
import { AlertCircle, Check, Layers, Loader2, Save, ShieldCheck, Wrench, X, XCircle } from 'lucide-vue-next'
import * as api from '@/api/client'
import type { AppSummary, ConfigurableEnv, DockerImageInfo, InstanceSummary, PreflightResponse } from '@/api/types'
import { useClusterStore } from '@/stores/cluster'
import { useToastStore } from '@/stores/toast'
import { accelDisplay, formatBytes, mibToGiB, parseDeviceIndices } from '@/utils/format'

const props = defineProps<{
  open: boolean
  nodeId: string
  app: AppSummary | null
  instance: InstanceSummary | null
}>()

const emit = defineEmits<{
  close: []
  saved: []
}>()

const cluster = useClusterStore()
const toast = useToastStore()

const form = reactive<Record<string, string>>({})
const original = reactive<Record<string, string>>({})
const note = ref('')
const saving = ref(false)
const togglingMulti = ref(false)
const errorMsg = ref('')
const nodeImages = ref<DockerImageInfo[]>([])
const preflightLoading = ref(false)
const preflightResult = ref<PreflightResponse | null>(null)
const preflightError = ref('')
const stopConflicts = ref(false)

const nodeOverview = computed(() => cluster.nodes.find((n) => n.node.id === props.nodeId) ?? null)
const nodeOnline = computed(() => Boolean(nodeOverview.value?.online))
const liveApp = computed(
  () => nodeOverview.value?.apps?.find((a) => a.id === props.app?.id) ?? props.app,
)
const isMultiInstance = computed(() => Boolean(liveApp.value?.multi_instance))
const nodeCards = computed(() => nodeOverview.value?.hardware?.cards ?? [])
const accelType = computed(
  () => props.app?.accelerator?.type || nodeOverview.value?.hardware?.accelerator || nodeOverview.value?.node.accelerator || '',
)

const fields = computed<ConfigurableEnv[]>(() => props.app?.configurable_envs ?? [])

const hasTpKey = computed(() => {
  if (!props.instance) return false
  return (
    fields.value.some((f) => f.key === 'SVC_TP_SIZE') ||
    Object.prototype.hasOwnProperty.call(props.instance.env_masked ?? {}, 'SVC_TP_SIZE')
  )
})

const imageOptions = computed(() => {
  const tags: string[] = []
  for (const img of nodeImages.value) {
    for (const tag of img.repo_tags ?? []) {
      if (tag && tag !== '<none>:<none>') {
        tags.push(`${tag} (${formatBytes(img.size_bytes)})`)
      }
    }
  }
  return nodeImages.value.flatMap((img) =>
    (img.repo_tags ?? []).filter((t) => t && t !== '<none>:<none>'),
  )
})

const changedEntries = computed(() => {
  const diffs: { key: string; label: string; from: string; to: string }[] = []
  for (const f of fields.value) {
    const cur = String(form[f.key] ?? '').trim()
    const orig = String(original[f.key] ?? '').trim()
    if (orig === '***' && (cur === '***' || cur === '')) continue
    if (cur !== orig) {
      diffs.push({ key: f.key, label: f.label || f.key, from: orig || '(空)', to: cur || '(空)' })
    }
  }
  return diffs
})

function selectedDeviceIndices(key: string): number[] {
  return parseDeviceIndices(form[key])
}

function toggleDevice(key: string, idx: number) {
  const current = new Set(selectedDeviceIndices(key))
  if (current.has(idx)) {
    current.delete(idx)
  } else {
    current.add(idx)
  }
  const sorted = Array.from(current).sort((a, b) => a - b)
  form[key] = sorted.join(',')

  // Auto-sync SVC_TP_SIZE when card selection changes
  if (key === 'SVC_DEVICES' && hasTpKey.value && sorted.length > 0) {
    form['SVC_TP_SIZE'] = String(sorted.length)
  }
}

function initForm() {
  errorMsg.value = ''
  note.value = ''
  preflightResult.value = null
  preflightError.value = ''
  stopConflicts.value = false
  for (const k of Object.keys(form)) delete form[k]
  for (const k of Object.keys(original)) delete original[k]

  if (!props.instance || !props.app) return
  const masked = props.instance.env_masked ?? {}
  for (const f of props.app.configurable_envs ?? []) {
    const v = masked[f.key] ?? ''
    form[f.key] = v
    original[f.key] = v
  }
}

const preflightReport = computed(() => preflightResult.value?.instances?.[0] ?? null)
const hasManageableConflicts = computed(() => {
  const conflicts = preflightReport.value?.conflicts ?? []
  if (conflicts.length === 0) return false
  return conflicts.every((c) => (c.details ?? []).every((d) => d.managed))
})

async function runInstancePreflight(updatesOverride?: Record<string, string>): Promise<PreflightResponse | null> {
  if (!props.app || !props.instance || !nodeOnline.value) return null
  const updates = updatesOverride ?? validateBeforeSubmit()
  if (!updates) return null
  preflightLoading.value = true
  preflightError.value = ''
  try {
    const res = await api.preflightInstance(props.nodeId, props.app.id, props.instance.instance_id, {
      updates,
      stop_conflicts: stopConflicts.value,
    })
    preflightResult.value = res
    return res
  } catch (err) {
    preflightResult.value = null
    preflightError.value = err instanceof Error ? err.message : String(err)
    return null
  } finally {
    preflightLoading.value = false
  }
}

async function fetchImages() {
  if (!props.nodeId || !nodeOnline.value) {
    nodeImages.value = []
    return
  }
  try {
    nodeImages.value = await api.listNodeImages(props.nodeId)
  } catch {
    nodeImages.value = []
  }
}

function validateBeforeSubmit(): Record<string, string> | null {
  const updates: Record<string, string> = {}
  for (const f of fields.value) {
    const val = String(form[f.key] ?? '').trim()
    const orig = String(original[f.key] ?? '').trim()
    if (orig === '***' && (val === '***' || val === '')) continue
    if (val === orig) continue

    if (f.type === 'port' && val !== '') {
      const p = Number(val)
      if (!Number.isInteger(p) || p < 1 || p > 65535) {
        errorMsg.value = `${f.label || f.key} 必须为 1–65535 之间的整数`
        return null
      }
    }
    if (f.type === 'int' && val !== '') {
      if (!/^-?\d+$/.test(val)) {
        errorMsg.value = `${f.label || f.key} 必须为整数`
        return null
      }
    }
    if (f.type === 'float' && val !== '') {
      const num = Number(val)
      if (Number.isNaN(num)) {
        errorMsg.value = `${f.label || f.key} 必须为合法数字`
        return null
      }
    }
    updates[f.key] = val
  }
  if (Object.keys(updates).length === 0) {
    errorMsg.value = '未检测到任何配置变更'
    return null
  }
  return updates
}

async function submit(andRecreate: boolean) {
  if (!props.app || !props.instance) return
  if (!nodeOnline.value) {
    errorMsg.value = '节点当前离线，暂无法保存配置或触发重建'
    return
  }
  errorMsg.value = ''
  const updates = validateBeforeSubmit()
  if (!updates) return

  saving.value = true
  try {
    if (andRecreate) {
      const pf = await runInstancePreflight(updates)
      if (!pf || !pf.ok) {
        const instErr = pf?.instances?.[0]?.errors?.[0]
        errorMsg.value = pf?.errors?.[0] || instErr || preflightError.value || '节点侧预检未通过，已中止保存与重建'
        return
      }
    }

    await api.updateInstanceConfig(props.nodeId, props.app.id, props.instance.instance_id, {
      updates,
      apply: false,
      snapshot: true,
      note: note.value.trim(),
    })

    if (andRecreate) {
      toast.push('success', '配置已保存并生成快照', '正在异步重建容器…', 3500)
      await cluster.triggerInstanceAction(props.nodeId, props.app.id, props.instance.instance_id, 'recreate', {
        snapshot: false,
        stop_conflicts: stopConflicts.value,
      })
    } else {
      toast.push('success', '配置已保存（标待重启）', `${props.instance.ref} 已写入新配置并生成快照`)
    }

    await cluster.refreshNow(false)
    emit('saved')
    emit('close')
  } catch (err) {
    errorMsg.value = err instanceof Error ? err.message : String(err)
  } finally {
    saving.value = false
  }
}

async function handleToggleMultiInstance() {
  if (!props.app || togglingMulti.value || !nodeOnline.value) return
  errorMsg.value = ''
  togglingMulti.value = true
  try {
    const resp = await api.updateAppSettings(props.nodeId, props.app.id, {
      multi_instance: !isMultiInstance.value,
    })
    toast.push(
      'success',
      resp.multi_instance ? `已开启 ${props.app.id} 多实例模式` : `已关闭 ${props.app.id} 多实例模式`,
    )
    await cluster.refreshNow(false)
  } catch (err) {
    errorMsg.value = err instanceof Error ? err.message : String(err)
  } finally {
    togglingMulti.value = false
  }
}

function onKeydown(e: KeyboardEvent) {
  if (e.key === 'Escape' && props.open && !saving.value) {
    emit('close')
  }
}

watch(
  () => [props.open, props.instance?.ref] as const,
  ([isOpen, nextRef], oldVal) => {
    const wasOpen = oldVal?.[0] ?? false
    const prevRef = oldVal?.[1]
    if (isOpen) {
      if (!wasOpen || nextRef !== prevRef) {
        initForm()
        void fetchImages()
      }
      if (!wasOpen) {
        window.addEventListener('keydown', onKeydown)
      }
    } else if (wasOpen) {
      window.removeEventListener('keydown', onKeydown)
    }
  },
)

onBeforeUnmount(() => {
  window.removeEventListener('keydown', onKeydown)
})
</script>

<template>
  <Teleport to="body">
    <Transition name="modal-fade">
      <div
        v-if="open && app && instance"
        class="fixed inset-0 z-[70] flex items-center justify-center bg-[var(--scrim)] p-4 backdrop-blur-[2px]"
        role="dialog"
        aria-modal="true"
        @click.self="!saving && emit('close')"
      >
        <div
          class="modal-panel flex max-h-[90vh] w-full max-w-[880px] flex-col overflow-hidden rounded-2xl border border-[var(--border)] bg-[var(--bg-elev)] shadow-[0_24px_64px_var(--shadow-lg)]"
        >
          <!-- Head -->
          <div class="flex items-start justify-between gap-4 border-b border-[var(--border-soft)] px-6 py-4">
            <div>
              <h2 class="text-[18px] font-semibold tracking-tight text-[var(--fg)]">
                编辑实例配置 · {{ app.name }}
              </h2>
              <p class="mono mt-0.5 text-xs text-[var(--muted)]">
                {{ nodeId }} · {{ instance.ref }} · 仅允许修改 service.yaml configurable_envs 白名单字段
              </p>
            </div>
            <button
              type="button"
              class="grid h-8 w-8 place-items-center rounded-lg border border-[var(--border)] text-[var(--muted)] transition-colors hover:bg-[var(--surface-2)] hover:text-[var(--fg)]"
              :disabled="saving"
              @click="emit('close')"
            >
              <X :size="16" />
            </button>
          </div>

          <!-- Body -->
          <div class="grid flex-1 grid-cols-1 gap-5 overflow-y-auto p-6 lg:grid-cols-[minmax(0,1.35fr)_minmax(240px,0.85fr)]">
            <!-- Form fields -->
            <div class="space-y-4">
              <div
                v-if="!nodeOnline"
                class="flex items-start gap-2 rounded-xl border border-red-500/45 bg-red-500/12 px-3.5 py-2.5 text-xs text-red-300"
              >
                <AlertCircle :size="15" class="mt-0.5 shrink-0 text-red-400" />
                <span>目标节点当前离线，暂无法执行预检、保存配置或重建容器。</span>
              </div>

              <div
                v-if="errorMsg"
                class="flex items-start gap-2 rounded-xl border border-red-500/45 bg-red-500/12 px-3.5 py-2.5 text-xs text-red-200"
              >
                <AlertCircle :size="15" class="mt-0.5 shrink-0 text-red-400" />
                <span>{{ errorMsg }}</span>
              </div>

              <div v-if="fields.length === 0" class="rounded-xl border border-dashed border-[var(--border)] p-6 text-center text-sm text-[var(--muted)]">
                该服务的 service.yaml 未声明可配置字段（configurable_envs）。
              </div>

              <div v-else class="grid grid-cols-1 gap-4 sm:grid-cols-2">
                <div
                  v-for="field in fields"
                  :key="field.key"
                  class="space-y-1.5"
                  :class="{ 'sm:col-span-2': field.type === 'devices' || field.type === 'image' || field.key === 'SVC_EXTRA_ARGS' }"
                >
                  <label :for="`cfg-${field.key}`" class="flex items-center justify-between text-xs font-semibold text-[var(--fg-2)]">
                    <span>{{ field.label || field.key }}</span>
                    <span class="mono text-[10.5px] font-normal text-[var(--muted)]">{{ field.key }}</span>
                  </label>

                  <!-- Device Card Picker -->
                  <template v-if="field.type === 'devices'">
                    <div v-if="nodeCards.length > 0" class="grid grid-cols-2 gap-2 sm:grid-cols-4">
                      <button
                        v-for="card in nodeCards"
                        :key="card.index"
                        type="button"
                        class="flex items-center gap-2 rounded-lg border px-2.5 py-2 text-left transition-colors"
                        :class="
                          selectedDeviceIndices(field.key).includes(card.index)
                            ? 'border-[#7042B3] bg-[#7042B3]/20 text-[var(--accent-ink)]'
                            : 'border-[var(--border)] bg-[var(--field)] text-[var(--fg-2)] hover:border-[var(--border-strong)]'
                        "
                        @click="toggleDevice(field.key, card.index)"
                      >
                        <span
                          class="grid h-4 w-4 shrink-0 place-items-center rounded border text-[10px]"
                          :class="
                            selectedDeviceIndices(field.key).includes(card.index)
                              ? 'border-[var(--accent-ink)] bg-[var(--accent-fill)] text-white'
                              : 'border-[var(--border-strong)]'
                          "
                        >
                          <Check v-if="selectedDeviceIndices(field.key).includes(card.index)" :size="11" />
                        </span>
                        <span class="min-w-0 flex-1">
                          <span class="mono block text-xs font-semibold">
                            {{ accelDisplay(accelType) }} {{ card.index }}
                          </span>
                          <span class="mono block truncate text-[10px] text-[var(--muted)]">
                            {{ mibToGiB(card.vram_used_mib) }}G · {{ card.owners?.length ? card.owners.join(',') : '空闲' }}
                          </span>
                        </span>
                      </button>
                    </div>
                    <input
                      :id="`cfg-${field.key}`"
                      v-model="form[field.key]"
                      type="text"
                      placeholder="例如 0,1"
                      class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[var(--field)] px-3 text-[13px] text-[var(--fg)]"
                    />
                    <p class="text-[11px] text-[var(--muted)]">
                      勾选加速卡时将自动联动更新 <span class="mono">SVC_TP_SIZE</span>（可在下方手动覆写）。
                    </p>
                  </template>

                  <!-- Enum select -->
                  <template v-else-if="field.type === 'enum' && field.options?.length">
                    <select
                      :id="`cfg-${field.key}`"
                      v-model="form[field.key]"
                      class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[var(--field)] px-3 text-[13px] text-[var(--fg)]"
                    >
                      <option v-for="opt in field.options" :key="opt" :value="opt">
                        {{ opt }}
                      </option>
                    </select>
                  </template>

                  <!-- Image with local datalist -->
                  <template v-else-if="field.type === 'image'">
                    <input
                      :id="`cfg-${field.key}`"
                      v-model="form[field.key]"
                      type="text"
                      :list="`datalist-${field.key}`"
                      class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[var(--field)] px-3 text-[13px] text-[var(--fg)]"
                    />
                    <datalist :id="`datalist-${field.key}`">
                      <option v-for="tag in imageOptions" :key="tag" :value="tag" />
                    </datalist>
                  </template>

                  <!-- Port / Int / Float / String -->
                  <template v-else>
                    <input
                      :id="`cfg-${field.key}`"
                      v-model="form[field.key]"
                      type="text"
                      :inputmode="field.type === 'port' || field.type === 'int' ? 'numeric' : field.type === 'float' ? 'decimal' : undefined"
                      :placeholder="original[field.key] === '***' ? '保持 *** 不变或输入新值' : ''"
                      class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[var(--field)] px-3 text-[13px] text-[var(--fg)]"
                    />
                  </template>
                </div>
              </div>
            </div>

            <!-- Right Diff & Note Preview -->
            <aside class="flex flex-col gap-3 rounded-xl border border-[var(--border)] bg-[var(--surface)] p-4">
              <h3 class="text-xs font-semibold tracking-wide text-[var(--fg-2)]">变更预览</h3>

              <div v-if="changedEntries.length === 0" class="rounded-lg border border-dashed border-[var(--border)] p-4 text-center text-xs text-[var(--muted)]">
                尚未修改任何字段
              </div>

              <div v-else class="max-h-56 space-y-2 overflow-y-auto">
                <div
                  v-for="diff in changedEntries"
                  :key="diff.key"
                  class="rounded-lg border border-[var(--border-soft)] bg-[var(--field)] p-2.5 text-xs"
                >
                  <div class="font-medium text-[var(--fg)]">
                    {{ diff.label }}
                    <span class="mono ml-1 text-[10px] text-[var(--muted)]">{{ diff.key }}</span>
                  </div>
                  <div class="mono mt-1 flex flex-wrap items-center gap-1.5 text-[11px]">
                    <span class="text-red-300/80 line-through">{{ diff.from }}</span>
                    <span class="text-[var(--muted)]">→</span>
                    <span class="text-emerald-300">{{ diff.to }}</span>
                  </div>
                </div>
              </div>

              <div class="rounded-lg border border-[var(--border-soft)] bg-[var(--field)] p-3 text-xs space-y-2">
                <div class="flex items-center justify-between gap-2">
                  <span class="flex items-center gap-1.5 font-medium text-[var(--fg-2)]">
                    <Layers :size="13" class="text-[var(--accent-ink)]" />
                    <span>多实例模式</span>
                  </span>
                  <span
                    class="mono rounded-full border px-2 py-0.5 text-[10px]"
                    :class="isMultiInstance ? 'border-emerald-500/35 bg-emerald-500/12 text-emerald-300' : 'border-[var(--border)] text-[var(--muted)]'"
                  >
                    {{ isMultiInstance ? '已开启' : '单实例' }}
                  </span>
                </div>
                <button
                  type="button"
                  class="h-7 w-full rounded-md border border-[var(--border)] bg-[var(--surface-2)] text-[11.5px] font-medium text-[var(--fg-2)] transition-colors hover:border-[#7042B3]/60 hover:text-[var(--accent-ink)] disabled:cursor-not-allowed disabled:opacity-50"
                  :disabled="!nodeOnline || togglingMulti || saving"
                  @click="handleToggleMultiInstance"
                >
                  {{ togglingMulti ? '更新中…' : isMultiInstance ? '切回单实例模式' : '开启多实例（解锁 + 新增实例）' }}
                </button>
              </div>

              <!-- Node-side Preflight -->
              <div class="space-y-2 rounded-lg border border-[var(--border-soft)] bg-[var(--field)] p-3 text-xs">
                <div class="flex items-center justify-between gap-2">
                  <span class="flex items-center gap-1.5 font-medium text-[var(--fg-2)]">
                    <Loader2 v-if="preflightLoading" :size="13" class="animate-spin text-amber-300" />
                    <ShieldCheck v-else-if="preflightResult?.ok" :size="13" class="text-emerald-400" />
                    <XCircle v-else-if="preflightResult && !preflightResult.ok" :size="13" class="text-red-400" />
                    <ShieldCheck v-else :size="13" class="text-[var(--muted)]" />
                    <span>节点侧预检</span>
                  </span>
                  <button
                    type="button"
                    class="h-6 rounded border border-[var(--border)] px-2 text-[11px] text-[var(--fg-2)] hover:bg-[var(--surface-2)] disabled:cursor-not-allowed disabled:opacity-50"
                    :disabled="!nodeOnline || preflightLoading || saving || changedEntries.length === 0"
                    @click="runInstancePreflight()"
                  >
                    {{ preflightLoading ? '检查中…' : '执行预检' }}
                  </button>
                </div>

                <p v-if="preflightError" class="text-[11px] text-red-300 break-words">{{ preflightError }}</p>
                <template v-else-if="preflightResult">
                  <p v-if="preflightResult.ok" class="text-[11px] text-emerald-300">
                    镜像、模型路径、端口与配置校验通过。
                  </p>
                  <ul v-if="preflightResult.errors?.length" class="space-y-0.5 text-[11px] text-red-300">
                    <li v-for="(e, i) in preflightResult.errors" :key="i">• {{ e }}</li>
                  </ul>
                  <ul v-if="preflightReport?.errors?.length" class="space-y-0.5 text-[11px] text-red-300">
                    <li v-for="(e, i) in preflightReport.errors" :key="`ie-${i}`">• {{ e }}</li>
                  </ul>
                  <ul v-if="preflightReport?.warnings?.length" class="space-y-0.5 text-[11px] text-amber-300">
                    <li v-for="(w, i) in preflightReport.warnings" :key="`iw-${i}`">! {{ w }}</li>
                  </ul>
                </template>
                <label
                  v-if="hasManageableConflicts"
                  class="flex items-start gap-2 pt-1 text-[11px] text-amber-200 cursor-pointer select-none"
                >
                  <input
                    v-model="stopConflicts"
                    type="checkbox"
                    class="mt-0.5 h-3.5 w-3.5 rounded border-[var(--border)] bg-[var(--field)]"
                  />
                  <span>重建前自动停止冲突的 AlcorOps 纳管实例</span>
                </label>
              </div>

              <div class="mt-auto space-y-1.5 pt-2">
                <label for="cfg-note" class="block text-xs font-medium text-[var(--fg-2)]">变更备注（可选）</label>
                <input
                  id="cfg-note"
                  v-model="note"
                  type="text"
                  placeholder="例如 调整卡号至 2,3 提升显存上限"
                  class="h-9 w-full rounded-lg border border-[var(--border)] bg-[var(--field)] px-3 text-xs text-[var(--fg)]"
                />
              </div>

              <p class="text-[11px] leading-relaxed text-[var(--muted)]">
                「仅保存」将写入 <span class="mono">instances/{{ instance.instance_id }}.env</span> 并生成版本快照，列表中标记配置漂移；「保存并立即重建」随后触发异步容器重建。
              </p>
            </aside>
          </div>

          <!-- Foot -->
          <div class="flex flex-wrap items-center justify-end gap-2 border-t border-[var(--border-soft)] bg-[var(--surface)] px-6 py-3.5">
            <button
              type="button"
              class="h-9 rounded-lg border border-[var(--border)] px-3.5 text-[13px] font-medium text-[var(--fg-2)] transition-colors hover:bg-[var(--surface-2)]"
              :disabled="saving"
              @click="emit('close')"
            >
              取消
            </button>
            <button
              type="button"
              class="inline-flex h-9 items-center gap-1.5 rounded-lg border border-[var(--border-strong)] bg-[var(--surface-2)] px-4 text-[13px] font-semibold text-[var(--fg)] transition-colors hover:bg-[var(--surface-3)] disabled:cursor-not-allowed disabled:opacity-50"
              :disabled="!nodeOnline || saving || changedEntries.length === 0"
              @click="submit(false)"
            >
              <Save :size="14" />
              <span>仅保存（标待重启）</span>
            </button>
            <button
              type="button"
              class="inline-flex h-9 items-center gap-1.5 rounded-lg border border-white/15 bg-[var(--accent-fill)] px-4 text-[13px] font-semibold text-white transition-colors hover:bg-[#8253C7] disabled:cursor-not-allowed disabled:opacity-50"
              :disabled="!nodeOnline || saving || changedEntries.length === 0"
              @click="submit(true)"
            >
              <Wrench :size="14" />
              <span>{{ saving ? '提交中…' : '保存并立即重建' }}</span>
            </button>
          </div>
        </div>
      </div>
    </Transition>
  </Teleport>
</template>
