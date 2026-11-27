<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import {
  Activity,
  CheckCircle2,
  Copy,
  KeyRound,
  Loader2,
  Plus,
  Search,
  Server,
  Shield,
  ShieldCheck,
  Terminal,
  Trash2,
  UploadCloud,
  UserPlus,
  Users,
  X,
  XCircle,
} from 'lucide-vue-next'
import * as api from '@/api/client'
import type { AuditLog, BootstrapStep, NodeOverview, Task, User, UserRole } from '@/api/types'
import { useAuthStore } from '@/stores/auth'
import { useClusterStore } from '@/stores/cluster'
import { useToastStore } from '@/stores/toast'
import { accelDisplay, copyText, formatDateTime, mibToGiB } from '@/utils/format'
import AppShell from '@/components/AppShell.vue'
import ConfirmDialog from '@/components/ConfirmDialog.vue'

type AdminTab = 'tasks' | 'audit' | 'users' | 'nodes'

const route = useRoute()
const router = useRouter()
const auth = useAuthStore()
const cluster = useClusterStore()
const toast = useToastStore()

const activeTab = ref<AdminTab>('tasks')
const loading = ref(false)

// Tasks
const tasks = ref<Task[]>([])
const taskNodeFilter = ref('')
const taskStatusFilter = ref('')

// Audit
const audits = ref<AuditLog[]>([])
const auditSearch = ref('')

// Users (Admin)
const users = ref<User[]>([])
const createUserOpen = ref(false)
const newUser = reactive({ username: '', password: '', role: 'operator' as UserRole })
const resetPwdUser = ref<User | null>(null)
const newPassword = ref('')
const userBusy = ref(false)

// Nodes (Admin)
const nodesList = ref<NodeOverview[]>([])
const createNodeOpen = ref(false)
const newNode = reactive({
  id: '',
  display_name: '',
  ssh_host: '',
  ssh_port: 22,
  ssh_user: 'root',
})
const createdTokenInfo = ref<{ nodeId: string; token: string } | null>(null)
const deleteNodeTarget = ref<string | null>(null)
const nodeBusy = ref(false)

// Node Bootstrap (SSH+SFTP) & Manual Guide
const bootstrapOpen = ref(false)
const bootstrapTargetNode = ref<NodeOverview | null>(null)
const bootstrapForm = reactive({
  ssh_host: '',
  ssh_port: 22,
  ssh_user: 'root',
  auth_method: 'key' as 'key' | 'password',
  private_key: '',
  passphrase: '',
  password: '',
  server_ws_url: '',
  agent_token: '',
  rotate_token: true,
  apps_root: '/data/ai/apps',
  models_root: '/data/ai/models',
  use_sudo: false,
})
const bootstrapBusy = ref(false)
const bootstrapError = ref('')
const bootstrapTask = ref<Task | null>(null)
let bootstrapPollTimer: number | null = null

const manualGuideNode = ref<NodeOverview | null>(null)

function syncTabFromRoute() {
  const q = String(route.query.tab || 'tasks') as AdminTab
  if ((q === 'users' || q === 'nodes') && !auth.isAdmin) {
    activeTab.value = 'tasks'
    return
  }
  if (q === 'tasks' || q === 'audit' || q === 'users' || q === 'nodes') {
    activeTab.value = q
  } else {
    activeTab.value = 'tasks'
  }
}

function switchTab(tab: AdminTab) {
  activeTab.value = tab
  void router.replace({ path: '/admin', query: { tab } })
}

const filteredTasks = computed(() =>
  tasks.value.filter((t) => {
    if (taskNodeFilter.value && t.node_id !== taskNodeFilter.value) return false
    if (taskStatusFilter.value && t.status !== taskStatusFilter.value) return false
    return true
  }),
)

const filteredAudits = computed(() => {
  const q = auditSearch.value.trim().toLowerCase()
  if (!q) return audits.value
  return audits.value.filter((a) =>
    [a.operator_name, a.action, a.target_type, a.target_id, a.ip_addr, a.detail_json]
      .join(' ')
      .toLowerCase()
      .includes(q),
  )
})

async function loadCurrentTab() {
  loading.value = true
  try {
    if (activeTab.value === 'tasks') {
      tasks.value = await api.listTasks(undefined, 150)
    } else if (activeTab.value === 'audit') {
      audits.value = await api.listAuditLogs(200)
    } else if (activeTab.value === 'users' && auth.isAdmin) {
      users.value = await api.listUsers()
    } else if (activeTab.value === 'nodes' && auth.isAdmin) {
      nodesList.value = await api.listNodes()
    }
  } catch (err) {
    toast.push('error', '加载数据失败', err instanceof Error ? err.message : String(err))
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
    await loadCurrentTab()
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

async function handleCreateNode() {
  if (!newNode.id.trim() || !newNode.ssh_host.trim()) {
    toast.push('warn', '请填写节点 ID 与 SSH 地址')
    return
  }
  nodeBusy.value = true
  try {
    const resp = await api.createNode({
      id: newNode.id.trim(),
      display_name: newNode.display_name.trim() || newNode.id.trim(),
      ssh_host: newNode.ssh_host.trim(),
      ssh_port: Number(newNode.ssh_port) || 22,
      ssh_user: newNode.ssh_user.trim() || 'root',
    })
    createdTokenInfo.value = { nodeId: resp.node.id, token: resp.agent_token }
    createNodeOpen.value = false
    newNode.id = ''
    newNode.display_name = ''
    newNode.ssh_host = ''
    newNode.ssh_port = 22
    newNode.ssh_user = 'root'
    toast.push('success', `节点 ${resp.node.id} 已注册`)
    await loadCurrentTab()
    await cluster.refreshNow(false)
  } catch (err) {
    toast.push('error', '注册节点失败', err instanceof Error ? err.message : String(err))
  } finally {
    nodeBusy.value = false
  }
}

async function handleToggleMaintenance(no: NodeOverview) {
  const nextStatus = no.node.status === 'maintenance' ? (no.online ? 'online' : 'offline') : 'maintenance'
  try {
    await api.updateNode(no.node.id, { status: nextStatus })
    toast.push('info', `节点 ${no.node.id} 状态已设为 ${nextStatus}`)
    await loadCurrentTab()
    await cluster.refreshNow(false)
  } catch (err) {
    toast.push('error', '修改节点状态失败', err instanceof Error ? err.message : String(err))
  }
}

async function handleDeleteNode() {
  if (!deleteNodeTarget.value) return
  nodeBusy.value = true
  try {
    await api.deleteNode(deleteNodeTarget.value)
    toast.push('info', `已删除节点 ${deleteNodeTarget.value}`)
    deleteNodeTarget.value = null
    await loadCurrentTab()
    await cluster.refreshNow(false)
  } catch (err) {
    toast.push('error', '删除节点失败', err instanceof Error ? err.message : String(err))
  } finally {
    nodeBusy.value = false
  }
}

async function copyToken(tok: string) {
  const ok = await copyText(tok)
  toast.push(ok ? 'success' : 'error', ok ? '已复制 Agent Token' : '复制失败')
}

function defaultServerWSURL(): string {
  const proto = window.location.protocol === 'https:' ? 'wss:' : 'ws:'
  return `${proto}//${window.location.host}/api/v1/agent/connect`
}

function stopBootstrapPoll() {
  if (bootstrapPollTimer !== null) {
    window.clearTimeout(bootstrapPollTimer)
    bootstrapPollTimer = null
  }
}

const bootstrapProgress = computed<{ steps: BootstrapStep[]; message: string }>(() => {
  if (!bootstrapTask.value?.result_json) {
    return { steps: [], message: '' }
  }
  try {
    const parsed = JSON.parse(bootstrapTask.value.result_json) as {
      steps?: BootstrapStep[]
      message?: string
    }
    return {
      steps: parsed.steps ?? [],
      message: parsed.message ?? '',
    }
  } catch {
    return { steps: [], message: '' }
  }
})

function openBootstrapModal(no: NodeOverview) {
  stopBootstrapPoll()
  bootstrapTargetNode.value = no
  bootstrapError.value = ''
  bootstrapTask.value = null
  bootstrapForm.ssh_host = no.node.ssh_host
  bootstrapForm.ssh_port = no.node.ssh_port || 22
  bootstrapForm.ssh_user = no.node.ssh_user || 'root'
  bootstrapForm.auth_method = 'key'
  bootstrapForm.private_key = ''
  bootstrapForm.passphrase = ''
  bootstrapForm.password = ''
  bootstrapForm.server_ws_url = defaultServerWSURL()
  const knownToken = createdTokenInfo.value?.nodeId === no.node.id ? createdTokenInfo.value.token : ''
  bootstrapForm.agent_token = knownToken
  bootstrapForm.rotate_token = !knownToken
  bootstrapForm.apps_root = no.node.apps_root || '/data/ai/apps'
  bootstrapForm.models_root = no.node.models_root || '/data/ai/models'
  bootstrapForm.use_sudo = bootstrapForm.ssh_user !== 'root'
  bootstrapOpen.value = true
}

function closeBootstrapModal() {
  if (bootstrapBusy.value) return
  stopBootstrapPoll()
  bootstrapOpen.value = false
  // Clear sensitive fields from memory immediately on close
  bootstrapForm.private_key = ''
  bootstrapForm.passphrase = ''
  bootstrapForm.password = ''
  bootstrapForm.agent_token = ''
}

async function handleBootstrapSubmit() {
  if (!bootstrapTargetNode.value) return
  bootstrapError.value = ''
  bootstrapBusy.value = true
  stopBootstrapPoll()
  try {
    const resp = await api.bootstrapNode(bootstrapTargetNode.value.node.id, {
      ssh_host: bootstrapForm.ssh_host.trim(),
      ssh_port: Number(bootstrapForm.ssh_port) || 22,
      ssh_user: bootstrapForm.ssh_user.trim() || 'root',
      auth_method: bootstrapForm.auth_method,
      private_key: bootstrapForm.auth_method === 'key' ? bootstrapForm.private_key : undefined,
      passphrase: bootstrapForm.auth_method === 'key' && bootstrapForm.passphrase ? bootstrapForm.passphrase : undefined,
      password: bootstrapForm.auth_method === 'password' ? bootstrapForm.password : undefined,
      server_ws_url: bootstrapForm.server_ws_url.trim(),
      agent_token: bootstrapForm.agent_token.trim() || undefined,
      rotate_token: bootstrapForm.rotate_token,
      apps_root: bootstrapForm.apps_root.trim(),
      models_root: bootstrapForm.models_root.trim(),
      use_sudo: bootstrapForm.use_sudo,
    })
    bootstrapTask.value = resp.task
    // Clear secrets immediately after dispatch
    bootstrapForm.private_key = ''
    bootstrapForm.passphrase = ''
    bootstrapForm.password = ''

    const poll = async () => {
      try {
        const latest = await api.getTask(resp.task_id)
        bootstrapTask.value = latest
        if (latest.status === 'running' || latest.status === 'pending') {
          bootstrapPollTimer = window.setTimeout(poll, 1000)
          return
        }
        bootstrapBusy.value = false
        if (latest.status === 'succeeded') {
          toast.push('success', `节点 ${latest.node_id} 离线装机并上线成功`)
          await loadCurrentTab()
          await cluster.refreshNow(false)
        } else {
          bootstrapError.value = latest.error_msg || '离线装机失败'
          toast.push('error', `节点 ${latest.node_id} 离线装机失败`, latest.error_msg)
        }
      } catch (err) {
        bootstrapBusy.value = false
        bootstrapError.value = err instanceof Error ? err.message : String(err)
      }
    }
    bootstrapPollTimer = window.setTimeout(poll, 800)
  } catch (err) {
    bootstrapBusy.value = false
    bootstrapError.value = err instanceof Error ? err.message : String(err)
  }
}

function manualInstallCommand(no: NodeOverview): string {
  const tok =
    createdTokenInfo.value?.nodeId === no.node.id
      ? createdTokenInfo.value.token
      : '<YOUR_AGENT_TOKEN>'
  const target = `${no.node.ssh_user || 'root'}@${no.node.ssh_host}`
  const portFlag = no.node.ssh_port && no.node.ssh_port !== 22 ? ` -P ${no.node.ssh_port}` : ''
  const sshPortFlag = no.node.ssh_port && no.node.ssh_port !== 22 ? ` -p ${no.node.ssh_port}` : ''
  return [
    `# 1. 上传离线二进制与安装脚本至目标节点`,
    `scp${portFlag} dist/alcorops-agent deploy/agent/install-agent.sh deploy/agent/alcorops-agent.service ${target}:/tmp/`,
    ``,
    `# 2. 在目标节点执行离线安装并启用 systemd 服务`,
    `ssh${sshPortFlag} ${target} 'cd /tmp && ALCOROPS_SERVER_URL=${defaultServerWSURL()} ALCOROPS_NODE_ID=${no.node.id} ALCOROPS_AGENT_TOKEN=${tok} bash install-agent.sh ./alcorops-agent && rm -f /tmp/alcorops-agent /tmp/install-agent.sh /tmp/alcorops-agent.service'`,
  ].join('\n')
}

async function copyManualGuide(no: NodeOverview) {
  const ok = await copyText(manualInstallCommand(no))
  toast.push(ok ? 'success' : 'error', ok ? '已复制手工离线装机命令' : '复制失败')
}

onBeforeUnmount(() => {
  stopBootstrapPoll()
})

watch(
  () => route.query.tab,
  () => {
    syncTabFromRoute()
    void loadCurrentTab()
  },
)

onMounted(() => {
  syncTabFromRoute()
  if (!cluster.overview) {
    void cluster.refreshNow(false)
  }
  void loadCurrentTab()
})
</script>

<template>
  <AppShell
    crumb-section="任务审计与系统管理"
    :crumb-detail="activeTab === 'tasks' ? '异步任务' : activeTab === 'audit' ? '操作审计' : activeTab === 'users' ? '用户管理' : '节点注册'"
    :show-sync="false"
    @refresh="loadCurrentTab"
  >
    <div class="flex flex-wrap items-end justify-between gap-4">
      <div>
        <h1 class="text-[26px] font-semibold tracking-tight text-[var(--fg)]">任务审计与系统管理</h1>
        <p class="mt-1 text-[13px] text-[var(--muted)]">
          查看异步容器编排任务、全量操作审计追踪，以及团队账号与算力节点管理。
        </p>
      </div>

      <!-- Tabs -->
      <div class="flex flex-wrap items-center gap-1.5 rounded-xl border border-[var(--border)] bg-[var(--surface)] p-1">
        <button
          type="button"
          class="inline-flex h-8 items-center gap-1.5 rounded-lg px-3 text-xs font-medium transition-colors"
          :class="activeTab === 'tasks' ? 'bg-[#1565BF]/22 text-[var(--accent-ink)]' : 'text-[var(--fg-2)] hover:bg-[var(--surface-2)]'"
          @click="switchTab('tasks')"
        >
          <Activity :size="14" />
          <span>异步任务</span>
        </button>

        <button
          type="button"
          class="inline-flex h-8 items-center gap-1.5 rounded-lg px-3 text-xs font-medium transition-colors"
          :class="activeTab === 'audit' ? 'bg-[#1565BF]/22 text-[var(--accent-ink)]' : 'text-[var(--fg-2)] hover:bg-[var(--surface-2)]'"
          @click="switchTab('audit')"
        >
          <Shield :size="14" />
          <span>操作审计</span>
        </button>

        <template v-if="auth.isAdmin">
          <button
            type="button"
            class="inline-flex h-8 items-center gap-1.5 rounded-lg px-3 text-xs font-medium transition-colors"
            :class="activeTab === 'users' ? 'bg-[#1565BF]/22 text-[var(--accent-ink)]' : 'text-[var(--fg-2)] hover:bg-[var(--surface-2)]'"
            @click="switchTab('users')"
          >
            <Users :size="14" />
            <span>用户管理</span>
          </button>

          <button
            type="button"
            class="inline-flex h-8 items-center gap-1.5 rounded-lg px-3 text-xs font-medium transition-colors"
            :class="activeTab === 'nodes' ? 'bg-[#1565BF]/22 text-[var(--accent-ink)]' : 'text-[var(--fg-2)] hover:bg-[var(--surface-2)]'"
            @click="switchTab('nodes')"
          >
            <Server :size="14" />
            <span>节点注册</span>
          </button>
        </template>
      </div>
    </div>

    <!-- Tab 1: Async Tasks -->
    <section v-if="activeTab === 'tasks'" class="space-y-3">
      <div class="flex flex-wrap items-center gap-2.5">
        <select
          v-model="taskNodeFilter"
          class="mono h-9 rounded-lg border border-[var(--border)] bg-[var(--surface)] px-3 text-xs text-[var(--fg-2)]"
        >
          <option value="">全部节点</option>
          <option v-for="no in cluster.nodes" :key="no.node.id" :value="no.node.id">
            {{ no.node.id }}
          </option>
        </select>
        <select
          v-model="taskStatusFilter"
          class="h-9 rounded-lg border border-[var(--border)] bg-[var(--surface)] px-3 text-xs text-[var(--fg-2)]"
        >
          <option value="">全部状态</option>
          <option value="running">运行中</option>
          <option value="succeeded">成功</option>
          <option value="failed">失败</option>
        </select>
        <span class="mono ml-auto text-xs text-[var(--muted)]">共 {{ filteredTasks.length }} 条任务</span>
      </div>

      <div class="overflow-x-auto rounded-2xl border border-[var(--border)] bg-[var(--surface)]">
        <table class="w-full min-w-[760px] border-collapse text-left text-xs">
          <thead>
            <tr class="mono border-b border-[var(--border-soft)] bg-[var(--surface-2)]/60 text-[10.5px] tracking-wider text-[var(--muted)] uppercase">
              <th class="px-4 py-3">目标实例</th>
              <th class="px-4 py-3">动作</th>
              <th class="px-4 py-3">状态</th>
              <th class="px-4 py-3">创建时间</th>
              <th class="px-4 py-3">结果 / 错误</th>
            </tr>
          </thead>
          <tbody class="divide-y divide-[var(--border-soft)]">
            <tr v-if="loading && filteredTasks.length === 0">
              <td colspan="5" class="px-4 py-8 text-center text-[var(--muted)]">加载任务列表…</td>
            </tr>
            <tr v-else-if="filteredTasks.length === 0">
              <td colspan="5" class="px-4 py-8 text-center text-[var(--muted)]">暂无异步任务记录</td>
            </tr>
            <tr v-for="t in filteredTasks" :key="t.id" class="hover:bg-[var(--surface-2)]/50">
              <td class="mono px-4 py-3 text-[var(--fg)]">
                {{ t.node_id }} / {{ t.app_id }}{{ t.instance_id ? `#${t.instance_id}` : '' }}
              </td>
              <td class="mono px-4 py-3 text-[var(--fg-2)]">{{ t.action }}</td>
              <td class="px-4 py-3">
                <span
                  class="mono inline-flex rounded-full border px-2 py-0.5 text-[10.5px] font-medium"
                  :class="{
                    'border-emerald-500/30 bg-emerald-500/12 text-emerald-400': t.status === 'succeeded',
                    'border-amber-500/35 bg-amber-500/12 text-amber-300 dot-pulse': t.status === 'running' || t.status === 'pending',
                    'border-red-500/35 bg-red-500/12 text-red-400': t.status === 'failed',
                    'border-[var(--border)] bg-[var(--surface-2)] text-[var(--muted)]': t.status === 'cancelled',
                  }"
                >
                  {{ t.status }}
                </span>
              </td>
              <td class="mono px-4 py-3 text-[var(--muted)]">{{ formatDateTime(t.created_at) }}</td>
              <td class="mono max-w-[340px] px-4 py-3">
                <span v-if="t.error_msg" class="text-red-300 break-words">{{ t.error_msg }}</span>
                <span v-else class="text-[var(--muted)] break-all">{{ t.result_json !== '{}' ? t.result_json : '-' }}</span>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </section>

    <!-- Tab 2: Audit Logs -->
    <section v-else-if="activeTab === 'audit'" class="space-y-3">
      <div class="flex flex-wrap items-center gap-2.5">
        <div class="relative w-full sm:w-[300px]">
          <Search :size="14" class="pointer-events-none absolute top-1/2 left-3 -translate-y-1/2 text-[var(--muted)]" />
          <input
            v-model="auditSearch"
            type="search"
            placeholder="搜索操作人、动作、目标、IP…"
            class="h-9 w-full rounded-lg border border-[var(--border)] bg-[var(--surface)] pr-3 pl-8 text-xs text-[var(--fg)]"
          />
        </div>
        <span class="mono ml-auto text-xs text-[var(--muted)]">最近 {{ filteredAudits.length }} 条审计记录</span>
      </div>

      <div class="overflow-x-auto rounded-2xl border border-[var(--border)] bg-[var(--surface)]">
        <table class="w-full min-w-[820px] border-collapse text-left text-xs">
          <thead>
            <tr class="mono border-b border-[var(--border-soft)] bg-[var(--surface-2)]/60 text-[10.5px] tracking-wider text-[var(--muted)] uppercase">
              <th class="px-4 py-3">时间</th>
              <th class="px-4 py-3">操作人</th>
              <th class="px-4 py-3">动作</th>
              <th class="px-4 py-3">目标</th>
              <th class="px-4 py-3">来源 IP</th>
              <th class="px-4 py-3">脱敏详情</th>
            </tr>
          </thead>
          <tbody class="divide-y divide-[var(--border-soft)]">
            <tr v-if="filteredAudits.length === 0">
              <td colspan="6" class="px-4 py-8 text-center text-[var(--muted)]">暂无审计日志</td>
            </tr>
            <tr v-for="log in filteredAudits" :key="log.id" class="hover:bg-[var(--surface-2)]/50">
              <td class="mono px-4 py-3 text-[var(--muted)] whitespace-nowrap">{{ formatDateTime(log.created_at) }}</td>
              <td class="mono px-4 py-3 font-medium text-[var(--fg)]">{{ log.operator_name }}</td>
              <td class="mono px-4 py-3 text-[var(--accent-ink)]">{{ log.action }}</td>
              <td class="mono px-4 py-3 text-[var(--fg-2)]">{{ log.target_type }}: {{ log.target_id }}</td>
              <td class="mono px-4 py-3 text-[var(--muted)]">{{ log.ip_addr || '-' }}</td>
              <td class="mono max-w-[300px] truncate px-4 py-3 text-[var(--muted)]" :title="log.detail_json">
                {{ log.detail_json !== '{}' ? log.detail_json : '-' }}
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </section>

    <!-- Tab 3: Users (Admin) -->
    <section v-else-if="activeTab === 'users' && auth.isAdmin" class="space-y-3">
      <div class="flex items-center justify-between">
        <span class="mono text-xs text-[var(--muted)]">共 {{ users.length }} 个本地账号</span>
        <button
          type="button"
          class="inline-flex h-9 items-center gap-1.5 rounded-lg border border-white/15 bg-[var(--accent-fill)] px-3.5 text-xs font-semibold text-white hover:bg-[#1d72d3]"
          @click="createUserOpen = true"
        >
          <UserPlus :size="14" />
          <span>新建用户</span>
        </button>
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
            <tr v-for="u in users" :key="u.id" class="hover:bg-[var(--surface-2)]/50">
              <td class="mono px-4 py-3 font-medium text-[var(--fg)]">
                {{ u.username }}
                <span v-if="u.id === auth.user?.id" class="ml-1.5 rounded bg-[#1565BF]/20 px-1.5 py-0.5 text-[10px] text-[var(--accent-ink)]">
                  当前
                </span>
              </td>
              <td class="px-4 py-3">
                <select
                  :value="u.role"
                  :disabled="u.id === auth.user?.id"
                  class="mono h-7 rounded-md border border-[var(--border)] bg-[#0B0B0E] px-2 text-xs text-[var(--fg-2)] disabled:opacity-55"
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
                    :disabled="u.id === auth.user?.id"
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
    </section>

    <!-- Tab 4: Nodes (Admin) -->
    <section v-else-if="activeTab === 'nodes' && auth.isAdmin" class="space-y-3">
      <div
        v-if="createdTokenInfo"
        class="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-emerald-500/40 bg-emerald-500/10 p-4"
      >
        <div class="min-w-0 space-y-1">
          <p class="text-xs font-semibold text-emerald-300">
            节点 {{ createdTokenInfo.nodeId }} 的一次性 Agent Token（请立即保存，关闭后不再完整展示）
          </p>
          <code class="mono block break-all text-xs text-[var(--fg)]">{{ createdTokenInfo.token }}</code>
        </div>
        <div class="flex flex-wrap items-center gap-2">
          <button
            type="button"
            class="inline-flex h-8 items-center gap-1 rounded-lg border border-emerald-500/40 bg-black/30 px-3 text-xs font-medium text-emerald-200 hover:bg-black/50"
            @click="copyToken(createdTokenInfo.token)"
          >
            <Copy :size="13" />
            <span>复制 Token</span>
          </button>
          <button
            type="button"
            class="inline-flex h-8 items-center gap-1 rounded-lg border border-[#1565BF]/60 bg-[#1565BF]/25 px-3 text-xs font-medium text-white hover:bg-[#1565BF]/40"
            @click="
              (() => {
                const hit = nodesList.find((item) => item.node.id === createdTokenInfo?.nodeId)
                if (hit) openBootstrapModal(hit)
              })()
            "
          >
            <UploadCloud :size="13" />
            <span>立即一键离线装机</span>
          </button>
          <button
            type="button"
            class="grid h-8 w-8 place-items-center rounded-lg text-emerald-300 hover:bg-black/30"
            @click="createdTokenInfo = null"
          >
            <X :size="14" />
          </button>
        </div>
      </div>

      <div class="flex items-center justify-between">
        <span class="mono text-xs text-[var(--muted)]">共 {{ nodesList.length }} 台注册算力节点</span>
        <button
          type="button"
          class="inline-flex h-9 items-center gap-1.5 rounded-lg border border-white/15 bg-[var(--accent-fill)] px-3.5 text-xs font-semibold text-white hover:bg-[#1d72d3]"
          @click="createNodeOpen = true"
        >
          <Plus :size="14" />
          <span>注册新节点</span>
        </button>
      </div>

      <div class="grid gap-3 md:grid-cols-2">
        <div
          v-for="no in nodesList"
          :key="no.node.id"
          class="space-y-3 rounded-2xl border border-[var(--border)] bg-[var(--surface)] p-4"
        >
          <div class="flex items-start justify-between gap-2">
            <div>
              <div class="flex items-center gap-2">
                <span
                  class="h-2 w-2 rounded-full"
                  :class="no.node.status === 'maintenance' ? 'bg-amber-400' : no.online ? 'bg-emerald-400' : 'border border-[var(--muted)]'"
                />
                <span class="mono text-[15px] font-semibold text-[var(--fg)]">{{ no.node.id }}</span>
                <span class="mono rounded border border-[var(--border)] bg-[var(--surface-2)] px-1.5 py-0.5 text-[10.5px] text-[var(--muted)]">
                  {{ no.node.status }}
                </span>
              </div>
              <p class="mono mt-1 text-xs text-[var(--muted)]">
                {{ no.node.ssh_user }}@{{ no.node.ssh_host }}:{{ no.node.ssh_port }}
              </p>
            </div>

            <div class="flex items-center gap-1.5">
              <button
                type="button"
                class="h-7 rounded-md border border-[var(--border)] px-2.5 text-[11.5px] text-[var(--fg-2)] hover:bg-[var(--surface-2)]"
                @click="handleToggleMaintenance(no)"
              >
                {{ no.node.status === 'maintenance' ? '恢复调度' : '设维护模式' }}
              </button>
              <button
                type="button"
                class="grid h-7 w-7 place-items-center rounded-md border border-red-500/35 text-red-400 hover:bg-red-500/12 disabled:opacity-40"
                :disabled="no.online"
                :title="no.online ? '节点在线中，需先断开 Agent 才可删除' : '删除节点'"
                @click="deleteNodeTarget = no.node.id"
              >
                <Trash2 :size="13" />
              </button>
            </div>
          </div>

          <div class="mono grid grid-cols-2 gap-2 rounded-xl border border-[var(--border-soft)] bg-[var(--surface-2)] p-3 text-[11.5px] text-[var(--fg-2)]">
            <div>加速卡：{{ accelDisplay(no.node.accelerator) }} ×{{ no.hardware?.cards.length || no.node.gpu_count }}</div>
            <div>Agent：{{ no.node.agent_version || '-' }}</div>
            <div>显存：{{ mibToGiB(no.hardware?.total_vram_used_mib || 0) }} / {{ mibToGiB(no.hardware?.total_vram_total_mib || no.node.gpu_count * no.node.gpu_vram_mib, 0) }} GiB</div>
            <div>服务数：{{ no.apps?.length ?? 0 }}</div>
          </div>

          <div class="flex flex-wrap items-center justify-end gap-2 border-t border-[var(--border-soft)] pt-2.5">
            <button
              type="button"
              class="inline-flex h-8 items-center gap-1.5 rounded-lg border border-[var(--border)] px-3 text-xs font-medium text-[var(--fg-2)] hover:bg-[var(--surface-2)]"
              @click="manualGuideNode = no"
            >
              <Terminal :size="13" />
              <span>手工安装指引</span>
            </button>
            <button
              type="button"
              class="inline-flex h-8 items-center gap-1.5 rounded-lg border border-[#1565BF]/55 bg-[#1565BF]/18 px-3 text-xs font-semibold text-[var(--accent-ink)] hover:bg-[#1565BF]/30"
              @click="openBootstrapModal(no)"
            >
              <UploadCloud :size="13" />
              <span>一键离线装机</span>
            </button>
          </div>
        </div>
      </div>
    </section>

    <!-- Create User Modal -->
    <Teleport to="body">
      <Transition name="modal-fade">
        <div
          v-if="createUserOpen"
          class="fixed inset-0 z-[75] flex items-center justify-center bg-black/70 p-4"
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
                <input v-model="newUser.username" type="text" required class="h-9 w-full rounded-lg border border-[var(--border)] bg-[#0B0B0E] px-3 text-xs" />
              </div>
              <div class="space-y-1">
                <label class="block text-xs font-medium text-[var(--fg-2)]">初始密码（≥6位）</label>
                <input v-model="newUser.password" type="password" required minlength="6" class="h-9 w-full rounded-lg border border-[var(--border)] bg-[#0B0B0E] px-3 text-xs" />
              </div>
              <div class="space-y-1">
                <label class="block text-xs font-medium text-[var(--fg-2)]">角色</label>
                <select v-model="newUser.role" class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[#0B0B0E] px-3 text-xs">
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
          class="fixed inset-0 z-[75] flex items-center justify-center bg-black/70 p-4"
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
              <input v-model="newPassword" type="password" required minlength="6" class="h-9 w-full rounded-lg border border-[var(--border)] bg-[#0B0B0E] px-3 text-xs" />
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

    <!-- Register Node Modal -->
    <Teleport to="body">
      <Transition name="modal-fade">
        <div
          v-if="createNodeOpen"
          class="fixed inset-0 z-[75] flex items-center justify-center bg-black/70 p-4"
          @click.self="createNodeOpen = false"
        >
          <form
            class="modal-panel w-full max-w-[440px] space-y-4 rounded-2xl border border-[var(--border)] bg-[var(--bg-elev)] p-5"
            @submit.prevent="handleCreateNode"
          >
            <div class="flex items-center justify-between">
              <h3 class="text-base font-semibold">注册新算力节点</h3>
              <button type="button" class="text-[var(--muted)] hover:text-[var(--fg)]" @click="createNodeOpen = false">
                <X :size="16" />
              </button>
            </div>
            <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
              <div class="space-y-1 sm:col-span-2">
                <label class="block text-xs font-medium text-[var(--fg-2)]">节点 ID（小写字母/数字/连字符）</label>
                <input v-model="newNode.id" type="text" required placeholder="scgpu-02" class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[#0B0B0E] px-3 text-xs" />
              </div>
              <div class="space-y-1 sm:col-span-2">
                <label class="block text-xs font-medium text-[var(--fg-2)]">SSH Host / 别名</label>
                <input v-model="newNode.ssh_host" type="text" required placeholder="gpu-node-02" class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[#0B0B0E] px-3 text-xs" />
              </div>
              <div class="space-y-1">
                <label class="block text-xs font-medium text-[var(--fg-2)]">SSH 用户</label>
                <input v-model="newNode.ssh_user" type="text" class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[#0B0B0E] px-3 text-xs" />
              </div>
              <div class="space-y-1">
                <label class="block text-xs font-medium text-[var(--fg-2)]">SSH 端口</label>
                <input v-model.number="newNode.ssh_port" type="number" class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[#0B0B0E] px-3 text-xs" />
              </div>
            </div>
            <div class="flex justify-end gap-2 pt-2">
              <button type="button" class="h-9 rounded-lg border border-[var(--border)] px-3.5 text-xs" @click="createNodeOpen = false">取消</button>
              <button type="submit" class="h-9 rounded-lg bg-[var(--accent-fill)] px-4 text-xs font-semibold text-white" :disabled="nodeBusy">
                {{ nodeBusy ? '注册中…' : '注册并生成 Token' }}
              </button>
            </div>
          </form>
        </div>
      </Transition>
    </Teleport>

    <ConfirmDialog
      :open="Boolean(deleteNodeTarget)"
      title="确认删除节点？"
      :message="`将从控制面注销离线节点 ${deleteNodeTarget} 及其历史关联任务记录。`"
      confirm-text="确认删除"
      :danger="true"
      :busy="nodeBusy"
      @cancel="deleteNodeTarget = null"
      @confirm="handleDeleteNode"
    />

    <!-- SSH+SFTP Bootstrap Modal -->
    <Teleport to="body">
      <Transition name="modal-fade">
        <div
          v-if="bootstrapOpen && bootstrapTargetNode"
          class="fixed inset-0 z-[76] flex items-center justify-center bg-black/75 p-4 backdrop-blur-[2px]"
          role="dialog"
          aria-modal="true"
          @click.self="closeBootstrapModal"
        >
          <div class="modal-panel flex max-h-[92vh] w-full max-w-[640px] flex-col overflow-hidden rounded-2xl border border-[var(--border)] bg-[var(--bg-elev)] shadow-[0_24px_64px_rgba(0,0,0,0.75)]">
            <div class="flex items-start justify-between gap-4 border-b border-[var(--border-soft)] px-5 py-4">
              <div>
                <h3 class="text-base font-semibold text-[var(--fg)]">
                  SSH+SFTP 一键离线装机 · <span class="mono">{{ bootstrapTargetNode.node.id }}</span>
                </h3>
                <p class="mt-0.5 text-xs text-[var(--muted)]">
                  由控制面经 SFTP 离线推送 <span class="mono">alcorops-agent</span> 二进制、配置与 systemd 单元并验证上线。
                </p>
              </div>
              <button
                type="button"
                class="grid h-8 w-8 place-items-center rounded-lg text-[var(--muted)] hover:bg-[var(--surface-2)]"
                :disabled="bootstrapBusy"
                @click="closeBootstrapModal"
              >
                <X :size="16" />
              </button>
            </div>

            <form class="flex-1 space-y-4 overflow-y-auto p-5 text-xs" @submit.prevent="handleBootstrapSubmit">
              <!-- Security Commitment Banner -->
              <div class="flex items-start gap-2.5 rounded-xl border border-emerald-500/35 bg-emerald-500/10 px-3.5 py-2.5 text-emerald-200">
                <ShieldCheck :size="16" class="mt-0.5 shrink-0 text-emerald-400" />
                <span>
                  安全承诺：SSH 私钥、临时密码与 Agent Token 仅在控制面本次内存装机流程中使用，<strong>绝不写入磁盘、数据库或审计日志</strong>。
                </span>
              </div>

              <div
                v-if="bootstrapError"
                class="rounded-xl border border-red-500/45 bg-red-500/12 px-3.5 py-2.5 text-red-200 break-words"
              >
                {{ bootstrapError }}
              </div>

              <div class="grid grid-cols-1 gap-3 sm:grid-cols-3">
                <div class="space-y-1 sm:col-span-1">
                  <label class="block font-medium text-[var(--fg-2)]">SSH 地址</label>
                  <input v-model="bootstrapForm.ssh_host" type="text" required class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[#0B0B0E] px-3" />
                </div>
                <div class="space-y-1">
                  <label class="block font-medium text-[var(--fg-2)]">SSH 端口</label>
                  <input v-model.number="bootstrapForm.ssh_port" type="number" min="1" max="65535" required class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[#0B0B0E] px-3" />
                </div>
                <div class="space-y-1">
                  <label class="block font-medium text-[var(--fg-2)]">SSH 用户</label>
                  <input v-model="bootstrapForm.ssh_user" type="text" required class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[#0B0B0E] px-3" />
                </div>
              </div>

              <!-- Auth Method Tabs -->
              <div class="space-y-2.5 rounded-xl border border-[var(--border)] bg-[var(--surface)] p-3.5">
                <div class="flex items-center justify-between">
                  <span class="font-semibold text-[var(--fg-2)]">SSH 认证方式</span>
                  <div class="flex gap-1.5">
                    <button
                      type="button"
                      class="h-7 rounded-md border px-2.5 text-[11.5px]"
                      :class="bootstrapForm.auth_method === 'key' ? 'border-[#1565BF] bg-[#1565BF]/20 text-[var(--accent-ink)]' : 'border-[var(--border)] text-[var(--muted)]'"
                      @click="bootstrapForm.auth_method = 'key'"
                    >
                      SSH 私钥
                    </button>
                    <button
                      type="button"
                      class="h-7 rounded-md border px-2.5 text-[11.5px]"
                      :class="bootstrapForm.auth_method === 'password' ? 'border-[#1565BF] bg-[#1565BF]/20 text-[var(--accent-ink)]' : 'border-[var(--border)] text-[var(--muted)]'"
                      @click="bootstrapForm.auth_method = 'password'"
                    >
                      临时密码
                    </button>
                  </div>
                </div>

                <template v-if="bootstrapForm.auth_method === 'key'">
                  <div class="space-y-1">
                    <label class="block text-[var(--muted)]">PEM 私钥内容（OpenSSH / RSA / Ed25519）</label>
                    <textarea
                      v-model="bootstrapForm.private_key"
                      rows="4"
                      placeholder="-----BEGIN OPENSSH PRIVATE KEY-----"
                      class="mono w-full rounded-lg border border-[var(--border)] bg-[#0B0B0E] p-2.5 text-[11.5px]"
                    />
                  </div>
                  <div class="space-y-1">
                    <label class="block text-[var(--muted)]">私钥口令（如无请留空）</label>
                    <input v-model="bootstrapForm.passphrase" type="password" class="mono h-8 w-full rounded-lg border border-[var(--border)] bg-[#0B0B0E] px-3" />
                  </div>
                </template>
                <template v-else>
                  <div class="space-y-1">
                    <label class="block text-[var(--muted)]">SSH 临时密码</label>
                    <input v-model="bootstrapForm.password" type="password" class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[#0B0B0E] px-3" />
                  </div>
                </template>
              </div>

              <div class="space-y-1">
                <label class="block font-medium text-[var(--fg-2)]">控制面 WebSocket 出站地址（ALCOROPS_SERVER_URL）</label>
                <input v-model="bootstrapForm.server_ws_url" type="text" required class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[#0B0B0E] px-3" />
              </div>

              <div class="space-y-2 rounded-xl border border-[var(--border)] bg-[var(--surface)] p-3.5">
                <label class="flex items-center gap-2 cursor-pointer select-none text-[var(--fg-2)]">
                  <input v-model="bootstrapForm.rotate_token" type="checkbox" class="h-4 w-4 rounded border-[var(--border)] bg-[#0B0B0E]" />
                  <span>自动轮换并签发新 Agent Token（SSH 连通后再原子更新控制面哈希）</span>
                </label>
                <div v-if="!bootstrapForm.rotate_token" class="space-y-1">
                  <label class="block text-[var(--muted)]">已有 Agent Token</label>
                  <input v-model="bootstrapForm.agent_token" type="password" placeholder="粘贴注册时生成的 Agent Token" class="mono h-9 w-full rounded-lg border border-[var(--border)] bg-[#0B0B0E] px-3" />
                </div>
                <label class="flex items-center gap-2 cursor-pointer select-none text-[var(--muted)]">
                  <input v-model="bootstrapForm.use_sudo" type="checkbox" class="h-4 w-4 rounded border-[var(--border)] bg-[#0B0B0E]" />
                  <span>非 root 用户使用免密 <span class="mono">sudo -n</span> 安装 systemd 服务</span>
                </label>
              </div>

              <!-- Live Progress Steps -->
              <div v-if="bootstrapProgress.steps.length > 0" class="space-y-2 rounded-xl border border-[var(--border)] bg-[#0B0B0E] p-3.5">
                <div class="flex items-center justify-between">
                  <span class="font-semibold text-[var(--fg)]">装机进度</span>
                  <span class="mono text-[11px] text-[var(--muted)]">{{ bootstrapTask?.status }}</span>
                </div>
                <div class="space-y-1.5">
                  <div
                    v-for="st in bootstrapProgress.steps"
                    :key="st.name"
                    class="flex items-center justify-between gap-2 rounded-lg border border-[var(--border-soft)] bg-[var(--surface)] px-3 py-2"
                  >
                    <div class="flex items-center gap-2">
                      <CheckCircle2 v-if="st.status === 'done'" :size="14" class="text-emerald-400" />
                      <Loader2 v-else-if="st.status === 'running'" :size="14" class="animate-spin text-amber-300" />
                      <XCircle v-else-if="st.status === 'failed'" :size="14" class="text-red-400" />
                      <span v-else class="h-2.5 w-2.5 rounded-full border border-[var(--muted)]" />
                      <span class="font-medium text-[var(--fg-2)]">{{ st.label }}</span>
                    </div>
                    <span class="mono max-w-[240px] truncate text-[11px] text-[var(--muted)]" :title="st.detail">
                      {{ st.detail || st.status }}
                    </span>
                  </div>
                </div>
              </div>

              <div class="flex items-center justify-end gap-2 border-t border-[var(--border-soft)] pt-3">
                <button
                  type="button"
                  class="h-9 rounded-lg border border-[var(--border)] px-3.5 text-xs text-[var(--fg-2)] hover:bg-[var(--surface-2)]"
                  :disabled="bootstrapBusy"
                  @click="closeBootstrapModal"
                >
                  关闭
                </button>
                <button
                  type="submit"
                  class="inline-flex h-9 items-center gap-1.5 rounded-lg bg-[var(--accent-fill)] px-4 text-xs font-semibold text-white hover:bg-[#1d72d3] disabled:opacity-50"
                  :disabled="bootstrapBusy"
                >
                  <UploadCloud :size="14" />
                  <span>{{ bootstrapBusy ? '装机执行中…' : '开始离线装机' }}</span>
                </button>
              </div>
            </form>
          </div>
        </div>
      </Transition>
    </Teleport>

    <!-- Manual Install Guide Modal -->
    <Teleport to="body">
      <Transition name="modal-fade">
        <div
          v-if="manualGuideNode"
          class="fixed inset-0 z-[76] flex items-center justify-center bg-black/75 p-4 backdrop-blur-[2px]"
          role="dialog"
          aria-modal="true"
          @click.self="manualGuideNode = null"
        >
          <div class="modal-panel w-full max-w-[680px] space-y-4 rounded-2xl border border-[var(--border)] bg-[var(--bg-elev)] p-5 shadow-[0_24px_64px_rgba(0,0,0,0.75)]">
            <div class="flex items-start justify-between gap-4">
              <div>
                <h3 class="text-base font-semibold text-[var(--fg)]">
                  手工离线安装指引 · <span class="mono">{{ manualGuideNode.node.id }}</span>
                </h3>
                <p class="mt-0.5 text-xs text-[var(--muted)]">
                  当目标节点无法从控制面直连 SSH 时，可在运维机直接拷贝静态二进制并执行 <span class="mono">install-agent.sh</span>。
                </p>
              </div>
              <button type="button" class="text-[var(--muted)] hover:text-[var(--fg)]" @click="manualGuideNode = null">
                <X :size="16" />
              </button>
            </div>

            <pre class="mono max-h-72 overflow-auto rounded-xl border border-[var(--border)] bg-[#08080A] p-4 text-[11.5px] leading-relaxed text-[var(--fg-2)] whitespace-pre-wrap break-all">{{ manualInstallCommand(manualGuideNode) }}</pre>

            <div class="flex justify-end gap-2">
              <button
                type="button"
                class="h-9 rounded-lg border border-[var(--border)] px-3.5 text-xs text-[var(--fg-2)]"
                @click="manualGuideNode = null"
              >
                关闭
              </button>
              <button
                type="button"
                class="inline-flex h-9 items-center gap-1.5 rounded-lg bg-[var(--accent-fill)] px-4 text-xs font-semibold text-white hover:bg-[#1d72d3]"
                @click="copyManualGuide(manualGuideNode)"
              >
                <Copy :size="13" />
                <span>一键复制命令</span>
              </button>
            </div>
          </div>
        </div>
      </Transition>
    </Teleport>
  </AppShell>
</template>
