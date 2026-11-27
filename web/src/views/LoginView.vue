<script setup lang="ts">
import { ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { AlertCircle, Eye, EyeOff, Lock, Server, User as UserIcon } from 'lucide-vue-next'
import { useAuthStore } from '@/stores/auth'

const route = useRoute()
const router = useRouter()
const auth = useAuthStore()

const username = ref('')
const password = ref('')
const showPassword = ref(false)
const errorMsg = ref('')

async function handleSubmit() {
  errorMsg.value = ''
  if (!username.value.trim() || !password.value) {
    errorMsg.value = '请输入用户名和密码'
    return
  }
  try {
    await auth.login(username.value.trim(), password.value)
    const redirect = typeof route.query.redirect === 'string' && route.query.redirect.startsWith('/')
      ? route.query.redirect
      : '/'
    await router.push(redirect)
  } catch (err) {
    errorMsg.value = err instanceof Error ? err.message : '登录失败，请检查账号或密码'
  }
}
</script>

<template>
  <div class="relative flex min-h-screen items-center justify-center overflow-hidden bg-[var(--bg)] px-4 py-10">
    <!-- Subtle industrial radial backdrop -->
    <div
      class="pointer-events-none absolute inset-0 opacity-40"
      style="background: radial-gradient(circle at 50% 25%, rgba(21, 101, 191, 0.22), transparent 60%);"
    />

    <div class="relative w-full max-w-[400px] space-y-6">
      <!-- Brand header -->
      <div class="flex flex-col items-center gap-3 text-center">
        <div
          class="grid h-12 w-12 place-items-center rounded-2xl border border-[#1565BF]/55 bg-[#1565BF]/18 text-[var(--accent-ink)] shadow-[0_12px_32px_rgba(0,0,0,0.45)]"
        >
          <Server :size="22" />
        </div>
        <div>
          <h1 class="text-[22px] font-semibold tracking-tight text-[var(--fg)]">AlcorOps 模型管理平台</h1>
          <p class="mono mt-1 text-xs tracking-wider text-[var(--muted)] uppercase">
            Cluster &amp; Accelerator Workbench
          </p>
        </div>
      </div>

      <!-- Login Card -->
      <form
        class="space-y-4 rounded-2xl border border-[var(--border)] bg-[var(--surface)] p-6 shadow-[0_24px_60px_rgba(0,0,0,0.55)]"
        @submit.prevent="handleSubmit"
      >
        <div
          v-if="errorMsg"
          class="flex items-start gap-2 rounded-xl border border-red-500/45 bg-red-500/12 px-3 py-2.5 text-xs text-red-200"
          role="alert"
        >
          <AlertCircle :size="15" class="mt-0.5 shrink-0 text-red-400" />
          <span>{{ errorMsg }}</span>
        </div>

        <div class="space-y-1.5">
          <label for="login-username" class="block text-xs font-semibold text-[var(--fg-2)]">用户名</label>
          <div class="relative">
            <UserIcon :size="15" class="pointer-events-none absolute top-1/2 left-3 -translate-y-1/2 text-[var(--muted)]" />
            <input
              id="login-username"
              v-model="username"
              type="text"
              autocomplete="username"
              placeholder="admin"
              autofocus
              class="h-10 w-full rounded-lg border border-[var(--border)] bg-[#0B0B0E] pr-3 pl-9 text-sm text-[var(--fg)] placeholder:text-[var(--muted)] transition-colors hover:border-[var(--border-strong)] focus:border-[#1565BF]"
            />
          </div>
        </div>

        <div class="space-y-1.5">
          <label for="login-password" class="block text-xs font-semibold text-[var(--fg-2)]">密码</label>
          <div class="relative">
            <Lock :size="15" class="pointer-events-none absolute top-1/2 left-3 -translate-y-1/2 text-[var(--muted)]" />
            <input
              id="login-password"
              v-model="password"
              :type="showPassword ? 'text' : 'password'"
              autocomplete="current-password"
              placeholder="请输入密码"
              class="h-10 w-full rounded-lg border border-[var(--border)] bg-[#0B0B0E] pr-10 pl-9 text-sm text-[var(--fg)] placeholder:text-[var(--muted)] transition-colors hover:border-[var(--border-strong)] focus:border-[#1565BF]"
            />
            <button
              type="button"
              class="absolute top-1/2 right-2.5 -translate-y-1/2 rounded p-1 text-[var(--muted)] hover:text-[var(--fg)]"
              :aria-label="showPassword ? '隐藏密码' : '显示密码'"
              @click="showPassword = !showPassword"
            >
              <EyeOff v-if="showPassword" :size="15" />
              <Eye v-else :size="15" />
            </button>
          </div>
        </div>

        <button
          type="submit"
          class="mt-2 h-10 w-full rounded-lg border border-white/15 bg-[var(--accent-fill)] text-sm font-semibold text-white transition-colors hover:bg-[#1d72d3] disabled:opacity-50"
          :disabled="auth.loading"
        >
          {{ auth.loading ? '正在登录…' : '登录工作台' }}
        </button>
      </form>

      <p class="text-center text-xs text-[var(--muted)]">
        纯离线内网控制面 · 本地 JWT 鉴权
      </p>
    </div>
  </div>
</template>
