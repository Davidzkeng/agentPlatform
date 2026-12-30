package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
)

const environmentColumns = `id, name, description, created_at, updated_at`

// CreateEnvironment 创建环境，ID 为空时自动生成。
func (s *Store) CreateEnvironment(ctx context.Context, e *Environment) error {
	if e.ID == "" {
		e.ID = uuid.NewString()
	}
	now := nowUTC()
	if e.CreatedAt.IsZero() {
		e.CreatedAt = now
	} else {
		e.CreatedAt = e.CreatedAt.UTC()
	}
	e.UpdatedAt = now

	if err := insertEnvironment(ctx, s.db, e); err != nil {
		return fmt.Errorf("store: create environment: %w", err)
	}
	return nil
}

func insertEnvironment(ctx context.Context, ex execer, e *Environment) error {
	_, err := ex.ExecContext(ctx,
		`INSERT INTO environments (id, name, description, created_at, updated_at) VALUES (?, ?, ?, ?, ?)`,
		e.ID, e.Name, e.Description, formatTime(e.CreatedAt), formatTime(e.UpdatedAt),
	)
	return err
}

// GetEnvironment 按 ID 查询环境；不存在时返回 sql.ErrNoRows。
func (s *Store) GetEnvironment(ctx context.Context, id string) (*Environment, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+environmentColumns+` FROM environments WHERE id = ?`, id)
	return scanEnvironment(row)
}

func scanEnvironment(sc scanner) (*Environment, error) {
	var e Environment
	var createdAt, updatedAt string
	if err := sc.Scan(&e.ID, &e.Name, &e.Description, &createdAt, &updatedAt); err != nil {
		return nil, err
	}
	t, err := parseTime(createdAt)
	if err != nil {
		return nil, fmt.Errorf("store: parse environment created_at: %w", err)
	}
	e.CreatedAt = t
	t, err = parseTime(updatedAt)
	if err != nil {
		return nil, fmt.Errorf("store: parse environment updated_at: %w", err)
	}
	e.UpdatedAt = t
	return &e, nil
}

// ListEnvironments 按创建时间升序列出全部环境。
func (s *Store) ListEnvironments(ctx context.Context) ([]Environment, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+environmentColumns+` FROM environments ORDER BY created_at ASC, id ASC`)
	if err != nil {
		return nil, fmt.Errorf("store: list environments: %w", err)
	}
	defer rows.Close()

	envs := make([]Environment, 0)
	for rows.Next() {
		e, err := scanEnvironment(rows)
		if err != nil {
			return nil, fmt.Errorf("store: scan environment: %w", err)
		}
		envs = append(envs, *e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: iterate environments: %w", err)
	}
	return envs, nil
}

// UpdateEnvironment 更新环境名称与描述；不存在时返回 sql.ErrNoRows。
func (s *Store) UpdateEnvironment(ctx context.Context, e *Environment) error {
	e.UpdatedAt = nowUTC()
	res, err := s.db.ExecContext(ctx,
		`UPDATE environments SET name = ?, description = ?, updated_at = ? WHERE id = ?`,
		e.Name, e.Description, formatTime(e.UpdatedAt), e.ID,
	)
	if err != nil {
		return fmt.Errorf("store: update environment: %w", err)
	}
	if err := ensureAffected(res); err != nil {
		return err
	}
	return nil
}

// DeleteEnvironment 删除环境（级联删除成员、会议、参与人、阶段、消息与待办）；不存在时返回 sql.ErrNoRows。
func (s *Store) DeleteEnvironment(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM environments WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("store: delete environment: %w", err)
	}
	if err := ensureAffected(res); err != nil {
		return err
	}
	return nil
}

// AddEnvironmentMember 将 Agent 加入环境；roleInEnv 为空时默认取 Agent.Role。
// 重复添加同一 Agent 时更新 role_in_env（upsert）。
func (s *Store) AddEnvironmentMember(ctx context.Context, m *EnvironmentMember) error {
	if m.EnvironmentID == "" || m.AgentID == "" {
		return errors.New("store: environment_id and agent_id are required")
	}

	var agentRole string
	if err := s.db.QueryRowContext(ctx, `SELECT role FROM agents WHERE id = ?`, m.AgentID).Scan(&agentRole); err != nil {
		return err
	}
	var exists int
	if err := s.db.QueryRowContext(ctx, `SELECT 1 FROM environments WHERE id = ?`, m.EnvironmentID).Scan(&exists); err != nil {
		return err
	}

	if m.RoleInEnv == "" {
		m.RoleInEnv = agentRole
	}
	if m.JoinedAt.IsZero() {
		m.JoinedAt = nowUTC()
	} else {
		m.JoinedAt = m.JoinedAt.UTC()
	}

	if err := upsertEnvironmentMember(ctx, s.db, m); err != nil {
		return fmt.Errorf("store: add environment member: %w", err)
	}
	return nil
}

func upsertEnvironmentMember(ctx context.Context, ex execer, m *EnvironmentMember) error {
	_, err := ex.ExecContext(ctx,
		`INSERT INTO environment_members (environment_id, agent_id, role_in_env, joined_at)
		 VALUES (?, ?, ?, ?)
		 ON CONFLICT(environment_id, agent_id) DO UPDATE SET role_in_env = excluded.role_in_env`,
		m.EnvironmentID, m.AgentID, m.RoleInEnv, formatTime(m.JoinedAt),
	)
	return err
}

// RemoveEnvironmentMember 将 Agent 移出环境；成员不存在时返回 sql.ErrNoRows。
func (s *Store) RemoveEnvironmentMember(ctx context.Context, environmentID, agentID string) error {
	res, err := s.db.ExecContext(ctx,
		`DELETE FROM environment_members WHERE environment_id = ? AND agent_id = ?`,
		environmentID, agentID,
	)
	if err != nil {
		return fmt.Errorf("store: remove environment member: %w", err)
	}
	if err := ensureAffected(res); err != nil {
		return err
	}
	return nil
}

// ListEnvironmentMembers 列出环境成员（含 Agent 详情），按加入时间、名称稳定排序。
func (s *Store) ListEnvironmentMembers(ctx context.Context, environmentID string) ([]EnvironmentMember, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT em.environment_id, em.agent_id, em.role_in_env, em.joined_at,
		        a.id, a.name, a.role, a.responsibilities, a.system_prompt, a.model, a.temperature, a.created_at, a.updated_at
		 FROM environment_members em
		 JOIN agents a ON a.id = em.agent_id
		 WHERE em.environment_id = ?
		 ORDER BY em.joined_at ASC, a.name ASC, em.agent_id ASC`,
		environmentID,
	)
	if err != nil {
		return nil, fmt.Errorf("store: list environment members: %w", err)
	}
	defer rows.Close()

	members := make([]EnvironmentMember, 0)
	for rows.Next() {
		var m EnvironmentMember
		var joinedAt, agentCreatedAt, agentUpdatedAt string
		var a Agent
		if err := rows.Scan(
			&m.EnvironmentID, &m.AgentID, &m.RoleInEnv, &joinedAt,
			&a.ID, &a.Name, &a.Role, &a.Responsibilities, &a.SystemPrompt, &a.Model, &a.Temperature,
			&agentCreatedAt, &agentUpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("store: scan environment member: %w", err)
		}
		t, err := parseTime(joinedAt)
		if err != nil {
			return nil, fmt.Errorf("store: parse member joined_at: %w", err)
		}
		m.JoinedAt = t
		if a.CreatedAt, err = parseTime(agentCreatedAt); err != nil {
			return nil, fmt.Errorf("store: parse member agent created_at: %w", err)
		}
		if a.UpdatedAt, err = parseTime(agentUpdatedAt); err != nil {
			return nil, fmt.Errorf("store: parse member agent updated_at: %w", err)
		}
		m.Agent = &a
		members = append(members, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: iterate environment members: %w", err)
	}
	return members, nil
}
