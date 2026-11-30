<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import { KeyRound, UserPlus, X } from 'lucide-vue-next'
import * as api from '@/api/client'
import type { User, UserRole } from '@/api/types'
import { useAuthStore } from '@/stores/auth'
import { useClusterStore } from '@/stores/cluster'
import { useToastStore } from '@/stores/toast'
import { formatDateTime } from '@/utils/format'
import AppShell from '@/components/AppShell.vue'

const auth = useAuthStore()
const cluster = useClusterStore()
const toast = useToastStore()

const loading = ref(false)
const users = ref<User[]>([])
const createUserOpen = ref(false)
const newUser = reactive({ username: '', password: '', role: 'operator' as UserRole })
const resetPwdUser = ref<User | null>(null)
const newPassword = ref('')
const userBusy = ref(false)

const activeAdminCount = computed(
  () => users.value.filter((u) => u.role === 'admin' && !u.disabled).length,
)

function isLastActiveAdmin(u: User): boolean {
  return u.role === 'admin' && !u.disabled && activeAdminCount.value <= 1
}

async function loadUsers() {
  loading.value = true
  try {
    users.value = await api.listUsers()
  } catch (err) {
    toast.push('error', '加载用户列表失败', err instanceof Error ? err.message : String(err))
  } finally {
    loading.value = false
  }
}

async function handleCreateUser() {
  if (!newUser.username.trim() || newUser.password.length < 6) {
    toast.push('warn', '请填写有效用户名且密码不少于 6 位')
    return
  }
  userBusy.value = true
  try {
    await api.createUser({
      username: newUser.username.trim(),
      password: newUser.password,
      role: newUser.role,
    })
    toast.push('success', `用户 ${newUser.username.trim()} 已创建`)
    createUserOpen.value = false
    newUser.username = ''
    newUser.password = ''
    newUser.role = 'operator'
    await loadUsers()
  } catch (err) {
    toast.push('error', '创建用户失败', err instanceof Error ? err.message : String(err))
  } finally {
    userBusy.value = false
  }
}

async function handleRoleChange(u: User, role: UserRole) {
  try {
    const updated = await api.updateUser(u.id, { role })
    const idx = users.value.findIndex((item) => item.id === u.id)
    if (idx !== -1) users.value[idx] = updated
    toast.push('success', `已更新 ${u.username} 角色为 ${role}`)
  } catch (err) {
    toast.push('error', '修改角色失败', err instanceof Error ? err.message : String(err))
    await loadUsers()
  }
}

async function handleToggleDisabled(u: User) {
  try {
    const updated = await api.updateUser(u.id, { disabled: !u.disabled })
    const idx = users.value.findIndex((item) => item.id === u.id)
    if (idx !== -1) users.value[idx] = updated
    toast.push('info', updated.disabled ? `已禁用用户 ${u.username}` : `已启用用户 ${u.username}`)
  } catch (err) {
    toast.push('error', '更新状态失败', err instanceof Error ? err.message : String(err))
  }
}

async function handleResetPassword() {
  if (!resetPwdUser.value || newPassword.value.length < 6) {
    toast.push('warn', '新密码至少需要 6 位字符')
    return
  }
  userBusy.value = true
  try {
    await api.updateUser(resetPwdUser.value.id, { password: newPassword.value })
    toast.push('success', `已重置 ${resetPwdUser.value.username} 的密码`)
    resetPwdUser.value = null
    newPassword.value = ''
  } catch (err) {
    toast.push('error', '重置密码失败', err instanceof Error ? err.message : String(err))
  } finally {
    userBusy.value = false
  }
}

onMounted(() => {
  cluster.startStream()
  if (!cluster.overview) {
    void cluster.refreshNow(false)
  }
  void loadUsers()
})

onBeforeUnmount(() => {
  cluster.stopStream()
})
</script>

<template>
  <AppShell crumb-section="用户管理" @refresh="loadUsers">
    <div class="flex flex-wrap items-end justify-between gap-4">
      <div>
        <h1 class="text-[26px] font-semibold tracking-tight text-[var(--fg)]">用户管理</h1>
        <p class="mt-1 text-[13px] text-[var(--muted)]">
          管理团队本地登录账号、角色权限（Admin / Operator / Viewer）与启停状态。
        </p>
      </div>

      <button
        type="button"
        class="inline-flex h-9 items-center gap-1.5 rounded-lg border border-white/15 bg-[var(--accent-fill)] px-3.5 text-xs font-semibold text-white hover:bg-[#8253C7]"
        @click="createUserOpen = true"
      >
        <UserPlus :size="14" />
        <span>新建用户</span>
      </button>
    </div>

    <div class="flex items-center justify-between">
      <span class="mono text-xs text-[var(--muted)]">共 {{ users.length }} 个本地账号</span>
    </div>

    <div class="overflow-x-auto rounded-2xl border border-[var(--border)] bg-[var(--surface)]">
      <table class="w-full min-w-[700px] border-collapse text-left text-xs">
        <thead>
          <tr class="mono border-b border-[var(--border-soft)] bg-[var(--surface-2)]/60 text-[10.5px] tracking-wider text-[var(--muted)] uppercase">
            <th class="px-4 py-3">用户名</th>
            <th class="px-4 py-3">角色</th>
            <th class="px-4 py-3">状态</th>
            <th class="px-4 py-3">创建时间</th>
            <th class="px-4 py-3 text-right">管理</th>
          </tr>
        </thead>
        <tbody class="divide-y divide-[var(--border-soft)]">
          <tr v-if="loading && users.length === 0">
            <td colspan="5" class="px-4 py-8 text-center text-[var(--muted)]">加载用户列表…</td>
          </tr>
          <tr v-for="u in users" :key="u.id" class="hover:bg-[var(--surface-2)]/50">
            <td class="mono px-4 py-3 font-medium text-[var(--fg)]">
              {{ u.username }}
              <span v-if="u.id === auth.user?.id" class="ml-1.5 rounded bg-[#7042B3]/20 px-1.5 py-0.5 text-[10px] text-[var(--accent-ink)]">
                当前
              </span>
            </td>
            <td class="px-4 py-3">
              <select
                :value="u.role"
                :disabled="u.id === auth.user?.id || isLastActiveAdmin(u)"
                :title="isLastActiveAdmin(u) ? '系统至少保留一名启用状态的管理员' : undefined"
                class="mono h-7 rounded-md border border-[var(--border)] bg-[var(--field)] px-2 text-xs text-[var(--fg-2)] disabled:opacity-55"
                @change="handleRoleChange(u, ($event.target as HTMLSelectElement).value as UserRole)"
              >
                <option value="admin">admin</option>
                <option value="operator">operator</option>
                <option value="viewer">viewer</option>
              </select>
            </td>
            <td class="px-4 py-3">
              <span
                class="inline-flex rounded-full border px-2 py-0.5 text-[11px] font-medium"
                :class="u.disabled ? 'border-red-500/35 bg-red-500/10 text-red-300' : 'border-emerald-500/30 bg-emerald-500/10 text-emerald-300'"
              >
                {{ u.disabled ? '已禁用' : '正常' }}
              </span>
            </td>
            <td class="mono px-4 py-3 text-[var(--muted)]">{{ formatDateTime(u.created_at) }}</td>
            <td class="px-4 py-3 text-right">
              <div class="inline-flex items-center gap-1.5">
                <button
                  type="button"
                  class="inline-flex h-7 items-center gap-1 rounded-md border border-[var(--border)] px-2.5 text-[11.5px] text-[var(--fg-2)] hover:bg-[var(--surface-3)]"
                  @click="resetPwdUser = u; newPassword = ''"
                >
                  <KeyRound :size="12" />
                  <span>改密</span>
                </button>
                <button
                  type="button"
                  class="h-7 rounded-md border px-2.5 text-[11.5px] disabled:opacity-40"
                  :class="u.disabled ? 'border-emerald-500/35 text-emerald-300 hover:bg-emerald-500/10' : 'border-red-500/35 text-red-300 hover:bg-red-500/10'"
                  :disabled="u.id === auth.user?.id || isLastActiveAdmin(u)"
                  :title="isLastActiveAdmin(u) ? '系统至少保留一名启用状态的管理员' : undefined"
                  @click="handleToggleDisabled(u)"
                >
                  {{ u.disabled ? '启用' : '禁用' }}
                </button>
              </div>
            </td>
          </tr>
        </tbody>
      </table>
    </div>

    <!-- Create User Modal -->
    <Teleport to="body">
      <Transition name="modal-fade">
        <div
          v-if="createUserOpen"
          class="fixed inset-0 z-[75] flex items-center justify-center bg-[var(--scrim)] p-4"
          @click.self="createUserOpen = false"
        >
          <form
            class="modal-panel w-full max-w-[420px] space-y-4 rounded-2xl border border-[var(--border)] bg-[var(--bg-elev)] p-5"
            @submit.prevent="handleCreateUser"
          >
            <div class="flex items-center justify-between">
              <h3 class="text-base font-semibold">新建用户</h3>
              <button type="button" class="text-[var(--muted)] hover:text-[var(--fg)]" @click="createUserOpen = false">
                <X :size="16" />
              </button>
            </div>
            <div class="space-y-3">
              <div class="space-y-1">
                <label class="block text-xs font-medium text-[var(--fg-2)]">用户名</label>
                <input v-model="newUser.username" type="text" required class="h-9 w-full rounded-lg border border-[var(--border)] bg-[var(--field)] px-3 text-xs" />
              </div>
              <div class="space-y-1">
                <label class="block text-xs font-medium text-[var(--fg-2)]">初始密码（≥6位）</label>
                <input v-model="newUser.password" type="password" required minlength="6" class="h-9 w-full rounded-lg border border-[var(--border)] bg-[var(--field)] px-3 text-xs" />
              </div>
              <div class="space-y-1">
                <label class="block text-xs font-medium text-[var(--fg-2)]">角色</label>
                <select v-model="newUser.role" class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[var(--field)] px-3 text-xs">
                  <option value="admin">admin（全权管理）</option>
                  <option value="operator">operator（运维启停/改配）</option>
                  <option value="viewer">viewer（只读观测）</option>
                </select>
              </div>
            </div>
            <div class="flex justify-end gap-2 pt-2">
              <button type="button" class="h-9 rounded-lg border border-[var(--border)] px-3.5 text-xs" @click="createUserOpen = false">取消</button>
              <button type="submit" class="h-9 rounded-lg bg-[var(--accent-fill)] px-4 text-xs font-semibold text-white" :disabled="userBusy">
                {{ userBusy ? '创建中…' : '确认创建' }}
              </button>
            </div>
          </form>
        </div>
      </Transition>
    </Teleport>

    <!-- Reset Password Modal -->
    <Teleport to="body">
      <Transition name="modal-fade">
        <div
          v-if="resetPwdUser"
          class="fixed inset-0 z-[75] flex items-center justify-center bg-[var(--scrim)] p-4"
          @click.self="resetPwdUser = null"
        >
          <form
            class="modal-panel w-full max-w-[400px] space-y-4 rounded-2xl border border-[var(--border)] bg-[var(--bg-elev)] p-5"
            @submit.prevent="handleResetPassword"
          >
            <div class="flex items-center justify-between">
              <h3 class="text-base font-semibold">重置密码 · {{ resetPwdUser.username }}</h3>
              <button type="button" class="text-[var(--muted)] hover:text-[var(--fg)]" @click="resetPwdUser = null">
                <X :size="16" />
              </button>
            </div>
            <div class="space-y-1">
              <label class="block text-xs font-medium text-[var(--fg-2)]">新密码（≥6位）</label>
              <input v-model="newPassword" type="password" required minlength="6" class="h-9 w-full rounded-lg border border-[var(--border)] bg-[var(--field)] px-3 text-xs" />
            </div>
            <div class="flex justify-end gap-2 pt-1">
              <button type="button" class="h-9 rounded-lg border border-[var(--border)] px-3.5 text-xs" @click="resetPwdUser = null">取消</button>
              <button type="submit" class="h-9 rounded-lg bg-[var(--accent-fill)] px-4 text-xs font-semibold text-white" :disabled="userBusy">
                保存新密码
              </button>
            </div>
          </form>
        </div>
      </Transition>
    </Teleport>
  </AppShell>
</template>
