package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/google/uuid"
)

const (
	defaultAgentToolType   = "llm"
	defaultAgentToolConfig = "{}"
)

const agentColumns = `id, name, role, responsibilities, system_prompt, model, temperature, tool_type, tool_config, created_at, updated_at`

// CreateAgent 创建 Agent，ID 为空时自动生成。
func (s *Store) CreateAgent(ctx context.Context, a *Agent) error {
	if a.ID == "" {
		a.ID = uuid.NewString()
	}
	now := nowUTC()
	if a.CreatedAt.IsZero() {
		a.CreatedAt = now
	} else {
		a.CreatedAt = a.CreatedAt.UTC()
	}
	a.UpdatedAt = now

	if err := insertAgent(ctx, s.db, a); err != nil {
		return fmt.Errorf("store: create agent: %w", err)
	}
	return nil
}

func insertAgent(ctx context.Context, ex execer, a *Agent) error {
	if err := normalizeAgentTool(a); err != nil {
		return err
	}
	_, err := ex.ExecContext(ctx,
		`INSERT INTO agents (id, name, role, responsibilities, system_prompt, model, temperature, tool_type, tool_config, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		a.ID, a.Name, a.Role, a.Responsibilities, a.SystemPrompt, a.Model, a.Temperature,
		a.ToolType, string(a.ToolConfig), formatTime(a.CreatedAt), formatTime(a.UpdatedAt),
	)
	return err
}

// GetAgent 按 ID 查询 Agent；不存在时返回 sql.ErrNoRows。
func (s *Store) GetAgent(ctx context.Context, id string) (*Agent, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+agentColumns+` FROM agents WHERE id = ?`, id)
	a, err := scanAgent(row)
	if err != nil {
		return nil, err
	}
	return a, nil
}

func scanAgent(sc scanner) (*Agent, error) {
	var a Agent
	var toolType, toolConfig sql.NullString
	var createdAt, updatedAt string
	if err := sc.Scan(&a.ID, &a.Name, &a.Role, &a.Responsibilities, &a.SystemPrompt,
		&a.Model, &a.Temperature, &toolType, &toolConfig, &createdAt, &updatedAt); err != nil {
		return nil, err
	}
	a.ToolType = strings.TrimSpace(toolType.String)
	if a.ToolType == "" {
		a.ToolType = defaultAgentToolType
	}
	cfg := strings.TrimSpace(toolConfig.String)
	if cfg == "" || cfg == "null" {
		cfg = defaultAgentToolConfig
	}
	a.ToolConfig = json.RawMessage(cfg)
	t, err := parseTime(createdAt)
	if err != nil {
		return nil, fmt.Errorf("store: parse agent created_at: %w", err)
	}
	a.CreatedAt = t
	t, err = parseTime(updatedAt)
	if err != nil {
		return nil, fmt.Errorf("store: parse agent updated_at: %w", err)
	}
	a.UpdatedAt = t
	return &a, nil
}

// ListAgents 按创建时间升序列出全部 Agent。
func (s *Store) ListAgents(ctx context.Context) ([]Agent, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+agentColumns+` FROM agents ORDER BY created_at ASC, id ASC`)
	if err != nil {
		return nil, fmt.Errorf("store: list agents: %w", err)
	}
	defer rows.Close()

	agents := make([]Agent, 0)
	for rows.Next() {
		a, err := scanAgent(rows)
		if err != nil {
			return nil, fmt.Errorf("store: scan agent: %w", err)
		}
		agents = append(agents, *a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: iterate agents: %w", err)
	}
	return agents, nil
}

// UpdateAgent 更新 Agent 的字段；不存在时返回 sql.ErrNoRows。
func (s *Store) UpdateAgent(ctx context.Context, a *Agent) error {
	if err := normalizeAgentTool(a); err != nil {
		return fmt.Errorf("store: update agent: %w", err)
	}
	a.UpdatedAt = nowUTC()
	res, err := s.db.ExecContext(ctx,
		`UPDATE agents SET name = ?, role = ?, responsibilities = ?, system_prompt = ?, model = ?, temperature = ?, tool_type = ?, tool_config = ?, updated_at = ?
		 WHERE id = ?`,
		a.Name, a.Role, a.Responsibilities, a.SystemPrompt, a.Model, a.Temperature,
		a.ToolType, string(a.ToolConfig), formatTime(a.UpdatedAt), a.ID,
	)
	if err != nil {
		return fmt.Errorf("store: update agent: %w", err)
	}
	if err := ensureAffected(res); err != nil {
		return err
	}
	return nil
}

// DeleteAgent 删除 Agent；不存在时返回 sql.ErrNoRows。
func (s *Store) DeleteAgent(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM agents WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("store: delete agent: %w", err)
	}
	if err := ensureAffected(res); err != nil {
		return err
	}
	return nil
}

func normalizeAgentTool(a *Agent) error {
	a.ToolType = strings.TrimSpace(a.ToolType)
	if a.ToolType == "" {
		a.ToolType = defaultAgentToolType
	}
	raw := bytes.TrimSpace(a.ToolConfig)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		a.ToolConfig = json.RawMessage(defaultAgentToolConfig)
		return nil
	}
	var compacted bytes.Buffer
	if err := json.Compact(&compacted, raw); err != nil {
		return fmt.Errorf("store: invalid agent toolConfig JSON: %w", err)
	}
	a.ToolConfig = json.RawMessage(compacted.Bytes())
	return nil
}

func ensureAffected(res sql.Result) error {
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}
