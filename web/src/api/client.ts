import type {
  ActionRequest,
  ActionResponse,
  AppSummary,
  ArchiveAppRequest,
  ArchiveAppResponse,
  ArchivedAppInfo,
  AuditLog,
  BenchCaseDoneEvent,
  BenchCompareResponse,
  BenchDoneEvent,
  BenchHardwareEvent,
  BenchLogEvent,
  BenchPresetsResponse,
  BenchRunDetail,
  BenchStatusEvent,
  BootstrapNodeRequest,
  BootstrapResponse,
  ClusterOverview,
  CreateInstanceRequest,
  DeployAppRequest,
  DockerImageInfo,
  InstanceActionType,
  InstancePreflightRequest,
  InstanceSummary,
  LogEvent,
  LoginResponse,
  ModelDirInfo,
  Node,
  NodeOverview,
  PreflightResponse,
  RevisionInfo,
  RollbackPreflightResponse,
  RollbackRequest,
  StartBenchRequest,
  Task,
  TemplateInfo,
  UpdateAppSettingsRequest,
  UpdateAppSettingsResponse,
  UpdateConfigRequest,
  UpdateConfigResponse,
  User,
  UserRole,
} from './types'
import { SEAL_ERROR_CODE, SEALED_CONTENT_TYPE, sealBody, type SealChallenge } from './seal'

const TOKEN_STORAGE_KEY = 'alcorops_jwt_token'

export class ApiError extends Error {
  status: number
  payload?: unknown

  constructor(message: string, status: number, payload?: unknown) {
    super(message)
    this.name = 'ApiError'
    this.status = status
    this.payload = payload
  }
}

let unauthorizedHandler: (() => void) | null = null

export function setUnauthorizedHandler(fn: () => void) {
  unauthorizedHandler = fn
}

export function getStoredToken(): string {
  try {
    return localStorage.getItem(TOKEN_STORAGE_KEY) || ''
  } catch {
    return ''
  }
}

export function setStoredToken(token: string) {
  try {
    if (token) {
      localStorage.setItem(TOKEN_STORAGE_KEY, token)
    } else {
      localStorage.removeItem(TOKEN_STORAGE_KEY)
    }
  } catch {
    // Ignore storage errors in restricted contexts
  }
}

export async function apiFetch<T>(path: string, init: RequestInit = {}): Promise<T> {
  const headers = new Headers(init.headers)
  if (!headers.has('Content-Type') && init.body && typeof init.body === 'string') {
    headers.set('Content-Type', 'application/json')
  }
  const token = getStoredToken()
  if (token && !headers.has('Authorization')) {
    headers.set('Authorization', `Bearer ${token}`)
  }

  const resp = await fetch(path, { ...init, headers })
  const text = await resp.text()
  let parsed: unknown = null
  if (text) {
    try {
      parsed = JSON.parse(text)
    } catch {
      parsed = text
    }
  }

  if (resp.status === 401 && path !== '/api/v1/auth/login') {
    if (unauthorizedHandler) {
      unauthorizedHandler()
    }
  }

  if (!resp.ok) {
    const errMsg =
      parsed && typeof parsed === 'object' && 'error' in parsed && typeof (parsed as { error: unknown }).error === 'string'
        ? (parsed as { error: string }).error
        : `请求失败 (${resp.status})`
    throw new ApiError(errMsg, resp.status, parsed)
  }

  return parsed as T
}

// Sends a JSON body encrypted to the server's one-time key so credentials never appear in
// DevTools payloads or proxy logs. Retries once if the challenge expired or the server restarted.
export async function sealedFetch<T>(path: string, method: string, body: unknown, init: RequestInit = {}): Promise<T> {
  for (let attempt = 0; ; attempt++) {
    const ch = await apiFetch<SealChallenge>('/api/v1/seal/challenge', { method: 'POST' })
    const headers = new Headers(init.headers)
    headers.set('Content-Type', SEALED_CONTENT_TYPE)
    try {
      return await apiFetch<T>(path, { ...init, method, headers, body: sealBody(ch, method, path, body) })
    } catch (err) {
      const code = err instanceof ApiError && err.payload && typeof err.payload === 'object'
        ? (err.payload as { code?: unknown }).code
        : undefined
      if (attempt === 0 && code === SEAL_ERROR_CODE) continue
      throw err
    }
  }
}

// --- Auth ---
export function login(username: string, password: string) {
  return sealedFetch<LoginResponse>('/api/v1/auth/login', 'POST', { username, password })
}

export function getMe() {
  return apiFetch<User>('/api/v1/auth/me')
}

export function changePassword(oldPassword: string, newPassword: string) {
  return sealedFetch<{ ok: boolean; token: string; expires_at: string }>('/api/v1/auth/password', 'POST', { old_password: oldPassword, new_password: newPassword })
}

// --- Overview & Apps ---
export function getOverview() {
  return apiFetch<ClusterOverview>('/api/v1/overview')
}

export function listApps(params: { node?: string; status?: string; category?: string; q?: string; live?: boolean } = {}) {
  const qs = new URLSearchParams()
  if (params.node) qs.set('node', params.node)
  if (params.status) qs.set('status', params.status)
  if (params.category) qs.set('category', params.category)
  if (params.q) qs.set('q', params.q)
  if (params.live) qs.set('live', 'true')
  const suffix = qs.toString() ? `?${qs.toString()}` : ''
  return apiFetch<AppSummary[]>(`/api/v1/apps${suffix}`)
}

export function listNodeImages(nodeId: string) {
  return apiFetch<DockerImageInfo[]>(`/api/v1/nodes/${encodeURIComponent(nodeId)}/images`)
}

export function listNodeModels(nodeId: string) {
  return apiFetch<ModelDirInfo[]>(`/api/v1/nodes/${encodeURIComponent(nodeId)}/models`)
}

export function listTemplates() {
  return apiFetch<TemplateInfo[]>('/api/v1/templates')
}

export function preflightDeploy(nodeId: string, body: DeployAppRequest) {
  return sealedFetch<PreflightResponse>(`/api/v1/nodes/${encodeURIComponent(nodeId)}/preflight/deploy`, 'POST', body)
}

export function deployApp(nodeId: string, body: DeployAppRequest) {
  return sealedFetch<ActionResponse>(`/api/v1/nodes/${encodeURIComponent(nodeId)}/apps`, 'POST', body)
}

export function deployAppAsync(nodeId: string, body: DeployAppRequest) {
  return sealedFetch<Task>(`/api/v1/nodes/${encodeURIComponent(nodeId)}/apps?async=true`, 'POST', body)
}

export function updateAppSettings(nodeId: string, appId: string, body: UpdateAppSettingsRequest) {
  return apiFetch<UpdateAppSettingsResponse>(
    `/api/v1/nodes/${encodeURIComponent(nodeId)}/apps/${encodeURIComponent(appId)}/settings`,
    {
      method: 'PATCH',
      body: JSON.stringify(body),
    },
  )
}

// --- Instance Actions & Config ---
export function runInstanceAction(
  nodeId: string,
  appId: string,
  instId: string,
  action: InstanceActionType,
  body: ActionRequest = {},
  sync = false,
) {
  const qs = sync ? '?sync=true' : ''
  return apiFetch<Task>(
    `/api/v1/nodes/${encodeURIComponent(nodeId)}/apps/${encodeURIComponent(appId)}/instances/${encodeURIComponent(instId)}/${action}${qs}`,
    {
      method: 'POST',
      body: JSON.stringify(body),
    },
  )
}

export function preflightInstance(
  nodeId: string,
  appId: string,
  instId: string,
  body: InstancePreflightRequest,
) {
  return sealedFetch<PreflightResponse>(`/api/v1/nodes/${encodeURIComponent(nodeId)}/apps/${encodeURIComponent(appId)}/instances/${encodeURIComponent(instId)}/preflight`, 'POST', body)
}

export function updateInstanceConfig(
  nodeId: string,
  appId: string,
  instId: string,
  body: UpdateConfigRequest,
) {
  return sealedFetch<UpdateConfigResponse>(`/api/v1/nodes/${encodeURIComponent(nodeId)}/apps/${encodeURIComponent(appId)}/instances/${encodeURIComponent(instId)}/config`, 'PATCH', body)
}

export function createInstance(nodeId: string, appId: string, body: CreateInstanceRequest) {
  return sealedFetch<InstanceSummary>(`/api/v1/nodes/${encodeURIComponent(nodeId)}/apps/${encodeURIComponent(appId)}/instances`, 'POST', body)
}

export function deleteInstance(nodeId: string, appId: string, instId: string) {
  return apiFetch<{ ok: boolean }>(
    `/api/v1/nodes/${encodeURIComponent(nodeId)}/apps/${encodeURIComponent(appId)}/instances/${encodeURIComponent(instId)}`,
    {
      method: 'DELETE',
    },
  )
}

export function listRevisions(nodeId: string, appId: string) {
  return apiFetch<RevisionInfo[]>(
    `/api/v1/nodes/${encodeURIComponent(nodeId)}/apps/${encodeURIComponent(appId)}/revisions`,
  )
}

export function preflightRollback(nodeId: string, appId: string, body: RollbackRequest) {
  return apiFetch<RollbackPreflightResponse>(
    `/api/v1/nodes/${encodeURIComponent(nodeId)}/apps/${encodeURIComponent(appId)}/rollback/preflight`,
    {
      method: 'POST',
      body: JSON.stringify(body),
    },
  )
}

export function rollbackApp(nodeId: string, appId: string, body: RollbackRequest) {
  return apiFetch<ActionResponse>(
    `/api/v1/nodes/${encodeURIComponent(nodeId)}/apps/${encodeURIComponent(appId)}/rollback`,
    {
      method: 'POST',
      body: JSON.stringify(body),
    },
  )
}

export function rollbackAppAsync(nodeId: string, appId: string, body: RollbackRequest) {
  return apiFetch<Task>(
    `/api/v1/nodes/${encodeURIComponent(nodeId)}/apps/${encodeURIComponent(appId)}/rollback?async=true`,
    {
      method: 'POST',
      body: JSON.stringify(body),
    },
  )
}

export function listNodeArchives(nodeId: string) {
  return apiFetch<ArchivedAppInfo[]>(`/api/v1/nodes/${encodeURIComponent(nodeId)}/archives`)
}

export function archiveApp(nodeId: string, appId: string, body: ArchiveAppRequest) {
  return apiFetch<ArchiveAppResponse>(
    `/api/v1/nodes/${encodeURIComponent(nodeId)}/apps/${encodeURIComponent(appId)}/archive`,
    {
      method: 'POST',
      body: JSON.stringify(body),
    },
  )
}

export function restoreArchive(nodeId: string, archiveId: string) {
  return apiFetch<ActionResponse>(
    `/api/v1/nodes/${encodeURIComponent(nodeId)}/archives/${encodeURIComponent(archiveId)}/restore`,
    {
      method: 'POST',
    },
  )
}

// --- Tasks & Audit Logs ---
export function listTasks(node?: string, limit = 100) {
  const qs = new URLSearchParams()
  if (node) qs.set('node', node)
  if (limit) qs.set('limit', String(limit))
  return apiFetch<Task[]>(`/api/v1/tasks?${qs.toString()}`)
}

export function getTask(taskId: string) {
  return apiFetch<Task>(`/api/v1/tasks/${encodeURIComponent(taskId)}`)
}

export function listAuditLogs(limit = 200) {
  return apiFetch<AuditLog[]>(`/api/v1/audit-logs?limit=${limit}`)
}

// --- Admin: Users & Nodes ---
export function listUsers() {
  return apiFetch<User[]>('/api/v1/users')
}

export function createUser(body: { username: string; password: string; role: UserRole }) {
  return sealedFetch<User>('/api/v1/users', 'POST', body)
}

export function updateUser(
  userId: string,
  body: { role?: UserRole; disabled?: boolean; password?: string },
) {
  return sealedFetch<User>(`/api/v1/users/${encodeURIComponent(userId)}`, 'PATCH', body)
}

export function listNodes() {
  return apiFetch<NodeOverview[]>('/api/v1/nodes')
}

export function createNode(body: {
  id: string
  display_name?: string
  ssh_host: string
  ssh_port?: number
  ssh_user?: string
  jump_host?: string
  jump_port?: number
  jump_user?: string
  password?: string
  jump_password?: string
  apps_root?: string
  bench_root?: string
  models_root?: string
}) {
  return sealedFetch<{ node: Node }>('/api/v1/nodes', 'POST', body)
}

export function updateNode(
  nodeId: string,
  body: {
    display_name?: string
    ssh_host?: string
    ssh_port?: number
    ssh_user?: string
    jump_host?: string
    jump_port?: number
    jump_user?: string
    password?: string
    jump_password?: string
    status?: string
    apps_root?: string
    bench_root?: string
    models_root?: string
  },
) {
  return sealedFetch<Node>(`/api/v1/nodes/${encodeURIComponent(nodeId)}`, 'PATCH', body)
}

export function deleteNode(nodeId: string) {
  return apiFetch<{ ok: boolean }>(`/api/v1/nodes/${encodeURIComponent(nodeId)}`, {
    method: 'DELETE',
  })
}

export function bootstrapNode(nodeId: string, body: BootstrapNodeRequest) {
  return apiFetch<BootstrapResponse>(`/api/v1/nodes/${encodeURIComponent(nodeId)}/bootstrap`, {
    method: 'POST',
    body: JSON.stringify(body),
  })
}

export function issueAgentToken(nodeId: string) {
  return apiFetch<{ agent_token: string }>(`/api/v1/nodes/${encodeURIComponent(nodeId)}/agent-token`, {
    method: 'POST',
  })
}

export function getSSHPublicKey() {
  return apiFetch<{ public_key: string }>('/api/v1/system/ssh-public-key')
}

export function upgradeNodeAgent(nodeId: string) {
  return apiFetch<BootstrapResponse>(`/api/v1/nodes/${encodeURIComponent(nodeId)}/upgrade`, {
    method: 'POST',
  })
}

// --- SSE Streams ---
export interface StreamSubscription {
  close: () => void
}

interface EventStreamHandlers {
  onOpen?: () => void
  onEvent: (event: string, data: string) => void
  onEnd?: () => void
  onError?: () => void
}

// EventSource cannot send headers, so streams use fetch to keep the JWT out of URLs.
// With retryMs set it reconnects like EventSource; otherwise the caller handles reconnects.
function openEventStream(path: string, handlers: EventStreamHandlers, retryMs?: number): StreamSubscription {
  let closed = false
  let ctrl: AbortController | null = null
  let retryTimer: number | null = null

  const scheduleRetry = () => {
    if (closed || retryMs === undefined) return
    retryTimer = window.setTimeout(run, retryMs)
  }

  const run = async () => {
    retryTimer = null
    if (closed) return
    ctrl = new AbortController()
    let fatal = false
    try {
      const headers = new Headers({ Accept: 'text/event-stream' })
      const token = getStoredToken()
      if (token) headers.set('Authorization', `Bearer ${token}`)
      const resp = await fetch(path, { headers, signal: ctrl.signal, cache: 'no-store' })
      if (!resp.ok || !resp.body) {
        fatal = true
        if (resp.status === 401 && unauthorizedHandler) unauthorizedHandler()
        throw new Error(`stream failed (${resp.status})`)
      }
      if (closed) return
      handlers.onOpen?.()
      const reader = resp.body.pipeThrough(new TextDecoderStream()).getReader()
      let buf = ''
      let event = ''
      let data: string[] = []
      for (;;) {
        const { value, done } = await reader.read()
        if (done) break
        buf += value
        let nl: number
        while ((nl = buf.indexOf('\n')) >= 0) {
          let line = buf.slice(0, nl)
          buf = buf.slice(nl + 1)
          if (line.endsWith('\r')) line = line.slice(0, -1)
          if (line === '') {
            if (data.length && !closed) handlers.onEvent(event || 'message', data.join('\n'))
            event = ''
            data = []
            continue
          }
          if (line.startsWith(':')) continue
          const colon = line.indexOf(':')
          const field = colon < 0 ? line : line.slice(0, colon)
          let val = colon < 0 ? '' : line.slice(colon + 1)
          if (val.startsWith(' ')) val = val.slice(1)
          if (field === 'event') event = val
          else if (field === 'data') data.push(val)
        }
      }
      if (closed) return
      if (retryMs === undefined && handlers.onEnd) {
        handlers.onEnd()
        return
      }
      handlers.onError?.()
      scheduleRetry()
    } catch {
      if (closed) return
      handlers.onError?.()
      if (!fatal) scheduleRetry()
    }
  }

  void run()

  return {
    close() {
      closed = true
      if (retryTimer !== null) {
        window.clearTimeout(retryTimer)
        retryTimer = null
      }
      ctrl?.abort()
    },
  }
}

function parseEvent<T>(data: string): T | null {
  try {
    return JSON.parse(data) as T
  } catch {
    return null
  }
}

export function subscribeOverview(handlers: {
  onOverview: (ov: ClusterOverview) => void
  onOpen?: () => void
  onError?: () => void
}): StreamSubscription {
  let closed = false
  let sub: StreamSubscription | null = null
  let retryTimer: number | null = null
  let attempt = 0

  const connect = () => {
    retryTimer = null
    if (closed) return
    sub = openEventStream('/api/v1/stream/overview', {
      onOpen: () => {
        attempt = 0
        handlers.onOpen?.()
      },
      onEvent: (event, data) => {
        if (closed || event !== 'overview') return
        const ov = parseEvent<ClusterOverview>(data)
        if (ov) handlers.onOverview(ov)
      },
      onError: () => {
        if (closed) return
        handlers.onError?.()
        sub?.close()
        sub = null
        const delay = Math.min(12000, 1000 * Math.pow(1.5, attempt))
        attempt += 1
        retryTimer = window.setTimeout(connect, delay)
      },
    })
  }

  connect()

  return {
    close() {
      closed = true
      if (retryTimer !== null) {
        window.clearTimeout(retryTimer)
        retryTimer = null
      }
      sub?.close()
      sub = null
    },
  }
}

export function subscribeInstanceLogs(
  nodeId: string,
  appId: string,
  instId: string,
  opts: { tail?: number; follow?: boolean },
  handlers: {
    onLog: (evt: LogEvent) => void
    onOpen?: () => void
    onEnd?: () => void
    onError?: () => void
  },
): StreamSubscription {
  const follow = opts.follow !== false
  const qs = new URLSearchParams({
    tail: String(opts.tail ?? 200),
    follow: follow ? 'true' : 'false',
  })
  const url = `/api/v1/nodes/${encodeURIComponent(nodeId)}/apps/${encodeURIComponent(appId)}/instances/${encodeURIComponent(instId)}/logs?${qs.toString()}`
  let closed = false
  let sub: StreamSubscription | null = null
  sub = openEventStream(
    url,
    {
      onOpen: () => {
        if (!closed) handlers.onOpen?.()
      },
      onEvent: (event, data) => {
        if (closed) return
        if (event === 'end') {
          closed = true
          handlers.onEnd?.()
          sub?.close()
          return
        }
        if (event !== 'log') return
        const evt = parseEvent<LogEvent>(data)
        if (evt) handlers.onLog(evt)
      },
      onEnd: follow
        ? undefined
        : () => {
            if (closed) return
            closed = true
            handlers.onEnd?.()
          },
      onError: () => {
        if (!closed) handlers.onError?.()
      },
    },
    follow ? 3000 : undefined,
  )

  return {
    close() {
      closed = true
      sub?.close()
    },
  }
}

// --- Phase 4: EvalScope Benchmark ---
export function getBenchPresets(nodeId: string) {
  return apiFetch<BenchPresetsResponse>(`/api/v1/benchmarks/presets?node=${encodeURIComponent(nodeId)}`)
}

export function listBenchmarks(params: { node?: string; app?: string; status?: string; limit?: number } = {}) {
  const qs = new URLSearchParams()
  if (params.node) qs.set('node', params.node)
  if (params.app) qs.set('app', params.app)
  if (params.status) qs.set('status', params.status)
  if (params.limit) qs.set('limit', String(params.limit))
  const suffix = qs.toString() ? `?${qs.toString()}` : ''
  return apiFetch<BenchRunDetail[]>(`/api/v1/benchmarks${suffix}`)
}

export function startBenchmark(body: StartBenchRequest) {
  return apiFetch<BenchRunDetail>('/api/v1/benchmarks', {
    method: 'POST',
    body: JSON.stringify(body),
  })
}

export function getBenchmark(runId: string) {
  return apiFetch<BenchRunDetail>(`/api/v1/benchmarks/${encodeURIComponent(runId)}`)
}

export function cancelBenchmark(runId: string) {
  return apiFetch<{ ok: boolean }>(`/api/v1/benchmarks/${encodeURIComponent(runId)}/cancel`, {
    method: 'POST',
  })
}

export function compareBenchmarks(ids: string[]) {
  return apiFetch<BenchCompareResponse>(`/api/v1/benchmarks/compare?ids=${encodeURIComponent(ids.join(','))}`)
}

export function subscribeBenchmarkStream(
  runId: string,
  handlers: {
    onStatus?: (evt: BenchStatusEvent) => void
    onLog?: (evt: BenchLogEvent) => void
    onHardware?: (evt: BenchHardwareEvent) => void
    onCaseDone?: (evt: BenchCaseDoneEvent) => void
    onDone?: (evt: BenchDoneEvent) => void
    onOpen?: () => void
    onError?: () => void
  },
): StreamSubscription {
  let closed = false
  const sub = openEventStream(
    `/api/v1/benchmarks/${encodeURIComponent(runId)}/stream`,
    {
      onOpen: () => {
        if (!closed) handlers.onOpen?.()
      },
      onEvent: (event, data) => {
        if (closed) return
        switch (event) {
          case 'status': {
            const evt = parseEvent<BenchStatusEvent>(data)
            if (evt) handlers.onStatus?.(evt)
            break
          }
          case 'log': {
            const evt = parseEvent<BenchLogEvent>(data)
            if (evt) handlers.onLog?.(evt)
            break
          }
          case 'hardware': {
            const evt = parseEvent<BenchHardwareEvent>(data)
            if (evt) handlers.onHardware?.(evt)
            break
          }
          case 'case_done': {
            const evt = parseEvent<BenchCaseDoneEvent>(data)
            if (evt) handlers.onCaseDone?.(evt)
            break
          }
          case 'done': {
            closed = true
            const evt = parseEvent<BenchDoneEvent>(data)
            if (evt) handlers.onDone?.(evt)
            sub.close()
            break
          }
        }
      },
      onError: () => {
        if (!closed) handlers.onError?.()
      },
    },
    3000,
  )

  return {
    close() {
      closed = true
      sub.close()
    },
  }
}
