package store

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
	_ "modernc.org/sqlite"
)

type Store struct {
	db *sql.DB
}

type User struct {
	ID           string    `json:"id"`
	Username     string    `json:"username"`
	PasswordHash string    `json:"-"`
	Role         string    `json:"role"`
	Disabled     bool      `json:"disabled"`
	TokenVersion int64     `json:"-"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

type Node struct {
	ID               string     `json:"id"`
	DisplayName      string     `json:"display_name"`
	SSHHost          string     `json:"ssh_host"`
	SSHPort          int        `json:"ssh_port"`
	SSHUser          string     `json:"ssh_user"`
	JumpHost         string     `json:"jump_host,omitempty"`
	JumpPort         int        `json:"jump_port,omitempty"`
	JumpUser         string     `json:"jump_user,omitempty"`
	AgentTokenHash   string     `json:"-"`
	Status           string     `json:"status"`
	Accelerator      string     `json:"accelerator"`
	GPUCount         int        `json:"gpu_count"`
	GPUVRAMMiB       int        `json:"gpu_vram_mib"`
	AgentVersion     string     `json:"agent_version"`
	AgentUninstalled bool       `json:"agent_uninstalled"`
	HostKey          string     `json:"-"`
	JumpHostKey      string     `json:"-"`
	SSHPasswordEnc   string     `json:"-"`
	JumpPasswordEnc  string     `json:"-"`
	SSHVerified      bool       `json:"ssh_verified"`
	HasPassword      bool       `json:"has_password"`
	JumpHasPassword  bool       `json:"jump_has_password"`
	AppsRoot         string     `json:"apps_root"`
	BenchRoot        string     `json:"bench_root"`
	ModelsRoot       string     `json:"models_root"`
	LastSeenAt       *time.Time `json:"last_seen_at,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at"`
}

type Task struct {
	ID          string     `json:"id"`
	NodeID      string     `json:"node_id"`
	AppID       string     `json:"app_id"`
	InstanceID  string     `json:"instance_id"`
	Action      string     `json:"action"`
	Status      string     `json:"status"`
	PayloadJSON string     `json:"payload_json"`
	ResultJSON  string     `json:"result_json"`
	ErrorMsg    string     `json:"error_msg"`
	OperatorID  string     `json:"operator_id"`
	StartedAt   *time.Time `json:"started_at,omitempty"`
	FinishedAt  *time.Time `json:"finished_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
}

type ConfigRevision struct {
	ID          string    `json:"id"`
	NodeID      string    `json:"node_id"`
	AppID       string    `json:"app_id"`
	RevisionTag string    `json:"revision_tag"`
	Version     string    `json:"version"`
	EnvMasked   string    `json:"env_masked"`
	ComposeYAML string    `json:"compose_yaml"`
	OperatorID  string    `json:"operator_id"`
	Note        string    `json:"note"`
	CreatedAt   time.Time `json:"created_at"`
}

type AuditLog struct {
	ID           int64     `json:"id"`
	OperatorID   string    `json:"operator_id"`
	OperatorName string    `json:"operator_name"`
	Action       string    `json:"action"`
	TargetType   string    `json:"target_type"`
	TargetID     string    `json:"target_id"`
	DetailJSON   string    `json:"detail_json"`
	IPAddr       string    `json:"ip_addr"`
	CreatedAt    time.Time `json:"created_at"`
}

const schemaSQL = `
CREATE TABLE IF NOT EXISTS users (
  id            TEXT PRIMARY KEY,
  username      TEXT NOT NULL UNIQUE,
  password_hash TEXT NOT NULL,
  role          TEXT NOT NULL CHECK (role IN ('admin', 'operator', 'viewer')),
  disabled      INTEGER NOT NULL DEFAULT 0,
  created_at    DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at    DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS nodes (
  id               TEXT PRIMARY KEY,
  display_name     TEXT NOT NULL,
  ssh_host         TEXT NOT NULL,
  ssh_port         INTEGER NOT NULL DEFAULT 22,
  ssh_user         TEXT NOT NULL DEFAULT 'root',
  jump_host        TEXT NOT NULL DEFAULT '',
  jump_port        INTEGER NOT NULL DEFAULT 22,
  jump_user        TEXT NOT NULL DEFAULT '',
  agent_token_hash TEXT NOT NULL,
  status           TEXT NOT NULL DEFAULT 'offline' CHECK (status IN ('online', 'maintenance', 'offline')),
  accelerator      TEXT NOT NULL DEFAULT 'unknown',
  gpu_count        INTEGER NOT NULL DEFAULT 0,
  gpu_vram_mib     INTEGER NOT NULL DEFAULT 0,
  agent_version    TEXT NOT NULL DEFAULT '',
  apps_root        TEXT NOT NULL DEFAULT '/data/ai/apps',
  bench_root       TEXT NOT NULL DEFAULT '/data/ai/bench',
  models_root      TEXT NOT NULL DEFAULT '/data/ai/models',
  last_seen_at     DATETIME,
  created_at       DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at       DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS tasks (
  id           TEXT PRIMARY KEY,
  node_id      TEXT NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
  app_id       TEXT NOT NULL DEFAULT '',
  instance_id  TEXT NOT NULL DEFAULT '',
  action       TEXT NOT NULL,
  status       TEXT NOT NULL CHECK (status IN ('pending', 'running', 'succeeded', 'failed', 'cancelled')),
  payload_json TEXT NOT NULL DEFAULT '{}',
  result_json  TEXT NOT NULL DEFAULT '{}',
  error_msg    TEXT NOT NULL DEFAULT '',
  operator_id  TEXT NOT NULL DEFAULT '',
  started_at   DATETIME,
  finished_at  DATETIME,
  created_at   DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_tasks_node_created ON tasks(node_id, created_at DESC);

CREATE TABLE IF NOT EXISTS config_revisions (
  id           TEXT PRIMARY KEY,
  node_id      TEXT NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
  app_id       TEXT NOT NULL,
  revision_tag TEXT NOT NULL,
  version      TEXT NOT NULL DEFAULT '',
  env_masked   TEXT NOT NULL,
  compose_yaml TEXT NOT NULL,
  operator_id  TEXT NOT NULL DEFAULT '',
  note         TEXT NOT NULL DEFAULT '',
  created_at   DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_revisions_lookup ON config_revisions(node_id, app_id, created_at DESC);

CREATE TABLE IF NOT EXISTS bench_runs (
  id           TEXT PRIMARY KEY,
  node_id      TEXT NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
  app_id       TEXT NOT NULL,
  instance_id  TEXT NOT NULL,
  model_name   TEXT NOT NULL,
  app_version  TEXT NOT NULL DEFAULT '',
  devices      TEXT NOT NULL DEFAULT '',
  tp_size      INTEGER NOT NULL DEFAULT 1,
  preset       TEXT NOT NULL DEFAULT 'custom',
  status       TEXT NOT NULL CHECK (status IN ('pending', 'running', 'succeeded', 'failed', 'cancelled')),
  remote_dir   TEXT NOT NULL DEFAULT '',
  report_md    TEXT NOT NULL DEFAULT '',
  operator_id  TEXT NOT NULL DEFAULT '',
  started_at   DATETIME,
  finished_at  DATETIME,
  created_at   DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_bench_runs_created ON bench_runs(created_at DESC);

CREATE TABLE IF NOT EXISTS bench_cases (
  id            INTEGER PRIMARY KEY AUTOINCREMENT,
  run_id        TEXT NOT NULL REFERENCES bench_runs(id) ON DELETE CASCADE,
  case_name     TEXT NOT NULL,
  parallel      INTEGER NOT NULL,
  num_requests  INTEGER NOT NULL,
  in_tokens     INTEGER NOT NULL,
  out_tokens    INTEGER NOT NULL,
  success       INTEGER NOT NULL DEFAULT 0,
  failed        INTEGER NOT NULL DEFAULT 0,
  qps           REAL NOT NULL DEFAULT 0,
  out_tok_s     REAL NOT NULL DEFAULT 0,
  ttft_avg_s    REAL NOT NULL DEFAULT 0,
  ttft_p95_s    REAL NOT NULL DEFAULT 0,
  tpot_avg_s    REAL NOT NULL DEFAULT 0,
  latency_avg_s REAL NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_bench_cases_run ON bench_cases(run_id);

CREATE TABLE IF NOT EXISTS audit_logs (
  id            INTEGER PRIMARY KEY AUTOINCREMENT,
  operator_id   TEXT NOT NULL,
  operator_name TEXT NOT NULL,
  action        TEXT NOT NULL,
  target_type   TEXT NOT NULL,
  target_id     TEXT NOT NULL,
  detail_json   TEXT NOT NULL DEFAULT '{}',
  ip_addr       TEXT NOT NULL DEFAULT '',
  created_at    DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_audit_created ON audit_logs(created_at DESC);
`

func Open(dbPath string) (*Store, error) {
	if dbPath != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
			return nil, err
		}
	}
	dsn := dbPath
	if !strings.Contains(dsn, "?") {
		dsn += "?_pragma=journal_mode(WAL)&_pragma=foreign_keys(ON)&_pragma=busy_timeout(5000)"
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if _, err := db.Exec("PRAGMA journal_mode=WAL; PRAGMA foreign_keys=ON;"); err != nil {
		_ = db.Close()
		return nil, err
	}
	if _, err := db.Exec(schemaSQL); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("apply migrations: %w", err)
	}
	if err := ensureUserColumns(db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("apply user column migrations: %w", err)
	}
	if err := ensureNodeColumns(db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("apply node column migrations: %w", err)
	}
	if err := ensureBenchColumns(db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("apply bench column migrations: %w", err)
	}
	return &Store{db: db}, nil
}

func ensureUserColumns(db *sql.DB) error {
	existing, err := tableColumns(db, "users")
	if err != nil {
		return err
	}
	if !existing["token_version"] {
		if _, err := db.Exec(`ALTER TABLE users ADD COLUMN token_version INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
	}
	return nil
}

func ensureNodeColumns(db *sql.DB) error {
	existing, err := tableColumns(db, "nodes")
	if err != nil {
		return err
	}
	migrations := []struct {
		column  string
		ddlType string
	}{
		{"jump_host", "TEXT NOT NULL DEFAULT ''"},
		{"jump_port", "INTEGER NOT NULL DEFAULT 22"},
		{"jump_user", "TEXT NOT NULL DEFAULT ''"},
		{"agent_uninstalled", "INTEGER NOT NULL DEFAULT 0"},
		{"host_key", "TEXT NOT NULL DEFAULT ''"},
		{"jump_host_key", "TEXT NOT NULL DEFAULT ''"},
		{"ssh_password_enc", "TEXT NOT NULL DEFAULT ''"},
		{"jump_password_enc", "TEXT NOT NULL DEFAULT ''"},
	}
	for _, m := range migrations {
		if existing[m.column] {
			continue
		}
		if _, err := db.Exec(fmt.Sprintf("ALTER TABLE nodes ADD COLUMN %s %s", m.column, m.ddlType)); err != nil {
			return err
		}
	}
	if !existing["host_key"] {
		// Nodes that never connected cannot have a running Agent, so they become deletable.
		if _, err := db.Exec(`UPDATE nodes SET agent_uninstalled = 1 WHERE last_seen_at IS NULL`); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) Close() error {
	return s.db.Close()
}

func (s *Store) JournalMode() (string, error) {
	var mode string
	err := s.db.QueryRow("PRAGMA journal_mode;").Scan(&mode)
	return mode, err
}

func HashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func GenerateToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// --- Users ---

func (s *Store) EnsureAdminUser(username, password string) (bool, error) {
	var count int
	if err := s.db.QueryRow("SELECT COUNT(*) FROM users").Scan(&count); err != nil {
		return false, err
	}
	if count > 0 {
		return false, nil
	}
	if _, err := s.CreateUser(username, password, "admin"); err != nil {
		return false, err
	}
	return true, nil
}

func (s *Store) CreateUser(username, password, role string) (*User, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return nil, err
	}
	id := uuid.NewString()
	now := time.Now().UTC()
	_, err = s.db.Exec(
		`INSERT INTO users (id, username, password_hash, role, disabled, created_at, updated_at) VALUES (?, ?, ?, ?, 0, ?, ?)`,
		id, username, string(hash), role, now, now,
	)
	if err != nil {
		return nil, err
	}
	return s.GetUserByID(id)
}

func (s *Store) GetUserByUsername(username string) (*User, error) {
	row := s.db.QueryRow(`SELECT id, username, password_hash, role, disabled, token_version, created_at, updated_at FROM users WHERE username = ?`, username)
	return scanUser(row)
}

func (s *Store) GetUserByID(id string) (*User, error) {
	row := s.db.QueryRow(`SELECT id, username, password_hash, role, disabled, token_version, created_at, updated_at FROM users WHERE id = ?`, id)
	return scanUser(row)
}

func (s *Store) ListUsers() ([]User, error) {
	rows, err := s.db.Query(`SELECT id, username, password_hash, role, disabled, token_version, created_at, updated_at FROM users ORDER BY created_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]User, 0)
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *u)
	}
	return out, rows.Err()
}

func (s *Store) UpdateUser(id string, role *string, disabled *bool, newPassword *string) (*User, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	row := tx.QueryRow(`SELECT id, username, password_hash, role, disabled, token_version, created_at, updated_at FROM users WHERE id = ?`, id)
	u, err := scanUser(row)
	if err != nil {
		return nil, err
	}

	nextRole := u.Role
	if role != nil && *role != "" {
		nextRole = *role
	}
	nextDisabled := u.Disabled
	if disabled != nil {
		nextDisabled = *disabled
	}

	if u.Role == "admin" && !u.Disabled && (nextRole != "admin" || nextDisabled) {
		var activeAdmins int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM users WHERE role = 'admin' AND disabled = 0`).Scan(&activeAdmins); err != nil {
			return nil, err
		}
		if activeAdmins <= 1 {
			return nil, fmt.Errorf("cannot demote or disable the last active admin")
		}
	}

	revoke := nextRole != u.Role || nextDisabled != u.Disabled
	u.Role = nextRole
	u.Disabled = nextDisabled
	if newPassword != nil && *newPassword != "" {
		revoke = true
		if len(*newPassword) < 6 {
			return nil, fmt.Errorf("password must be >= 6 chars")
		}
		hash, err := bcrypt.GenerateFromPassword([]byte(*newPassword), bcrypt.DefaultCost)
		if err != nil {
			return nil, err
		}
		u.PasswordHash = string(hash)
	}
	disInt := 0
	if u.Disabled {
		disInt = 1
	}
	if _, err := tx.Exec(
		`UPDATE users SET role=?, disabled=?, password_hash=?, token_version=token_version+?, updated_at=? WHERE id=?`,
		u.Role, disInt, u.PasswordHash, boolInt(revoke), time.Now().UTC(), id,
	); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.GetUserByID(id)
}

func (s *Store) ChangePassword(userID, oldPassword, newPassword string) error {
	if len(newPassword) < 6 {
		return fmt.Errorf("new password must be >= 6 chars")
	}
	u, err := s.GetUserByID(userID)
	if err != nil || u.Disabled {
		return fmt.Errorf("user unavailable")
	}
	if !VerifyPassword(u.PasswordHash, oldPassword) {
		return fmt.Errorf("current password is incorrect")
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(newPassword), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(
		`UPDATE users SET password_hash = ?, token_version = token_version + 1, updated_at = ? WHERE id = ?`,
		string(hash), time.Now().UTC(), userID,
	)
	return err
}

func VerifyPassword(hash, password string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}

type scanner interface {
	Scan(dest ...any) error
}

func scanUser(sc scanner) (*User, error) {
	var u User
	var dis int
	if err := sc.Scan(&u.ID, &u.Username, &u.PasswordHash, &u.Role, &dis, &u.TokenVersion, &u.CreatedAt, &u.UpdatedAt); err != nil {
		return nil, err
	}
	u.Disabled = dis != 0
	return &u, nil
}

// --- Nodes ---

func (s *Store) CreateNode(n Node) (*Node, string, error) {
	rawToken, err := GenerateToken()
	if err != nil {
		return nil, "", err
	}
	if n.SSHPort == 0 {
		n.SSHPort = 22
	}
	if n.SSHUser == "" {
		n.SSHUser = "root"
	}
	n.JumpHost = strings.TrimSpace(n.JumpHost)
	if n.JumpPort <= 0 {
		n.JumpPort = 22
	}
	n.JumpUser = strings.TrimSpace(n.JumpUser)
	if n.AppsRoot == "" {
		n.AppsRoot = "/data/ai/apps"
	}
	if n.BenchRoot == "" {
		n.BenchRoot = "/data/ai/bench"
	}
	if n.ModelsRoot == "" {
		n.ModelsRoot = "/data/ai/models"
	}
	if n.DisplayName == "" {
		n.DisplayName = n.ID
	}
	now := time.Now().UTC()
	_, err = s.db.Exec(
		`INSERT INTO nodes (id, display_name, ssh_host, ssh_port, ssh_user, jump_host, jump_port, jump_user, agent_token_hash, status, accelerator, agent_uninstalled, host_key, jump_host_key, ssh_password_enc, jump_password_enc, apps_root, bench_root, models_root, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 'offline', 'unknown', 1, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		n.ID, n.DisplayName, n.SSHHost, n.SSHPort, n.SSHUser, n.JumpHost, n.JumpPort, n.JumpUser, HashToken(rawToken),
		n.HostKey, n.JumpHostKey, n.SSHPasswordEnc, n.JumpPasswordEnc, n.AppsRoot, n.BenchRoot, n.ModelsRoot, now, now,
	)
	if err != nil {
		return nil, "", err
	}
	created, err := s.GetNode(n.ID)
	return created, rawToken, err
}

func (s *Store) GetNode(id string) (*Node, error) {
	row := s.db.QueryRow(`SELECT id, display_name, ssh_host, ssh_port, ssh_user, jump_host, jump_port, jump_user, agent_token_hash, status, accelerator, gpu_count, gpu_vram_mib, agent_version, agent_uninstalled, host_key, jump_host_key, ssh_password_enc, jump_password_enc, apps_root, bench_root, models_root, last_seen_at, created_at, updated_at FROM nodes WHERE id = ?`, id)
	return scanNode(row)
}

func (s *Store) ListNodes() ([]Node, error) {
	rows, err := s.db.Query(`SELECT id, display_name, ssh_host, ssh_port, ssh_user, jump_host, jump_port, jump_user, agent_token_hash, status, accelerator, gpu_count, gpu_vram_mib, agent_version, agent_uninstalled, host_key, jump_host_key, ssh_password_enc, jump_password_enc, apps_root, bench_root, models_root, last_seen_at, created_at, updated_at FROM nodes ORDER BY created_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Node, 0)
	for rows.Next() {
		n, err := scanNode(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *n)
	}
	return out, rows.Err()
}

func (s *Store) VerifyNodeToken(nodeID, rawToken string) (*Node, bool) {
	n, err := s.GetNode(nodeID)
	if err != nil {
		return nil, false
	}
	gotHash := HashToken(rawToken)
	if subtle.ConstantTimeCompare([]byte(gotHash), []byte(n.AgentTokenHash)) != 1 {
		return nil, false
	}
	return n, true
}

func (s *Store) UpdateNodeHeartbeat(nodeID, accel string, gpuCount, gpuVRAMMiB int, agentVersion string) error {
	now := time.Now().UTC()
	_, err := s.db.Exec(
		`UPDATE nodes SET status = CASE WHEN status = 'maintenance' THEN 'maintenance' ELSE 'online' END,
		 accelerator = ?, gpu_count = ?, gpu_vram_mib = ?, agent_version = ?, agent_uninstalled = 0, last_seen_at = ?, updated_at = ?
		 WHERE id = ?`,
		accel, gpuCount, gpuVRAMMiB, agentVersion, now, now, nodeID,
	)
	return err
}

func (s *Store) SetNodeStatus(nodeID, status string) error {
	_, err := s.db.Exec(`UPDATE nodes SET status = ?, updated_at = ? WHERE id = ?`, status, time.Now().UTC(), nodeID)
	return err
}

type NodeMetaPatch struct {
	DisplayName *string
	SSHHost     *string
	SSHUser     *string
	SSHPort     *int
	JumpHost    *string
	JumpPort    *int
	JumpUser    *string
	Status      *string
	AppsRoot    *string
	BenchRoot   *string
	ModelsRoot  *string
	// Connection credentials are replaced together after a successful SSH check.
	Credentials *NodeCredentials
}

type NodeCredentials struct {
	HostKey         string
	JumpHostKey     string
	SSHPasswordEnc  string
	JumpPasswordEnc string
}

func (s *Store) PatchNodeMeta(nodeID string, p NodeMetaPatch) (*Node, error) {
	n, err := s.GetNode(nodeID)
	if err != nil {
		return nil, err
	}
	p.Apply(n)
	_, err = s.db.Exec(
		`UPDATE nodes SET display_name=?, ssh_host=?, ssh_port=?, ssh_user=?, jump_host=?, jump_port=?, jump_user=?, status=?, host_key=?, jump_host_key=?, ssh_password_enc=?, jump_password_enc=?, apps_root=?, bench_root=?, models_root=?, updated_at=? WHERE id=?`,
		n.DisplayName, n.SSHHost, n.SSHPort, n.SSHUser, n.JumpHost, n.JumpPort, n.JumpUser, n.Status,
		n.HostKey, n.JumpHostKey, n.SSHPasswordEnc, n.JumpPasswordEnc, n.AppsRoot, n.BenchRoot, n.ModelsRoot, time.Now().UTC(), nodeID,
	)
	if err != nil {
		return nil, err
	}
	return s.GetNode(nodeID)
}

// Apply merges the patch into n using the same normalization as PatchNodeMeta.
func (p NodeMetaPatch) Apply(n *Node) {
	if p.DisplayName != nil && strings.TrimSpace(*p.DisplayName) != "" {
		n.DisplayName = strings.TrimSpace(*p.DisplayName)
	}
	if p.SSHHost != nil && strings.TrimSpace(*p.SSHHost) != "" {
		n.SSHHost = strings.TrimSpace(*p.SSHHost)
	}
	if p.SSHUser != nil && strings.TrimSpace(*p.SSHUser) != "" {
		n.SSHUser = strings.TrimSpace(*p.SSHUser)
	}
	if p.SSHPort != nil && *p.SSHPort > 0 {
		n.SSHPort = *p.SSHPort
	}
	if p.JumpHost != nil {
		n.JumpHost = strings.TrimSpace(*p.JumpHost)
	}
	if p.JumpPort != nil {
		if *p.JumpPort > 0 {
			n.JumpPort = *p.JumpPort
		} else {
			n.JumpPort = 22
		}
	}
	if p.JumpUser != nil {
		n.JumpUser = strings.TrimSpace(*p.JumpUser)
	}
	if p.Status != nil && strings.TrimSpace(*p.Status) != "" {
		n.Status = strings.TrimSpace(*p.Status)
	}
	if p.AppsRoot != nil && strings.TrimSpace(*p.AppsRoot) != "" {
		n.AppsRoot = strings.TrimSpace(*p.AppsRoot)
	}
	if p.BenchRoot != nil && strings.TrimSpace(*p.BenchRoot) != "" {
		n.BenchRoot = strings.TrimSpace(*p.BenchRoot)
	}
	if p.ModelsRoot != nil && strings.TrimSpace(*p.ModelsRoot) != "" {
		n.ModelsRoot = strings.TrimSpace(*p.ModelsRoot)
	}
	if p.Credentials != nil {
		n.HostKey = p.Credentials.HostKey
		n.JumpHostKey = p.Credentials.JumpHostKey
		n.SSHPasswordEnc = p.Credentials.SSHPasswordEnc
		n.JumpPasswordEnc = p.Credentials.JumpPasswordEnc
	}
	if n.JumpHost == "" {
		n.JumpHostKey, n.JumpPasswordEnc = "", ""
	}
}

func (s *Store) UpdateNodeMeta(nodeID string, displayName, sshHost, sshUser, status *string, sshPort *int) (*Node, error) {
	return s.PatchNodeMeta(nodeID, NodeMetaPatch{
		DisplayName: displayName,
		SSHHost:     sshHost,
		SSHUser:     sshUser,
		SSHPort:     sshPort,
		Status:      status,
	})
}

var ErrNodeAgentNotUninstalled = errors.New("请先卸载节点上的 Agent，并等待操作完成")

func (s *Store) DeleteNode(nodeID string) error {
	result, err := s.db.Exec(`DELETE FROM nodes WHERE id = ? AND agent_uninstalled = 1 AND NOT EXISTS (
		SELECT 1 FROM tasks WHERE node_id = ?
		AND status IN ('pending', 'running') AND action IN ('bootstrap', 'agent_upgrade', 'agent_reinstall', 'agent_uninstall')
	)`, nodeID, nodeID)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count == 0 {
		return ErrNodeAgentNotUninstalled
	}
	return nil
}

func (s *Store) SetAgentUninstalled(nodeID string, uninstalled bool) error {
	_, err := s.db.Exec(`UPDATE nodes SET agent_uninstalled = ?,
		status = CASE WHEN ? THEN 'offline' ELSE status END, updated_at = ? WHERE id = ?`,
		uninstalled, uninstalled, time.Now().UTC(), nodeID)
	return err
}

func (s *Store) RotateNodeToken(nodeID string) (string, error) {
	rawToken, err := GenerateToken()
	if err != nil {
		return "", err
	}
	res, err := s.db.Exec(
		`UPDATE nodes SET agent_token_hash = ?, updated_at = ? WHERE id = ?`,
		HashToken(rawToken), time.Now().UTC(), nodeID,
	)
	if err != nil {
		return "", err
	}
	if rows, _ := res.RowsAffected(); rows == 0 {
		return "", fmt.Errorf("node %q not found", nodeID)
	}
	return rawToken, nil
}

func scanNode(sc scanner) (*Node, error) {
	var n Node
	var lastSeen sql.NullTime
	if err := sc.Scan(
		&n.ID, &n.DisplayName, &n.SSHHost, &n.SSHPort, &n.SSHUser, &n.JumpHost, &n.JumpPort, &n.JumpUser, &n.AgentTokenHash,
		&n.Status, &n.Accelerator, &n.GPUCount, &n.GPUVRAMMiB, &n.AgentVersion, &n.AgentUninstalled,
		&n.HostKey, &n.JumpHostKey, &n.SSHPasswordEnc, &n.JumpPasswordEnc,
		&n.AppsRoot, &n.BenchRoot, &n.ModelsRoot, &lastSeen, &n.CreatedAt, &n.UpdatedAt,
	); err != nil {
		return nil, err
	}
	if lastSeen.Valid {
		t := lastSeen.Time
		n.LastSeenAt = &t
	}
	n.SSHVerified = n.HostKey != "" && (n.JumpHost == "" || n.JumpHostKey != "")
	n.HasPassword = n.SSHPasswordEnc != ""
	n.JumpHasPassword = n.JumpPasswordEnc != ""
	return &n, nil
}

// --- Tasks ---

// ErrNodeAgentTaskRunning identifies a conflicting install or upgrade on this node.
var ErrNodeAgentTaskRunning = errors.New("node agent task already running")

func (s *Store) CreateTask(t Task) (*Task, error) {
	return s.createTask(t, false)
}

// CreateNodeAgentTask reserves the node for a single Agent lifecycle operation.
func (s *Store) CreateNodeAgentTask(t Task) (*Task, error) {
	return s.createTask(t, true)
}

func (s *Store) createTask(t Task, exclusive bool) (*Task, error) {
	if t.ID == "" {
		t.ID = uuid.NewString()
	}
	if t.Status == "" {
		t.Status = "running"
	}
	if t.PayloadJSON == "" {
		t.PayloadJSON = "{}"
	}
	if t.ResultJSON == "" {
		t.ResultJSON = "{}"
	}
	now := time.Now().UTC()
	query := `INSERT INTO tasks (id, node_id, app_id, instance_id, action, status, payload_json, result_json, error_msg, operator_id, started_at, created_at)
	          SELECT ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?`
	args := []any{t.ID, t.NodeID, t.AppID, t.InstanceID, t.Action, t.Status, t.PayloadJSON, t.ResultJSON, t.ErrorMsg, t.OperatorID, now, now}
	if exclusive {
		query += ` WHERE NOT EXISTS (
			SELECT 1 FROM tasks WHERE node_id = ? AND status IN ('pending', 'running')
			AND action IN ('bootstrap', 'agent_upgrade', 'agent_reinstall', 'agent_uninstall')
		)`
		args = append(args, t.NodeID)
	}
	result, err := s.db.Exec(query, args...)
	if err != nil {
		return nil, err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return nil, err
	}
	if count == 0 {
		return nil, ErrNodeAgentTaskRunning
	}
	return s.GetTask(t.ID)
}

func (s *Store) FinishTask(id, status, resultJSON, errMsg string) error {
	if resultJSON == "" {
		resultJSON = "{}"
	}
	_, err := s.db.Exec(
		`UPDATE tasks SET status=?, result_json=?, error_msg=?, finished_at=? WHERE id=?`,
		status, resultJSON, errMsg, time.Now().UTC(), id,
	)
	return err
}

func (s *Store) FailStaleTasks() error {
	_, err := s.db.Exec(
		`UPDATE tasks SET status = 'failed', error_msg = 'control plane restarted before task completed', finished_at = ? WHERE status IN ('pending', 'running')`,
		time.Now().UTC(),
	)
	return err
}

func (s *Store) UpdateTaskProgress(id, resultJSON string) error {
	if resultJSON == "" {
		resultJSON = "{}"
	}
	_, err := s.db.Exec(
		`UPDATE tasks SET result_json=? WHERE id=?`,
		resultJSON, id,
	)
	return err
}

func (s *Store) GetTask(id string) (*Task, error) {
	row := s.db.QueryRow(`SELECT id, node_id, app_id, instance_id, action, status, payload_json, result_json, error_msg, operator_id, started_at, finished_at, created_at FROM tasks WHERE id = ?`, id)
	return scanTask(row)
}

func (s *Store) ListTasks(nodeID string, limit int) ([]Task, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var (
		rows *sql.Rows
		err  error
	)
	if nodeID != "" {
		rows, err = s.db.Query(`SELECT id, node_id, app_id, instance_id, action, status, payload_json, result_json, error_msg, operator_id, started_at, finished_at, created_at FROM tasks WHERE node_id = ? ORDER BY created_at DESC LIMIT ?`, nodeID, limit)
	} else {
		rows, err = s.db.Query(`SELECT id, node_id, app_id, instance_id, action, status, payload_json, result_json, error_msg, operator_id, started_at, finished_at, created_at FROM tasks ORDER BY created_at DESC LIMIT ?`, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Task, 0)
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *t)
	}
	return out, rows.Err()
}

func scanTask(sc scanner) (*Task, error) {
	var t Task
	var started, finished sql.NullTime
	if err := sc.Scan(
		&t.ID, &t.NodeID, &t.AppID, &t.InstanceID, &t.Action, &t.Status,
		&t.PayloadJSON, &t.ResultJSON, &t.ErrorMsg, &t.OperatorID, &started, &finished, &t.CreatedAt,
	); err != nil {
		return nil, err
	}
	if started.Valid {
		ts := started.Time
		t.StartedAt = &ts
	}
	if finished.Valid {
		tf := finished.Time
		t.FinishedAt = &tf
	}
	return &t, nil
}

// --- Config Revisions ---

func (s *Store) CreateRevision(r ConfigRevision) error {
	if r.ID == "" {
		r.ID = uuid.NewString()
	}
	_, err := s.db.Exec(
		`INSERT INTO config_revisions (id, node_id, app_id, revision_tag, version, env_masked, compose_yaml, operator_id, note, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.ID, r.NodeID, r.AppID, r.RevisionTag, r.Version, r.EnvMasked, r.ComposeYAML, r.OperatorID, r.Note, time.Now().UTC(),
	)
	return err
}

// --- Audit Logs ---

func (s *Store) WriteAuditLog(a AuditLog) error {
	if a.DetailJSON == "" {
		a.DetailJSON = "{}"
	}
	_, err := s.db.Exec(
		`INSERT INTO audit_logs (operator_id, operator_name, action, target_type, target_id, detail_json, ip_addr, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		a.OperatorID, a.OperatorName, a.Action, a.TargetType, a.TargetID, a.DetailJSON, a.IPAddr, time.Now().UTC(),
	)
	return err
}

func (s *Store) ListAuditLogs(limit int) ([]AuditLog, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.db.Query(`SELECT id, operator_id, operator_name, action, target_type, target_id, detail_json, ip_addr, created_at FROM audit_logs ORDER BY created_at DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]AuditLog, 0)
	for rows.Next() {
		var a AuditLog
		if err := rows.Scan(&a.ID, &a.OperatorID, &a.OperatorName, &a.Action, &a.TargetType, &a.TargetID, &a.DetailJSON, &a.IPAddr, &a.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
