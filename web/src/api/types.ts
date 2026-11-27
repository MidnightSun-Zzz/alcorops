export type UserRole = 'admin' | 'operator' | 'viewer'

export interface User {
  id: string
  username: string
  role: UserRole
  disabled: boolean
  created_at: string
  updated_at: string
}

export interface LoginResponse {
  token: string
  expires_at: string
  user: User
}

export interface Node {
  id: string
  display_name: string
  ssh_host: string
  ssh_port: number
  ssh_user: string
  status: 'online' | 'maintenance' | 'offline' | string
  accelerator: string
  gpu_count: number
  gpu_vram_mib: number
  agent_version: string
  apps_root: string
  bench_root: string
  models_root: string
  last_seen_at?: string
  created_at: string
  updated_at: string
}

export interface CardMetrics {
  index: number
  name?: string
  temp_c: number
  power_w: number
  power_cap_w: number
  vram_used_mib: number
  vram_total_mib: number
  vram_pct: number
  util_pct: number
  mode?: string
  owners: string[]
}

export interface HardwareSnapshot {
  accelerator: 'dcu' | 'nvidia' | 'cpu' | 'none' | string
  hostname: string
  collected_at: string
  cards: CardMetrics[]
  total_vram_used_mib: number
  total_vram_total_mib: number
}

export interface ContainerState {
  name: string
  role: string
  compose_service: string
  status: string
  health: string
  uptime: string
  started_at?: string
  image?: string
  managed: boolean
  exit_code?: number
  oom_killed?: boolean
  last_health_log?: string
}

export interface InstanceSummary {
  app_id: string
  instance_id: string
  ref: string
  project: string
  version: string
  port: string
  devices: string
  status: string
  health: string
  uptime: string
  managed: boolean
  drift: string[]
  note?: string
  containers: ContainerState[]
  env_masked: Record<string, string>
}

export interface AcceleratorSpec {
  type: string
  allocation: string
}

export interface NetworkSpec {
  mode: string
  port_env: string
  health_path: string
  health_auth_env: string
}

export interface ConfigurableEnv {
  key: string
  label: string
  type: 'string' | 'image' | 'port' | 'devices' | 'int' | 'float' | 'enum' | string
  options?: string[]
}

export interface APISpec {
  protocol: string
  served_model_env: string
  api_key_env: string
}

export interface AppSummary {
  node_id?: string
  id: string
  name: string
  category: string
  runtime: string
  topology: string
  multi_instance: boolean
  accelerator: AcceleratorSpec
  network: NetworkSpec
  configurable_envs: ConfigurableEnv[]
  api: APISpec
  instances: InstanceSummary[]
}

export interface NodeOverview {
  node: Node
  online: boolean
  hardware?: HardwareSnapshot
  apps: AppSummary[]
}

export interface ClusterOverview {
  timestamp: string
  nodes: NodeOverview[]
}

export interface Task {
  id: string
  node_id: string
  app_id: string
  instance_id: string
  action: string
  status: 'pending' | 'running' | 'succeeded' | 'failed' | 'cancelled' | string
  payload_json: string
  result_json: string
  error_msg: string
  operator_id: string
  started_at?: string
  finished_at?: string
  created_at: string
}

export interface AuditLog {
  id: number
  operator_id: string
  operator_name: string
  action: string
  target_type: string
  target_id: string
  detail_json: string
  ip_addr: string
  created_at: string
}

export interface RevisionInfo {
  tag: string
  version: string
  created_at: string
  env_masked?: Record<string, string>
  compose_yaml?: string
}

export interface DockerImageInfo {
  id: string
  repo_tags: string[]
  size_bytes: number
  created_at: string
}

export type InstanceActionType = 'start' | 'stop' | 'restart' | 'recreate'

export interface ConflictInstance {
  app_id?: string
  instance_id?: string
  container_name: string
  managed: boolean
}

export interface CardConflict {
  card_index: number
  containers: string[]
  details?: ConflictInstance[]
}

export interface ActionRequest {
  remove?: boolean
  snapshot?: boolean
  no_wait?: boolean
  stop_conflicts?: boolean
  force?: boolean
}

export interface ActionResponse {
  ok: boolean
  message: string
  snapshot_tag?: string
  conflicts?: CardConflict[]
  stopped_conflicts?: string[]
}

export interface UpdateConfigRequest {
  updates: Record<string, string>
  apply?: boolean
  snapshot?: boolean
  no_wait?: boolean
  note?: string
}

export interface UpdateConfigResponse {
  ok: boolean
  applied: boolean
  env_masked: Record<string, string>
  snapshot_tag?: string
  message: string
}

export interface CreateInstanceRequest {
  instance_id?: string
  clone_from?: string
  updates?: Record<string, string>
  start?: boolean
}

export interface RollbackRequest {
  revision: string
  no_wait?: boolean
}

export interface LogEvent {
  container: string
  stream: string
  line: string
  ts: string
}

export interface ModelDirInfo {
  name: string
  path: string
  is_dir: boolean
  modified_at: string
}

export interface TemplateInfo {
  id: string
  name: string
  description: string
  category: string
  runtime: string
  accelerator: string
  topology: string
  multi_instance: boolean
  defaults?: Record<string, unknown>
  service_yaml?: string
  compose_yaml?: string
  env_example?: string
}

export interface DeployAppRequest {
  app_id: string
  app_name: string
  template_id?: string
  service_yaml: string
  compose_yaml: string
  env: Record<string, string>
  instances?: Record<string, string>[]
  start?: boolean
  no_wait?: boolean
  stop_conflicts?: boolean
}

export interface UpdateAppSettingsRequest {
  multi_instance?: boolean
  name?: string
}

export interface UpdateAppSettingsResponse {
  ok: boolean
  app_id: string
  multi_instance: boolean
  name: string
  message: string
}

export interface BootstrapNodeRequest {
  ssh_host?: string
  ssh_port?: number
  ssh_user?: string
  auth_method: 'key' | 'password'
  private_key?: string
  passphrase?: string
  password?: string
  server_ws_url: string
  agent_token?: string
  rotate_token?: boolean
  apps_root?: string
  models_root?: string
  use_sudo?: boolean
}

export interface BootstrapStep {
  name: string
  label: string
  status: 'pending' | 'running' | 'done' | 'failed' | string
  detail?: string
}

export interface BootstrapResponse {
  task_id: string
  task: Task
}
