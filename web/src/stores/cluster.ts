import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import * as api from '@/api/client'
import type {
  ActionRequest,
  AppSummary,
  ClusterOverview,
  InstanceActionType,
  InstanceSummary,
  NodeOverview,
  Task,
} from '@/api/types'
import { useAuthStore } from './auth'
import { useToastStore } from './toast'

export type SseStatus = 'disconnected' | 'connecting' | 'live' | 'reconnecting'

const ACTION_LABEL: Record<string, string> = {
  start: '启动',
  stop: '停止',
  restart: '重启',
  recreate: '重建',
  deploy: '部署',
  rollback: '回滚',
  bootstrap: '装机',
}

export const useClusterStore = defineStore('cluster', () => {
  const overview = ref<ClusterOverview | null>(null)
  const selectedScope = ref<string>('all')
  const userPickedScope = ref(false)
  const sseState = ref<SseStatus>('disconnected')
  const lastSyncedAt = ref<Date | null>(null)
  const refreshing = ref(false)
  const runningTasks = ref<Record<string, Task>>({})

  let streamSub: api.StreamSubscription | null = null
  const taskPollTimers = new Map<string, number>()

  const nodes = computed<NodeOverview[]>(() => overview.value?.nodes ?? [])

  const allApps = computed<AppSummary[]>(() => {
    const out: AppSummary[] = []
    for (const no of nodes.value) {
      for (const app of no.apps ?? []) {
        out.push({ ...app, node_id: no.node.id })
      }
    }
    return out
  })

  const totalInstances = computed(() =>
    allApps.value.reduce((sum, app) => sum + (app.instances?.length ?? 0), 0),
  )

  const runningTaskCount = computed(() =>
    Object.values(runningTasks.value).filter((t) => t.status === 'running' || t.status === 'pending').length,
  )

  function instanceTaskKey(nodeId: string, appId: string, instId: string) {
    return `${nodeId}/${appId}#${instId}`
  }

  function taskKey(task: Task): string {
    if (task.instance_id) {
      return instanceTaskKey(task.node_id, task.app_id, task.instance_id)
    }
    return `${task.node_id}/${task.app_id}:${task.action}:${task.id}`
  }

  function activeTaskForInstance(nodeId: string, appId: string, instId: string): Task | undefined {
    const key = instanceTaskKey(nodeId, appId, instId)
    const t = runningTasks.value[key]
    if (t && (t.status === 'running' || t.status === 'pending')) {
      return t
    }
    return undefined
  }

  function applyOverview(ov: ClusterOverview) {
    overview.value = ov
    lastSyncedAt.value = new Date()

    if (!userPickedScope.value && ov.nodes.length === 1) {
      selectedScope.value = ov.nodes[0].node.id
    } else if (
      selectedScope.value !== 'all' &&
      !ov.nodes.some((n) => n.node.id === selectedScope.value)
    ) {
      selectedScope.value = ov.nodes.length === 1 ? ov.nodes[0].node.id : 'all'
    }
  }

  function setScope(scope: string) {
    userPickedScope.value = true
    selectedScope.value = scope
  }

  function startStream() {
    const auth = useAuthStore()
    if (!auth.token) return
    stopStream(false)
    sseState.value = 'connecting'
    streamSub = api.subscribeOverview(auth.token, {
      onOpen: () => {
        sseState.value = 'live'
      },
      onOverview: (ov) => {
        sseState.value = 'live'
        applyOverview(ov)
      },
      onError: () => {
        if (sseState.value !== 'disconnected') {
          sseState.value = 'reconnecting'
        }
      },
    })
    void hydrateActiveTasks()
  }

  function stopStream(clearTasks = false) {
    if (streamSub) {
      streamSub.close()
      streamSub = null
    }
    sseState.value = 'disconnected'
    if (clearTasks) {
      for (const timer of taskPollTimers.values()) {
        window.clearTimeout(timer)
      }
      taskPollTimers.clear()
      runningTasks.value = {}
    }
  }

  async function refreshNow(showToast = false) {
    const toast = useToastStore()
    refreshing.value = true
    try {
      const ov = await api.getOverview()
      applyOverview(ov)
      if (showToast) {
        toast.push(
          'info',
          `已同步 ${ov.nodes.length} 台节点`,
          `共 ${totalInstances.value} 个服务实例`,
          3000,
        )
      }
    } catch (err) {
      if (showToast) {
        toast.push('error', '刷新状态失败', err instanceof Error ? err.message : String(err))
      }
    } finally {
      refreshing.value = false
    }
  }

  function trackTask(task: Task) {
    const auth = useAuthStore()
    const toast = useToastStore()
    const key = taskKey(task)

    // Cancel any previous polling timer for the same key so actions cannot ping-pong
    const prevTimer = taskPollTimers.get(key)
    if (prevTimer !== undefined) {
      window.clearTimeout(prevTimer)
      taskPollTimers.delete(key)
    }

    runningTasks.value = { ...runningTasks.value, [key]: task }
    let consecutiveErrors = 0

    const poll = async () => {
      try {
        if (runningTasks.value[key]?.id !== task.id) {
          return
        }
        const latest = await api.getTask(task.id)
        consecutiveErrors = 0
        if (runningTasks.value[key]?.id !== task.id) {
          return
        }
        runningTasks.value = { ...runningTasks.value, [key]: latest }
        if (latest.status === 'running' || latest.status === 'pending') {
          const id = window.setTimeout(poll, 1500)
          taskPollTimers.set(key, id)
          return
        }
        taskPollTimers.delete(key)
        await refreshNow(false)
        const label = ACTION_LABEL[latest.action] || latest.action
        const targetLabel = latest.instance_id
          ? `${latest.app_id}#${latest.instance_id}`
          : latest.app_id
        if (latest.status === 'succeeded') {
          toast.push('success', `${targetLabel} ${label}完成`, `${latest.node_id}`)
        } else if (latest.status === 'cancelled') {
          // Superseded by a newer operation (e.g. force stop); no error toast needed
          return
        } else {
          toast.push(
            'error',
            `${targetLabel} ${label}失败`,
            latest.error_msg || '请检查容器日志或任务详情',
            7000,
          )
        }
      } catch {
        consecutiveErrors++
        if (auth.token && consecutiveErrors <= 10 && runningTasks.value[key]?.id === task.id) {
          const backoff = Math.min(10000, 2000 * consecutiveErrors)
          const id = window.setTimeout(poll, backoff)
          taskPollTimers.set(key, id)
        } else {
          taskPollTimers.delete(key)
        }
      }
    }

    if (task.status === 'running' || task.status === 'pending') {
      const id = window.setTimeout(poll, 1200)
      taskPollTimers.set(key, id)
    }
  }

  async function hydrateActiveTasks() {
    const auth = useAuthStore()
    if (!auth.token) return
    try {
      const list = await api.listTasks(undefined, 50)
      for (const t of list) {
        if (t.status !== 'running' && t.status !== 'pending') continue
        const key = taskKey(t)
        if (!taskPollTimers.has(key) || runningTasks.value[key]?.id !== t.id) {
          trackTask(t)
        }
      }
    } catch {
      // Ignore transient hydration failures
    }
  }

  async function triggerInstanceAction(
    nodeId: string,
    appId: string,
    instId: string,
    action: InstanceActionType,
    body: ActionRequest = {},
  ) {
    const toast = useToastStore()
    const label = action === 'stop' && body.force ? '强制停止' : ACTION_LABEL[action]
    try {
      const task = await api.runInstanceAction(nodeId, appId, instId, action, body, false)
      toast.push('info', `已提交${label}任务`, `${appId}#${instId} (${nodeId})`, 3200)
      trackTask(task)
      return task
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err)
      toast.push('error', `${label}提交失败`, msg, 7000)
      throw err
    }
  }

  function findInstance(nodeId: string, appId: string, instId: string): { node: NodeOverview; app: AppSummary; instance: InstanceSummary } | null {
    for (const no of nodes.value) {
      if (no.node.id !== nodeId) continue
      for (const app of no.apps ?? []) {
        if (app.id !== appId) continue
        for (const inst of app.instances ?? []) {
          if (inst.instance_id === instId) {
            return { node: no, app: { ...app, node_id: no.node.id }, instance: inst }
          }
        }
      }
    }
    return null
  }

  return {
    overview,
    nodes,
    allApps,
    totalInstances,
    selectedScope,
    sseState,
    lastSyncedAt,
    refreshing,
    runningTasks,
    runningTaskCount,
    activeTaskForInstance,
    setScope,
    startStream,
    stopStream,
    refreshNow,
    trackTask,
    hydrateActiveTasks,
    triggerInstanceAction,
    findInstance,
  }
})
