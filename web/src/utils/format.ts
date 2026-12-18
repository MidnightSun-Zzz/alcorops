export function mibToGiB(mib: number, decimals = 1): string {
  if (!mib || mib <= 0) return '0'
  const gib = mib / 1024
  return gib >= 100 ? gib.toFixed(0) : gib.toFixed(decimals)
}

export function formatClock(d: Date | string | undefined | null): string {
  if (!d) return '--:--:--'
  const dt = typeof d === 'string' ? new Date(d) : d
  if (Number.isNaN(dt.getTime())) return '--:--:--'
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${pad(dt.getHours())}:${pad(dt.getMinutes())}:${pad(dt.getSeconds())}`
}

export function formatLogTime(d: Date | string | undefined | null): string {
  if (!d) return '--:--:--'
  const dt = typeof d === 'string' ? new Date(d) : d
  if (Number.isNaN(dt.getTime())) return '--:--:--'
  const pad = (n: number) => String(n).padStart(2, '0')
  const clock = `${pad(dt.getHours())}:${pad(dt.getMinutes())}:${pad(dt.getSeconds())}`
  const now = new Date()
  if (
    dt.getFullYear() === now.getFullYear() &&
    dt.getMonth() === now.getMonth() &&
    dt.getDate() === now.getDate()
  ) {
    return clock
  }
  return `${pad(dt.getMonth() + 1)}-${pad(dt.getDate())} ${clock}`
}

export function formatDateTime(d: string | undefined | null): string {
  if (!d) return '-'
  const dt = new Date(d)
  if (Number.isNaN(dt.getTime())) return d
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${dt.getFullYear()}-${pad(dt.getMonth() + 1)}-${pad(dt.getDate())} ${pad(dt.getHours())}:${pad(dt.getMinutes())}:${pad(dt.getSeconds())}`
}

export function formatRelativeDuration(d: string | undefined | null, nowMs = Date.now()): string {
  if (!d) return ''
  const ts = Date.parse(d)
  if (Number.isNaN(ts)) return ''
  const diffSec = Math.max(0, Math.floor((nowMs - ts) / 1000))
  if (diffSec < 60) return '不足 1 分钟'
  const totalMin = Math.floor(diffSec / 60)
  if (totalMin < 60) return `${totalMin} 分钟`
  const totalHours = Math.floor(totalMin / 60)
  const remMin = totalMin % 60
  if (totalHours < 24) {
    return remMin > 0 && totalHours < 12 ? `${totalHours} 小时 ${remMin} 分钟` : `${totalHours} 小时`
  }
  const days = Math.floor(totalHours / 24)
  const remHours = totalHours % 24
  return remHours > 0 && days < 7 ? `${days} 天 ${remHours} 小时` : `${days} 天`
}

export function accelDisplay(accel: string | undefined): string {
  switch ((accel || '').toLowerCase()) {
    case 'dcu':
      return 'DCU'
    case 'nvidia':
    case 'rocm':
      return 'GPU'
    case 'ascend':
      return 'NPU'
    case 'mlu':
      return 'MLU'
    case 'musa':
      return 'MUSA'
    case 'cpu':
      return 'CPU'
    default:
      return '加速卡'
  }
}

export function accelFullLabel(accel: string | undefined): string {
  switch ((accel || '').toLowerCase()) {
    case 'dcu':
      return '海光 DCU'
    case 'nvidia':
      return 'NVIDIA GPU'
    case 'ascend':
      return '华为昇腾 NPU'
    case 'mlu':
      return '寒武纪 MLU'
    case 'musa':
      return '摩尔线程 MUSA'
    case 'rocm':
      return 'AMD ROCm GPU'
    case 'cpu':
      return 'CPU'
    default:
      return '异构加速卡'
  }
}

export function parseDeviceIndices(raw: string | undefined): number[] {
  if (!raw) return []
  const seen = new Set<number>()
  const out: number[] = []
  for (const part of raw.split(',')) {
    const trimmed = part.trim()
    if (!trimmed) continue
    const n = Number(trimmed)
    if (Number.isInteger(n) && n >= 0 && !seen.has(n)) {
      seen.add(n)
      out.push(n)
    }
  }
  return out.sort((a, b) => a - b)
}

export function formatDeviceLabel(raw: string | undefined, accel?: string): string {
  const nums = parseDeviceIndices(raw)
  if (nums.length === 0) return 'CPU / 未分配'
  const prefix = accelDisplay(accel)
  return `${prefix} ${nums.join(',')}`
}

export interface StatusAppearance {
  label: string
  tone: 'running' | 'pending' | 'stopped' | 'error'
}

export function instanceStatusMeta(status: string): StatusAppearance {
  switch (status) {
    case 'running':
      return { label: '运行中', tone: 'running' }
    case 'restarting':
    case 'starting':
    case 'created':
      return { label: '启动中', tone: 'pending' }
    case 'stopping':
      return { label: '停止中', tone: 'pending' }
    case 'exited':
    case 'not-created':
    case 'stopped':
      return { label: '已停止', tone: 'stopped' }
    case 'dead':
    case 'removing':
      return { label: '异常', tone: 'error' }
    default:
      return { label: status || '未知', tone: 'stopped' }
  }
}

export function healthMeta(health: string): { label: string; tone: 'healthy' | 'starting' | 'unhealthy' | 'none' } {
  switch (health) {
    case 'healthy':
      return { label: 'healthy', tone: 'healthy' }
    case 'starting':
      return { label: 'starting', tone: 'starting' }
    case 'unhealthy':
      return { label: 'unhealthy', tone: 'unhealthy' }
    default:
      return { label: '-', tone: 'none' }
  }
}

export function formatBytes(bytes: number): string {
  if (!bytes || bytes <= 0) return '0 B'
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  let i = 0
  let v = bytes
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024
    i += 1
  }
  return `${v >= 100 ? v.toFixed(0) : v.toFixed(1)} ${units[i]}`
}

export function copyText(text: string): Promise<boolean> {
  if (navigator.clipboard && navigator.clipboard.writeText) {
    return navigator.clipboard.writeText(text).then(
      () => true,
      () => fallbackCopy(text),
    )
  }
  return Promise.resolve(fallbackCopy(text))
}

function fallbackCopy(text: string): boolean {
  try {
    const ta = document.createElement('textarea')
    ta.value = text
    ta.style.position = 'fixed'
    ta.style.left = '-9999px'
    document.body.appendChild(ta)
    ta.select()
    const ok = document.execCommand('copy')
    document.body.removeChild(ta)
    return ok
  } catch {
    return false
  }
}
