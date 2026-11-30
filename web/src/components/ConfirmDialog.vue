<script setup lang="ts">
import { onBeforeUnmount, watch } from 'vue'
import { AlertTriangle, X } from 'lucide-vue-next'

const props = withDefaults(
  defineProps<{
    open: boolean
    title: string
    message: string
    confirmText?: string
    cancelText?: string
    danger?: boolean
    busy?: boolean
  }>(),
  {
    confirmText: '确认',
    cancelText: '取消',
    danger: false,
    busy: false,
  },
)

const emit = defineEmits<{
  confirm: []
  cancel: []
}>()

function onKey(e: KeyboardEvent) {
  if (e.key === 'Escape' && props.open && !props.busy) {
    emit('cancel')
  }
}

watch(
  () => props.open,
  (val) => {
    if (val) window.addEventListener('keydown', onKey)
    else window.removeEventListener('keydown', onKey)
  },
)

onBeforeUnmount(() => window.removeEventListener('keydown', onKey))
</script>

<template>
  <Teleport to="body">
    <Transition name="modal-fade">
      <div
        v-if="open"
        class="fixed inset-0 z-[80] flex items-center justify-center bg-[var(--scrim)] p-4 backdrop-blur-[2px]"
        role="dialog"
        aria-modal="true"
        @click.self="!busy && emit('cancel')"
      >
        <div
          class="modal-panel w-full max-w-[440px] overflow-hidden rounded-2xl border border-[var(--border)] bg-[var(--bg-elev)] shadow-[0_22px_54px_var(--shadow-lg)]"
        >
          <div class="flex items-start justify-between gap-3 border-b border-[var(--border-soft)] px-5 py-4">
            <div class="flex items-center gap-2.5">
              <span
                v-if="danger"
                class="grid h-7 w-7 shrink-0 place-items-center rounded-lg bg-red-500/12 text-red-400 border border-red-500/25"
              >
                <AlertTriangle :size="15" />
              </span>
              <h3 class="text-[16px] font-semibold tracking-tight text-[var(--fg)]">{{ title }}</h3>
            </div>
            <button
              type="button"
              class="grid h-7 w-7 place-items-center rounded-lg text-[var(--muted)] transition-colors hover:bg-[var(--surface-2)] hover:text-[var(--fg)]"
              :disabled="busy"
              @click="emit('cancel')"
            >
              <X :size="15" />
            </button>
          </div>

          <div class="px-5 py-4 text-[13.5px] leading-relaxed text-[var(--fg-2)]">
            {{ message }}
          </div>

          <div class="flex items-center justify-end gap-2 border-t border-[var(--border-soft)] bg-[var(--surface)] px-5 py-3">
            <button
              type="button"
              class="h-9 rounded-lg border border-[var(--border)] px-3.5 text-[13px] font-medium text-[var(--fg-2)] transition-colors hover:border-[var(--border-strong)] hover:bg-[var(--surface-2)] hover:text-[var(--fg)]"
              :disabled="busy"
              @click="emit('cancel')"
            >
              {{ cancelText }}
            </button>
            <button
              type="button"
              class="h-9 rounded-lg px-4 text-[13px] font-semibold text-white transition-colors disabled:opacity-50"
              :class="
                danger
                  ? 'bg-red-600 hover:bg-red-500 border border-red-400/30'
                  : 'bg-[var(--accent-fill)] hover:bg-[#8253C7] border border-white/15'
              "
              :disabled="busy"
              @click="emit('confirm')"
            >
              {{ busy ? '处理中…' : confirmText }}
            </button>
          </div>
        </div>
      </div>
    </Transition>
  </Teleport>
</template>
