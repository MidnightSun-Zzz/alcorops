import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import * as api from '@/api/client'
import type { User } from '@/api/types'

export const useAuthStore = defineStore('auth', () => {
  const token = ref<string>(api.getStoredToken())
  const user = ref<User | null>(null)
  const initialized = ref(false)
  const loading = ref(false)

  const isAuthenticated = computed(() => Boolean(token.value && user.value))
  const isAdmin = computed(() => user.value?.role === 'admin')
  const canOperate = computed(() => user.value?.role === 'admin' || user.value?.role === 'operator')
  const isViewer = computed(() => user.value?.role === 'viewer')

  async function initAuth() {
    if (initialized.value) return
    const existing = api.getStoredToken()
    token.value = existing
    if (!existing) {
      user.value = null
      initialized.value = true
      return
    }
    try {
      user.value = await api.getMe()
    } catch {
      clearSession()
    } finally {
      initialized.value = true
    }
  }

  async function login(username: string, password: string) {
    loading.value = true
    try {
      const resp = await api.login(username, password)
      token.value = resp.token
      user.value = resp.user
      api.setStoredToken(resp.token)
      initialized.value = true
      return resp
    } finally {
      loading.value = false
    }
  }

  function replaceToken(next: string) {
    token.value = next
    api.setStoredToken(next)
  }

  function clearSession() {
    token.value = ''
    user.value = null
    api.setStoredToken('')
  }

  function logout() {
    clearSession()
  }

  return {
    token,
    user,
    initialized,
    loading,
    isAuthenticated,
    isAdmin,
    canOperate,
    isViewer,
    initAuth,
    login,
    replaceToken,
    logout,
    clearSession,
  }
})
