<script setup lang="ts">
import { AlertTriangle, Check, Info, X } from 'lucide-vue-next'
import { useToastStore } from '@/stores/toast'

const toast = useToastStore()
</script>

<template>
  <div
    class="fixed right-4 bottom-4 z-[95] flex w-[min(370px,calc(100vw-24px))] flex-col gap-2.5 pointer-events-none"
    role="status"
    aria-live="polite"
  >
    <TransitionGroup name="toast-list">
      <div
        v-for="item in toast.items"
        :key="item.id"
        class="pointer-events-auto flex items-start gap-2.5 rounded-xl border border-[var(--border)] bg-[var(--surface-2)] p-3 shadow-[0_18px_40px_rgba(0,0,0,0.55)]"
      >
        <span
          class="mt-0.5 grid h-5 w-5 shrink-0 place-items-center rounded-full"
          :class="{
            'bg-emerald-500/15 text-emerald-400': item.tone === 'success',
            'bg-violet-500/15 text-[var(--accent-ink)]': item.tone === 'info',
            'bg-amber-500/15 text-amber-400': item.tone === 'warn',
            'bg-red-500/15 text-red-400': item.tone === 'error',
          }"
        >
          <Check v-if="item.tone === 'success'" :size="13" />
          <AlertTriangle v-else-if="item.tone === 'error' || item.tone === 'warn'" :size="13" />
          <Info v-else :size="13" />
        </span>

        <div class="min-w-0 flex-1 space-y-0.5">
          <p class="text-[13px] font-semibold leading-snug text-[var(--fg)] break-words">
            {{ item.title }}
          </p>
          <p v-if="item.detail" class="text-xs leading-relaxed text-[var(--muted)] break-words">
            {{ item.detail }}
          </p>
        </div>

        <button
          type="button"
          class="grid h-6 w-6 shrink-0 place-items-center rounded-md text-[var(--muted)] transition-colors hover:bg-[var(--surface-3)] hover:text-[var(--fg)]"
          aria-label="关闭通知"
          @click="toast.remove(item.id)"
        >
          <X :size="13" />
        </button>
      </div>
    </TransitionGroup>
  </div>
</template>
