<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { AlertCircle, Check, Plus, X } from 'lucide-vue-next'
import * as api from '@/api/client'
import type { AppSummary } from '@/api/types'
import { useClusterStore } from '@/stores/cluster'
import { useToastStore } from '@/stores/toast'
import { accelDisplay, mibToGiB } from '@/utils/format'

const props = defineProps<{
  open: boolean
  nodeId: string
  app: AppSummary | null
}>()

const emit = defineEmits<{
  close: []
  created: []
}>()

const cluster = useClusterStore()
const toast = useToastStore()

const instanceId = ref('')
const cloneFrom = ref('1')
const port = ref('')
const selectedCards = ref<number[]>([])
const startNow = ref(false)
const submitting = ref(false)
const errorMsg = ref('')

const nodeOverview = computed(() => cluster.nodes.find((n) => n.node.id === props.nodeId) ?? null)
const nodeOnline = computed(() => Boolean(nodeOverview.value?.online))
const nodeCards = computed(() => nodeOverview.value?.hardware?.cards ?? [])
const accelType = computed(
  () => props.app?.accelerator?.type || nodeOverview.value?.hardware?.accelerator || nodeOverview.value?.node.accelerator || '',
)

function suggestNextId(app: AppSummary): string {
  let max = 0
  for (const inst of app.instances ?? []) {
    const n = Number(inst.instance_id)
    if (Number.isInteger(n) && n > max) max = n
  }
  return String(max + 1)
}

function suggestNextPort(app: AppSummary): string {
  const usedPorts = new Set<number>()
  for (const a of cluster.allApps) {
    if (a.node_id !== props.nodeId) continue
    for (const i of a.instances ?? []) {
      const p = Number(i.port)
      if (Number.isInteger(p) && p > 0) usedPorts.add(p)
    }
  }
  const basePort = Number(app.instances?.[0]?.port || 8000) || 8000
  let candidate = basePort + 1
  while (usedPorts.has(candidate) && candidate < 65535) {
    candidate += 1
  }
  return String(candidate)
}

function toggleCard(idx: number) {
  const set = new Set(selectedCards.value)
  if (set.has(idx)) set.delete(idx)
  else set.add(idx)
  selectedCards.value = Array.from(set).sort((a, b) => a - b)
}

watch(
  () => [props.open, props.app?.id],
  ([isOpen]) => {
    if (isOpen && props.app) {
      errorMsg.value = ''
      instanceId.value = suggestNextId(props.app)
      cloneFrom.value = props.app.instances?.[0]?.instance_id || '1'
      port.value = suggestNextPort(props.app)
      selectedCards.value = []
      startNow.value = false
    }
  },
)

async function handleCreate() {
  if (!props.app) return
  if (!nodeOnline.value) {
    errorMsg.value = '目标节点当前离线，暂无法创建新实例'
    return
  }
  errorMsg.value = ''
  const id = instanceId.value.trim()
  if (!id || !/^[a-zA-Z0-9_-]+$/.test(id)) {
    errorMsg.value = '实例 ID 仅支持数字、字母、下划线或连字符'
    return
  }

  const updates: Record<string, string> = {}
  const portVal = String(port.value ?? '').trim()
  if (portVal) {
    updates[props.app.network?.port_env || 'SVC_PORT'] = portVal
  }
  if (selectedCards.value.length > 0) {
    updates['SVC_DEVICES'] = selectedCards.value.join(',')
    updates['SVC_TP_SIZE'] = String(selectedCards.value.length)
  }

  submitting.value = true
  try {
    const created = await api.createInstance(props.nodeId, props.app.id, {
      instance_id: id,
      clone_from: cloneFrom.value,
      updates,
      start: startNow.value,
    })
    toast.push('success', `实例 ${created.ref} 已创建`, startNow.value ? '已触发启动' : '已写入配置，可随时在列表中启动')
    await cluster.refreshNow(false)
    emit('created')
    emit('close')
  } catch (err) {
    errorMsg.value = err instanceof Error ? err.message : String(err)
  } finally {
    submitting.value = false
  }
}
</script>

<template>
  <Teleport to="body">
    <Transition name="modal-fade">
      <div
        v-if="open && app"
        class="fixed inset-0 z-[70] flex items-center justify-center bg-[var(--scrim)] p-4 backdrop-blur-[2px]"
        role="dialog"
        aria-modal="true"
        @click.self="!submitting && emit('close')"
      >
        <div
          class="modal-panel w-full max-w-[540px] overflow-hidden rounded-2xl border border-[var(--border)] bg-[var(--bg-elev)] shadow-[0_24px_64px_var(--shadow-lg)]"
        >
          <div class="flex items-start justify-between gap-4 border-b border-[var(--border-soft)] px-5 py-4">
            <div>
              <h2 class="text-[17px] font-semibold text-[var(--fg)]">新增服务实例 · {{ app.name }}</h2>
              <p class="mono mt-0.5 text-xs text-[var(--muted)]">{{ nodeId }} · 克隆已有实例配置并分配独立端口与加速卡</p>
            </div>
            <button
              type="button"
              class="grid h-8 w-8 place-items-center rounded-lg border border-[var(--border)] text-[var(--muted)] hover:bg-[var(--surface-2)] hover:text-[var(--fg)]"
              :disabled="submitting"
              @click="emit('close')"
            >
              <X :size="16" />
            </button>
          </div>

          <form class="space-y-4 p-5" @submit.prevent="handleCreate">
            <div
              v-if="!nodeOnline"
              class="flex items-start gap-2 rounded-xl border border-red-500/45 bg-red-500/12 px-3 py-2 text-xs text-red-300"
            >
              <AlertCircle :size="14" class="mt-0.5 shrink-0 text-red-400" />
              <span>目标节点当前离线，暂无法创建新实例。</span>
            </div>

            <div
              v-if="errorMsg"
              class="flex items-start gap-2 rounded-xl border border-red-500/45 bg-red-500/12 px-3 py-2 text-xs text-red-200"
            >
              <AlertCircle :size="14" class="mt-0.5 shrink-0 text-red-400" />
              <span>{{ errorMsg }}</span>
            </div>

            <div class="grid grid-cols-1 gap-4 sm:grid-cols-3">
              <div class="space-y-1">
                <label for="add-inst-id" class="block text-xs font-semibold text-[var(--fg-2)]">实例 ID</label>
                <input
                  id="add-inst-id"
                  v-model="instanceId"
                  type="text"
                  required
                  class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[var(--field)] px-3 text-[13px]"
                />
              </div>

              <div class="space-y-1">
                <label for="add-clone-from" class="block text-xs font-semibold text-[var(--fg-2)]">克隆源实例</label>
                <select
                  id="add-clone-from"
                  v-model="cloneFrom"
                  class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[var(--field)] px-3 text-[13px]"
                >
                  <option v-for="inst in app.instances" :key="inst.instance_id" :value="inst.instance_id">
                    #{{ inst.instance_id }} (:{{ inst.port || '-' }})
                  </option>
                </select>
              </div>

              <div class="space-y-1">
                <label for="add-port" class="block text-xs font-semibold text-[var(--fg-2)]">服务端口</label>
                <input
                  id="add-port"
                  v-model="port"
                  type="text"
                  inputmode="numeric"
                  class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[var(--field)] px-3 text-[13px]"
                />
              </div>
            </div>

            <div v-if="nodeCards.length > 0" class="space-y-1.5">
              <span class="block text-xs font-semibold text-[var(--fg-2)]">
                分配加速卡（自动联动 TP = {{ selectedCards.length || '继承源实例' }}）
              </span>
              <div class="grid grid-cols-2 gap-2 sm:grid-cols-4">
                <button
                  v-for="card in nodeCards"
                  :key="card.index"
                  type="button"
                  class="flex items-center gap-2 rounded-lg border px-2.5 py-2 text-left transition-colors"
                  :class="
                    selectedCards.includes(card.index)
                      ? 'border-[#7042B3] bg-[#7042B3]/20 text-[var(--accent-ink)]'
                      : 'border-[var(--border)] bg-[var(--field)] text-[var(--fg-2)] hover:border-[var(--border-strong)]'
                  "
                  @click="toggleCard(card.index)"
                >
                  <span
                    class="grid h-4 w-4 shrink-0 place-items-center rounded border"
                    :class="selectedCards.includes(card.index) ? 'border-[var(--accent-ink)] bg-[var(--accent-fill)] text-white' : 'border-[var(--border-strong)]'"
                  >
                    <Check v-if="selectedCards.includes(card.index)" :size="11" />
                  </span>
                  <span class="min-w-0 flex-1">
                    <span class="mono block text-xs font-semibold">{{ accelDisplay(accelType) }} {{ card.index }}</span>
                    <span class="mono block truncate text-[10px] text-[var(--muted)]">
                      {{ mibToGiB(card.vram_used_mib) }}G · {{ card.owners?.length ? card.owners.join(',') : '空闲' }}
                    </span>
                  </span>
                </button>
              </div>
            </div>

            <label class="flex items-center gap-2 text-xs text-[var(--fg-2)] cursor-pointer select-none">
              <input v-model="startNow" type="checkbox" class="h-4 w-4 rounded border-[var(--border)] bg-[var(--field)]" />
              <span>创建后立即启动容器（大模型加载可能耗时较长，建议先创建再异步启动）</span>
            </label>

            <div class="flex items-center justify-end gap-2 border-t border-[var(--border-soft)] pt-3">
              <button
                type="button"
                class="h-9 rounded-lg border border-[var(--border)] px-3.5 text-[13px] font-medium text-[var(--fg-2)] hover:bg-[var(--surface-2)]"
                :disabled="submitting"
                @click="emit('close')"
              >
                取消
              </button>
              <button
                type="submit"
                class="inline-flex h-9 items-center gap-1.5 rounded-lg border border-white/15 bg-[var(--accent-fill)] px-4 text-[13px] font-semibold text-white hover:bg-[#8253C7] disabled:cursor-not-allowed disabled:opacity-50"
                :disabled="!nodeOnline || submitting"
              >
                <Plus :size="14" />
                <span>{{ submitting ? '创建中…' : '创建实例' }}</span>
              </button>
            </div>
          </form>
        </div>
      </div>
    </Transition>
  </Teleport>
</template>
