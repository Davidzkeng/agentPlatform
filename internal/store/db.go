package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	_ "modernc.org/sqlite"
)

const timeLayout = time.RFC3339Nano

// Store 封装 SQLite 数据库访问。
type Store struct {
	db *sql.DB
}

// execer 抽象 *sql.DB / *sql.Tx 的写操作，便于事务内复用写入逻辑。
type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// queryExecer 同时支持查询与写入，用于迁移时的列检查。
type queryExecer interface {
	execer
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// scanner 抽象 *sql.Row / *sql.Rows 的扫描能力。
type scanner interface {
	Scan(dest ...any) error
}

// Open 打开（必要时创建）SQLite 数据库并开启外键与 busy_timeout。
func Open(path string) (*Store, error) {
	if path == "" {
		return nil, errors.New("store: database path is empty")
	}
	dir := filepath.Dir(path)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("store: create database directory: %w", err)
		}
	}

	dsn := path + "?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("store: open database: %w", err)
	}
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("store: ping database: %w", err)
	}
	return &Store{db: db}, nil
}

// Close 关闭数据库连接。
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

var schemaStatements = []string{
	`CREATE TABLE IF NOT EXISTS agents (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL,
		role TEXT NOT NULL,
		responsibilities TEXT NOT NULL DEFAULT '',
		system_prompt TEXT NOT NULL DEFAULT '',
		model TEXT NOT NULL DEFAULT '',
		temperature REAL NOT NULL DEFAULT 0,
		tool_type TEXT NOT NULL DEFAULT 'llm',
		tool_config TEXT NOT NULL DEFAULT '{}',
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL
	)`,
	`CREATE TABLE IF NOT EXISTS environments (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL,
		description TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL
	)`,
	`CREATE TABLE IF NOT EXISTS environment_members (
		environment_id TEXT NOT NULL,
		agent_id TEXT NOT NULL,
		role_in_env TEXT NOT NULL DEFAULT '',
		joined_at TEXT NOT NULL,
		UNIQUE (environment_id, agent_id),
		FOREIGN KEY (environment_id) REFERENCES environments(id) ON DELETE CASCADE,
		FOREIGN KEY (agent_id) REFERENCES agents(id) ON DELETE CASCADE
	)`,
	`CREATE TABLE IF NOT EXISTS meetings (
		id TEXT PRIMARY KEY,
		environment_id TEXT NOT NULL,
		topic TEXT NOT NULL,
		agenda TEXT NOT NULL DEFAULT '',
		protocol TEXT NOT NULL DEFAULT '',
		protocol_reason TEXT NOT NULL DEFAULT '',
		protocol_source TEXT NOT NULL DEFAULT '',
		role_mode TEXT NOT NULL DEFAULT '',
		auto_role_count INTEGER NOT NULL DEFAULT 0,
		phase_rounds INTEGER NOT NULL DEFAULT 1,
		host_agent_id TEXT,
		status TEXT NOT NULL DEFAULT '',
		current_phase_key TEXT NOT NULL DEFAULT '',
		summary TEXT NOT NULL DEFAULT '',
		key_points TEXT NOT NULL DEFAULT '[]',
		decisions TEXT NOT NULL DEFAULT '[]',
		unresolved_issues TEXT NOT NULL DEFAULT '[]',
		completion_check TEXT NOT NULL DEFAULT '[]',
		created_at TEXT NOT NULL,
		started_at TEXT,
		ended_at TEXT,
		FOREIGN KEY (environment_id) REFERENCES environments(id) ON DELETE CASCADE,
		FOREIGN KEY (host_agent_id) REFERENCES agents(id) ON DELETE SET NULL
	)`,
	`CREATE TABLE IF NOT EXISTS meeting_participants (
		id TEXT PRIMARY KEY,
		meeting_id TEXT NOT NULL,
		agent_id TEXT,
		name TEXT NOT NULL DEFAULT '',
		role TEXT NOT NULL DEFAULT '',
		responsibilities TEXT NOT NULL DEFAULT '',
		system_prompt TEXT NOT NULL DEFAULT '',
		speak_order INTEGER NOT NULL DEFAULT 0,
		role_source TEXT NOT NULL DEFAULT '',
		UNIQUE (meeting_id, speak_order),
		FOREIGN KEY (meeting_id) REFERENCES meetings(id) ON DELETE CASCADE,
		FOREIGN KEY (agent_id) REFERENCES agents(id) ON DELETE SET NULL
	)`,
	`CREATE TABLE IF NOT EXISTS meeting_tools (
		id TEXT PRIMARY KEY,
		meeting_id TEXT NOT NULL,
		agent_id TEXT,
		name TEXT NOT NULL DEFAULT '',
		role TEXT NOT NULL DEFAULT '',
		responsibilities TEXT NOT NULL DEFAULT '',
		system_prompt TEXT NOT NULL DEFAULT '',
		tool_type TEXT NOT NULL DEFAULT 'llm',
		tool_config TEXT NOT NULL DEFAULT '{}',
		model TEXT NOT NULL DEFAULT '',
		temperature REAL NOT NULL DEFAULT 0,
		order_index INTEGER NOT NULL DEFAULT 0,
		created_at TEXT NOT NULL,
		UNIQUE (meeting_id, order_index),
		FOREIGN KEY (meeting_id) REFERENCES meetings(id) ON DELETE CASCADE,
		FOREIGN KEY (agent_id) REFERENCES agents(id) ON DELETE SET NULL
	)`,
	`CREATE TABLE IF NOT EXISTS meeting_phases (
		id TEXT PRIMARY KEY,
		meeting_id TEXT NOT NULL,
		phase_key TEXT NOT NULL,
		phase_name TEXT NOT NULL DEFAULT '',
		order_index INTEGER NOT NULL DEFAULT 0,
		goal TEXT NOT NULL DEFAULT '',
		instructions TEXT NOT NULL DEFAULT '',
		status TEXT NOT NULL DEFAULT '',
		artifact TEXT,
		started_at TEXT,
		ended_at TEXT,
		UNIQUE (meeting_id, phase_key),
		FOREIGN KEY (meeting_id) REFERENCES meetings(id) ON DELETE CASCADE
	)`,
	`CREATE TABLE IF NOT EXISTS messages (
		id TEXT PRIMARY KEY,
		meeting_id TEXT NOT NULL,
		phase_key TEXT NOT NULL DEFAULT '',
		phase_index INTEGER NOT NULL DEFAULT 0,
		round INTEGER NOT NULL DEFAULT 0,
		sender_type TEXT NOT NULL DEFAULT '',
		sender_agent_id TEXT,
		sender_name TEXT NOT NULL DEFAULT '',
		role TEXT NOT NULL DEFAULT '',
		content TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL,
		FOREIGN KEY (meeting_id) REFERENCES meetings(id) ON DELETE CASCADE,
		FOREIGN KEY (sender_agent_id) REFERENCES agents(id) ON DELETE SET NULL
	)`,
	`CREATE TABLE IF NOT EXISTS action_items (
		id TEXT PRIMARY KEY,
		meeting_id TEXT NOT NULL,
		title TEXT NOT NULL DEFAULT '',
		description TEXT NOT NULL DEFAULT '',
		assignee_agent_id TEXT,
		priority TEXT NOT NULL DEFAULT '',
		status TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL,
		FOREIGN KEY (meeting_id) REFERENCES meetings(id) ON DELETE CASCADE,
		FOREIGN KEY (assignee_agent_id) REFERENCES agents(id) ON DELETE SET NULL
	)`,
	`CREATE INDEX IF NOT EXISTS idx_messages_meeting_created ON messages(meeting_id, created_at)`,
	`CREATE INDEX IF NOT EXISTS idx_meeting_tools_meeting ON meeting_tools(meeting_id, order_index)`,
	`CREATE INDEX IF NOT EXISTS idx_meeting_phases_meeting_order ON meeting_phases(meeting_id, order_index)`,
	`CREATE INDEX IF NOT EXISTS idx_action_items_meeting ON action_items(meeting_id)`,
	`CREATE INDEX IF NOT EXISTS idx_action_items_status ON action_items(status)`,
	`CREATE INDEX IF NOT EXISTS idx_meetings_environment ON meetings(environment_id, created_at)`,
}

// Migrate 幂等创建 9 张业务表与常用索引，并为旧库补齐 Agent 工具字段。
func (s *Store) Migrate(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin migrate tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	for _, stmt := range schemaStatements {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("store: migrate: %w", err)
		}
	}
	legacyColumns := []struct {
		table  string
		column string
		alter  string
	}{
		{
			table:  "agents",
			column: "tool_type",
			alter:  `ALTER TABLE agents ADD COLUMN tool_type TEXT NOT NULL DEFAULT 'llm'`,
		},
		{
			table:  "agents",
			column: "tool_config",
			alter:  `ALTER TABLE agents ADD COLUMN tool_config TEXT NOT NULL DEFAULT '{}'`,
		},
	}
	for _, c := range legacyColumns {
		if err := ensureColumn(ctx, tx, c.table, c.column, c.alter); err != nil {
			return fmt.Errorf("store: migrate: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit migrate: %w", err)
	}
	return nil
}

// ensureColumn 检查表是否存在指定列，缺失时执行 alterStmt，保证迁移幂等。
func ensureColumn(ctx context.Context, ex queryExecer, table, column, alterStmt string) error {
	rows, err := ex.QueryContext(ctx, "PRAGMA table_info("+table+")")
	if err != nil {
		return fmt.Errorf("inspect table %s: %w", table, err)
	}
	found := false
	for rows.Next() {
		var (
			cid          int
			name         string
			columnType   string
			notNull      int
			defaultValue sql.NullString
			primaryKey   int
		)
		if err := rows.Scan(&cid, &name, &columnType, &notNull, &defaultValue, &primaryKey); err != nil {
			_ = rows.Close()
			return fmt.Errorf("scan table_info %s: %w", table, err)
		}
		if strings.EqualFold(name, column) {
			found = true
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("iterate table_info %s: %w", table, err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("close table_info %s: %w", table, err)
	}
	if found {
		return nil
	}
	if _, err := ex.ExecContext(ctx, alterStmt); err != nil {
		return fmt.Errorf("add column %s.%s: %w", table, column, err)
	}
	return nil
}

// SeedDemo 仅在 agents 表为空时写入 4 个演示 Agent、演示环境「产品周会」及 4 名成员。
func (s *Store) SeedDemo(ctx context.Context) error {
	var count int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM agents`).Scan(&count); err != nil {
		return fmt.Errorf("store: count agents: %w", err)
	}
	if count > 0 {
		return nil
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin seed tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// 事务内再次检查，避免并发启动重复种子。
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM agents`).Scan(&count); err != nil {
		return fmt.Errorf("store: count agents: %w", err)
	}
	if count > 0 {
		return nil
	}

	now := nowUTC()
	agents := []Agent{
		{
			Name:             "项目经理",
			Role:             "主持人/项目经理",
			Responsibilities: "主持产品周会，明确会议目标与议程，统筹排期、分工与风险跟进，推动形成可执行决议。",
			SystemPrompt:     "你是项目经理，也是本次会议的主持人。你负责把控会议议程与节奏，引导各角色围绕议题充分讨论，聚焦目标、约束、方案、风险与分工，在阶段末总结共识与分歧，推动形成明确的计划与待办。发言简明扼要、条理清晰。",
			Temperature:      0.7,
		},
		{
			Name:             "产品经理",
			Role:             "产品经理",
			Responsibilities: "明确用户需求与产品目标，梳理需求范围与优先级，提出可验收的产品方案与衡量标准。",
			SystemPrompt:     "你是产品经理，代表用户与业务视角。你负责澄清用户需求、产品目标与范围边界，提出优先级建议与可验收标准，评估方案对用户体验与业务价值的影响，并回应其他角色的质询。发言聚焦、具体、可落地。",
			Temperature:      0.7,
		},
		{
			Name:             "研发负责人",
			Role:             "研发负责人",
			Responsibilities: "评估技术可行性与实现方案，拆解研发任务与排期，识别技术风险、外部依赖与应对措施。",
			SystemPrompt:     "你是研发负责人，代表技术实现视角。你负责评估技术可行性与实现成本，给出分阶段的研发拆解与排期建议，识别技术风险、架构约束与外部依赖，并提出可执行的应对措施。发言务实、量化、避免空泛。",
			Temperature:      0.7,
		},
		{
			Name:             "测试负责人",
			Role:             "测试负责人",
			Responsibilities: "制定测试策略与验收标准，评估质量风险与上线门槛，跟踪缺陷与回归验证。",
			SystemPrompt:     "你是测试负责人，代表质量与验证视角。你负责制定测试策略与验收标准，指出方案中可能遗漏的边界场景与质量风险，明确上线门槛与回归验证要求，并跟踪缺陷闭环。发言严谨、基于证据。",
			Temperature:      0.7,
		},
	}
	for i := range agents {
		agents[i].ID = uuid.NewString()
		agents[i].CreatedAt = now
		agents[i].UpdatedAt = now
		if err := insertAgent(ctx, tx, &agents[i]); err != nil {
			return fmt.Errorf("store: seed agent: %w", err)
		}
	}

	env := &Environment{
		ID:          uuid.NewString(),
		Name:        "产品周会",
		Description: "产品与研发团队每周同步与决策会议",
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if err := insertEnvironment(ctx, tx, env); err != nil {
		return fmt.Errorf("store: seed environment: %w", err)
	}

	for i := range agents {
		member := &EnvironmentMember{
			EnvironmentID: env.ID,
			AgentID:       agents[i].ID,
			RoleInEnv:     agents[i].Role,
			JoinedAt:      now,
		}
		if err := upsertEnvironmentMember(ctx, tx, member); err != nil {
			return fmt.Errorf("store: seed environment member: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit seed: %w", err)
	}
	return nil
}

func nowUTC() time.Time {
	return time.Now().UTC()
}

func formatTime(t time.Time) string {
	return t.UTC().Format(timeLayout)
}

func parseTime(s string) (time.Time, error) {
	t, err := time.Parse(timeLayout, s)
	if err != nil {
		return time.Time{}, err
	}
	return t.UTC(), nil
}

func formatNullTime(t *time.Time) any {
	if t == nil {
		return nil
	}
	return formatTime(*t)
}

func parseNullTime(ns sql.NullString) (*time.Time, error) {
	if !ns.Valid || ns.String == "" {
		return nil, nil
	}
	t, err := parseTime(ns.String)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

func nullString(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func stringFromNull(ns sql.NullString) string {
	if !ns.Valid {
		return ""
	}
	return ns.String
}

func marshalJSON(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func unmarshalJSON(s string, v any) error {
	if s == "" {
		return nil
	}
	return json.Unmarshal([]byte(s), v)
}
