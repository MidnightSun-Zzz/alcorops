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
  jump_host?: string
  jump_port?: number
  jump_user?: string
  status: 'online' | 'maintenance' | 'offline' | string
  accelerator: string
  gpu_count: number
  gpu_vram_mib: number
  agent_version: string
  agent_uninstalled?: boolean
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
  arch?: string
  agent_target_version?: string
  agent_update_available?: boolean
  agent_upgrade_available?: boolean
  tunnel_upgrade?: boolean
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
  restored_instances?: string[]
  stopped_instances?: string[]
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
  snapshot_env_masked?: Record<string, string>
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
  skip_recreate?: boolean
}

export interface PreflightInstanceReport {
  instance_id: string
  ref: string
  port?: string
  devices?: string
  ok: boolean
  errors?: string[]
  warnings?: string[]
  conflicts?: CardConflict[]
}

export interface PreflightResponse {
  ok: boolean
  errors?: string[]
  warnings?: string[]
  instances: PreflightInstanceReport[]
}

export interface InstancePreflightRequest {
  updates?: Record<string, string>
  stop_conflicts?: boolean
}

export interface RollbackPreflightResponse {
  ok: boolean
  revision: string
  errors?: string[]
  warnings?: string[]
  recreate_instances: string[]
  stop_instances: string[]
  instances: PreflightInstanceReport[]
}

export interface TaskInstanceProgress {
  instance_id: string
  ref: string
  status: 'pending' | 'config_written' | 'starting' | 'ready' | 'failed' | 'skipped' | string
  detail?: string
  error?: string
  conflicts?: CardConflict[]
  stopped_conflicts?: string[]
}

export interface AppTaskProgress {
  phase: 'preparing' | 'starting' | 'succeeded' | 'failed' | string
  message: string
  revision?: string
  snapshot_tag?: string
  stopped_instances?: string[]
  instances: TaskInstanceProgress[]
}

export interface ArchiveAppRequest {
  stop_running?: boolean
  note?: string
}

export interface ArchiveAppResponse {
  ok: boolean
  archive_id: string
  app_id: string
  stopped_instances?: string[]
  message: string
}

export interface ArchivedAppInfo {
  archive_id: string
  app_id: string
  name: string
  category?: string
  runtime?: string
  instances_count: number
  note?: string
  archived_at: string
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

export type AgentSSHOperation = 'install' | 'upgrade' | 'reinstall' | 'uninstall'

export interface BootstrapNodeRequest {
  operation: AgentSSHOperation
  reset_config?: boolean
  host_fingerprint: string
  jump_fingerprint?: string
  ssh_host?: string
  ssh_port?: number
  ssh_user?: string
  auth_method: 'key' | 'password'
  private_key?: string
  passphrase?: string
  password?: string
  jump_host?: string
  jump_port?: number
  jump_user?: string
  disable_jump?: boolean
  jump_auth_method?: 'same' | 'key' | 'password'
  jump_private_key?: string
  jump_passphrase?: string
  jump_password?: string
  server_ws_url?: string
  agent_token?: string
  rotate_token?: boolean
  apps_root?: string
  models_root?: string
  bench_root?: string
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

// --- Phase 4: EvalScope Benchmark ---
export interface BenchCaseSpec {
  parallel: number
  number: number
  min_prompt_length: number
  max_prompt_length: number
  min_tokens: number
  max_tokens: number
  prefix_length?: number
  read_timeout?: number
  connect_timeout?: number
}

export interface BenchPreset {
  id: string
  name: string
  description: string
  cases: BenchCaseSpec[]
}

export interface BenchPresetsResponse {
  available: boolean
  engine: string
  engine_version: string
  base_image: string
  image_ready: boolean
  active_run_id?: string
  presets: BenchPreset[]
  error?: string
}

export interface StartBenchRequest {
  node_id: string
  app_id: string
  instance_id: string
  preset?: string
  cases?: BenchCaseSpec[]
  model_name?: string
  endpoint?: string
  note?: string
}

export interface BenchCardSample {
  index: number
  temp_c: number
  power_w: number
  power_cap_w: number
  vram_pct: number
  util_pct: number
  vram_used_mib: number
  vram_total_mib: number
}

export interface BenchHardwareSample {
  ts: number
  accelerator: string
  cards: BenchCardSample[]
}

export interface BenchHardwareSummary {
  target_devices: number[]
  sample_count: number
  peak_util_pct: number
  avg_util_pct: number
  peak_vram_mib: number
  peak_vram_pct: number
  peak_power_w: number
  avg_power_w: number
  peak_temp_c: number
}

export interface BenchCaseResult {
  id?: number
  run_id?: string
  case_name: string
  parallel: number
  num_requests: number
  in_tokens: number
  out_tokens: number
  success: number
  failed: number
  success_rate: number
  qps: number
  out_tok_s: number
  total_tok_s: number
  ttft_avg_s: number
  ttft_p50_s: number
  ttft_p95_s: number
  ttft_p99_s: number
  tpot_avg_s: number
  tpot_p95_s: number
  latency_avg_s: number
  latency_p95_s: number
}

export interface BenchRunDetail {
  id: string
  node_id: string
  app_id: string
  instance_id: string
  model_name: string
  endpoint: string
  app_version: string
  devices: string
  tp_size: number
  preset: string
  status: 'pending' | 'running' | 'succeeded' | 'failed' | 'cancelled' | string
  note: string
  error_msg: string
  remote_dir: string
  report_md: string
  operator_id: string
  cases_spec?: BenchCaseSpec[]
  hardware_summary?: BenchHardwareSummary
  hardware_samples?: BenchHardwareSample[]
  cases: BenchCaseResult[]
  current_case?: string
  case_index?: number
  total_cases?: number
  started_at?: string
  finished_at?: string
  created_at: string
}

export interface BenchCompareResponse {
  runs: BenchRunDetail[]
}

export interface BenchStatusEvent {
  run_id: string
  status: string
  current_case?: string
  case_index?: number
  total_cases?: number
  message?: string
}

export interface BenchLogEvent {
  run_id: string
  case_name?: string
  stream: string
  line: string
  ts: string
}

export interface BenchHardwareEvent {
  run_id: string
  sample: BenchHardwareSample
}

export interface BenchCaseDoneEvent {
  run_id: string
  case: BenchCaseResult
}

export interface BenchDoneEvent {
  run_id: string
  status: string
  error_msg?: string
  report_md?: string
  hardware_summary?: BenchHardwareSummary
  hardware_samples?: BenchHardwareSample[]
  cases: BenchCaseResult[]
  finished_at?: string
  run?: BenchRunDetail
}
