import { defineStore } from 'pinia'
import { ref } from 'vue'

export type ToastTone = 'success' | 'info' | 'warn' | 'error'

export interface ToastItem {
  id: string
  tone: ToastTone
  title: string
  detail?: string
}

export const useToastStore = defineStore('toast', () => {
  const items = ref<ToastItem[]>([])

  function push(tone: ToastTone, title: string, detail?: string, durationMs = 5200) {
    const id = `${Date.now()}-${Math.random().toString(36).slice(2, 7)}`
    items.value.push({ id, tone, title, detail })
    if (items.value.length > 4) {
      items.value.shift()
    }
    if (durationMs > 0) {
      window.setTimeout(() => remove(id), durationMs)
    }
    return id
  }

  function remove(id: string) {
    const idx = items.value.findIndex((t) => t.id === id)
    if (idx !== -1) {
      items.value.splice(idx, 1)
    }
  }

  return { items, push, remove }
})
