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

const meetingColumns = `id, environment_id, topic, agenda, protocol, protocol_reason, protocol_source, role_mode,
	auto_role_count, phase_rounds, host_agent_id, status, current_phase_key, summary, key_points, decisions,
	unresolved_issues, completion_check, created_at, started_at, ended_at`

const participantColumns = `id, meeting_id, agent_id, name, role, responsibilities, system_prompt, speak_order, role_source`

const meetingToolColumns = `id, meeting_id, agent_id, name, role, responsibilities, system_prompt, tool_type, tool_config, model, temperature, order_index, created_at`

const phaseColumns = `id, meeting_id, phase_key, phase_name, order_index, goal, instructions, status, artifact, started_at, ended_at`

const messageColumns = `id, meeting_id, phase_key, phase_index, round, sender_type, sender_agent_id, sender_name, role, content, created_at`

const actionItemColumns = `id, meeting_id, title, description, assignee_agent_id, priority, status, created_at, updated_at`

// CreateMeeting 在单个事务内写入会议、参与人快照、工具快照与阶段；自动补全 ID，
// phase_rounds 未填时默认 1。
func (s *Store) CreateMeeting(ctx context.Context, m *Meeting, participants []MeetingParticipant, phases []MeetingPhase, tools []MeetingTool) error {
	if m.ID == "" {
		m.ID = uuid.NewString()
	}
	if m.CreatedAt.IsZero() {
		m.CreatedAt = nowUTC()
	} else {
		m.CreatedAt = m.CreatedAt.UTC()
	}
	if m.PhaseRounds == 0 {
		m.PhaseRounds = 1
	}
	if m.StartedAt != nil {
		t := m.StartedAt.UTC()
		m.StartedAt = &t
	}
	if m.EndedAt != nil {
		t := m.EndedAt.UTC()
		m.EndedAt = &t
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin create meeting tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if err := insertMeeting(ctx, tx, m); err != nil {
		return fmt.Errorf("store: create meeting: %w", err)
	}
	for i := range participants {
		p := &participants[i]
		if p.ID == "" {
			p.ID = uuid.NewString()
		}
		p.MeetingID = m.ID
		if err := insertParticipant(ctx, tx, p); err != nil {
			return fmt.Errorf("store: create meeting participant: %w", err)
		}
	}
	for i := range tools {
		t := &tools[i]
		if t.ID == "" {
			t.ID = uuid.NewString()
		}
		t.MeetingID = m.ID
		if t.CreatedAt.IsZero() {
			t.CreatedAt = nowUTC()
		} else {
			t.CreatedAt = t.CreatedAt.UTC()
		}
		if err := insertMeetingTool(ctx, tx, t); err != nil {
			return fmt.Errorf("store: create meeting tool: %w", err)
		}
	}
	for i := range phases {
		ph := &phases[i]
		if ph.ID == "" {
			ph.ID = uuid.NewString()
		}
		ph.MeetingID = m.ID
		if ph.Status == "" {
			ph.Status = PhaseStatusPending
		}
		if ph.StartedAt != nil {
			t := ph.StartedAt.UTC()
			ph.StartedAt = &t
		}
		if ph.EndedAt != nil {
			t := ph.EndedAt.UTC()
			ph.EndedAt = &t
		}
		if err := insertPhase(ctx, tx, ph); err != nil {
			return fmt.Errorf("store: create meeting phase: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit create meeting: %w", err)
	}
	return nil
}

func insertMeeting(ctx context.Context, ex execer, m *Meeting) error {
	keyPoints, err := marshalJSON(m.KeyPoints)
	if err != nil {
		return err
	}
	decisions, err := marshalJSON(m.Decisions)
	if err != nil {
		return err
	}
	unresolvedIssues, err := marshalJSON(m.UnresolvedIssues)
	if err != nil {
		return err
	}
	completionCheck, err := marshalJSON(m.CompletionCheck)
	if err != nil {
		return err
	}
	_, err = ex.ExecContext(ctx,
		`INSERT INTO meetings (id, environment_id, topic, agenda, protocol, protocol_reason, protocol_source, role_mode,
			auto_role_count, phase_rounds, host_agent_id, status, current_phase_key, summary, key_points, decisions,
			unresolved_issues, completion_check, created_at, started_at, ended_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		m.ID, m.EnvironmentID, m.Topic, m.Agenda, m.Protocol, m.ProtocolReason, m.ProtocolSource, m.RoleMode,
		m.AutoRoleCount, m.PhaseRounds, nullString(m.HostAgentID), m.Status, m.CurrentPhaseKey, m.Summary,
		keyPoints, decisions, unresolvedIssues, completionCheck,
		formatTime(m.CreatedAt), formatNullTime(m.StartedAt), formatNullTime(m.EndedAt),
	)
	return err
}

func insertParticipant(ctx context.Context, ex execer, p *MeetingParticipant) error {
	_, err := ex.ExecContext(ctx,
		`INSERT INTO meeting_participants (id, meeting_id, agent_id, name, role, responsibilities, system_prompt, speak_order, role_source)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		p.ID, p.MeetingID, nullString(p.AgentID), p.Name, p.Role, p.Responsibilities, p.SystemPrompt, p.SpeakOrder, p.RoleSource,
	)
	return err
}

func insertMeetingTool(ctx context.Context, ex execer, t *MeetingTool) error {
	t.ToolType = strings.TrimSpace(t.ToolType)
	if t.ToolType == "" {
		t.ToolType = defaultAgentToolType
	}
	rawConfig := bytes.TrimSpace(t.ToolConfig)
	if len(rawConfig) == 0 || bytes.Equal(rawConfig, []byte("null")) {
		t.ToolConfig = []byte(defaultAgentToolConfig)
	} else {
		var compacted bytes.Buffer
		if err := json.Compact(&compacted, rawConfig); err != nil {
			return fmt.Errorf("invalid meeting tool toolConfig JSON: %w", err)
		}
		t.ToolConfig = append([]byte(nil), compacted.Bytes()...)
	}
	_, err := ex.ExecContext(ctx,
		`INSERT INTO meeting_tools (id, meeting_id, agent_id, name, role, responsibilities, system_prompt, tool_type, tool_config, model, temperature, order_index, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.ID, t.MeetingID, nullString(t.AgentID), t.Name, t.Role, t.Responsibilities, t.SystemPrompt,
		t.ToolType, string(t.ToolConfig), t.Model, t.Temperature, t.OrderIndex, formatTime(t.CreatedAt),
	)
	return err
}

func insertPhase(ctx context.Context, ex execer, ph *MeetingPhase) error {
	var artifact any
	if ph.Artifact != nil {
		b, err := marshalJSON(ph.Artifact)
		if err != nil {
			return err
		}
		artifact = b
	}
	_, err := ex.ExecContext(ctx,
		`INSERT INTO meeting_phases (id, meeting_id, phase_key, phase_name, order_index, goal, instructions, status, artifact, started_at, ended_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		ph.ID, ph.MeetingID, ph.PhaseKey, ph.PhaseName, ph.OrderIndex, ph.Goal, ph.Instructions, ph.Status,
		artifact, formatNullTime(ph.StartedAt), formatNullTime(ph.EndedAt),
	)
	return err
}

// GetMeeting 按 ID 查询会议；不存在时返回 sql.ErrNoRows。
func (s *Store) GetMeeting(ctx context.Context, id string) (*Meeting, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+meetingColumns+` FROM meetings WHERE id = ?`, id)
	return scanMeeting(row)
}

func scanMeeting(sc scanner) (*Meeting, error) {
	var m Meeting
	var hostAgentID, keyPoints, decisions, unresolvedIssues, completionCheck sql.NullString
	var createdAt, startedAt, endedAt sql.NullString
	if err := sc.Scan(
		&m.ID, &m.EnvironmentID, &m.Topic, &m.Agenda, &m.Protocol, &m.ProtocolReason,
		&m.ProtocolSource, &m.RoleMode, &m.AutoRoleCount, &m.PhaseRounds, &hostAgentID,
		&m.Status, &m.CurrentPhaseKey, &m.Summary, &keyPoints, &decisions, &unresolvedIssues, &completionCheck,
		&createdAt, &startedAt, &endedAt,
	); err != nil {
		return nil, err
	}
	m.HostAgentID = stringFromNull(hostAgentID)

	t, err := parseTime(createdAt.String)
	if err != nil {
		return nil, fmt.Errorf("store: parse meeting created_at: %w", err)
	}
	m.CreatedAt = t
	if m.StartedAt, err = parseNullTime(startedAt); err != nil {
		return nil, fmt.Errorf("store: parse meeting started_at: %w", err)
	}
	if m.EndedAt, err = parseNullTime(endedAt); err != nil {
		return nil, fmt.Errorf("store: parse meeting ended_at: %w", err)
	}

	if err := unmarshalJSON(keyPoints.String, &m.KeyPoints); err != nil {
		return nil, fmt.Errorf("store: parse meeting key_points: %w", err)
	}
	if err := unmarshalJSON(decisions.String, &m.Decisions); err != nil {
		return nil, fmt.Errorf("store: parse meeting decisions: %w", err)
	}
	if err := unmarshalJSON(unresolvedIssues.String, &m.UnresolvedIssues); err != nil {
		return nil, fmt.Errorf("store: parse meeting unresolved_issues: %w", err)
	}
	if err := unmarshalJSON(completionCheck.String, &m.CompletionCheck); err != nil {
		return nil, fmt.Errorf("store: parse meeting completion_check: %w", err)
	}
	return &m, nil
}

// ListMeetingsByEnvironment 按创建时间倒序列出环境内的会议。
func (s *Store) ListMeetingsByEnvironment(ctx context.Context, envID string) ([]Meeting, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+meetingColumns+` FROM meetings WHERE environment_id = ? ORDER BY created_at DESC, id DESC`,
		envID,
	)
	if err != nil {
		return nil, fmt.Errorf("store: list meetings: %w", err)
	}
	defer rows.Close()

	meetings := make([]Meeting, 0)
	for rows.Next() {
		m, err := scanMeeting(rows)
		if err != nil {
			return nil, fmt.Errorf("store: scan meeting: %w", err)
		}
		meetings = append(meetings, *m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: iterate meetings: %w", err)
	}
	return meetings, nil
}

// GetMeetingDetail 返回会议详情：参与人（按 speak_order）、阶段（按 order_index）、
// 消息（按 created_at,rowid 与）待办（按 created_at）。
func (s *Store) GetMeetingDetail(ctx context.Context, id string) (*MeetingDetail, error) {
	m, err := s.GetMeeting(ctx, id)
	if err != nil {
		return nil, err
	}
	participants, err := s.ListMeetingParticipants(ctx, id)
	if err != nil {
		return nil, err
	}
	phases, err := s.ListMeetingPhases(ctx, id)
	if err != nil {
		return nil, err
	}
	messages, err := s.ListMessages(ctx, id)
	if err != nil {
		return nil, err
	}
	actionItems, err := s.ListActionItemsByMeeting(ctx, id)
	if err != nil {
		return nil, err
	}
	tools, err := s.ListMeetingTools(ctx, id)
	if err != nil {
		return nil, err
	}
	return &MeetingDetail{
		Meeting:      *m,
		Participants: participants,
		Tools:        tools,
		Phases:       phases,
		Messages:     messages,
		ActionItems:  actionItems,
	}, nil
}

// ListMeetingTools 列出会议工具快照（按 order_index 升序）。
func (s *Store) ListMeetingTools(ctx context.Context, meetingID string) ([]MeetingTool, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+meetingToolColumns+` FROM meeting_tools WHERE meeting_id = ? ORDER BY order_index ASC, id ASC`,
		meetingID,
	)
	if err != nil {
		return nil, fmt.Errorf("store: list meeting tools: %w", err)
	}
	defer rows.Close()

	tools := make([]MeetingTool, 0)
	for rows.Next() {
		var t MeetingTool
		var agentID, toolConfig sql.NullString
		var createdAt string
		if err := rows.Scan(&t.ID, &t.MeetingID, &agentID, &t.Name, &t.Role, &t.Responsibilities,
			&t.SystemPrompt, &t.ToolType, &toolConfig, &t.Model, &t.Temperature, &t.OrderIndex, &createdAt); err != nil {
			return nil, fmt.Errorf("store: scan meeting tool: %w", err)
		}
		t.AgentID = stringFromNull(agentID)
		t.ToolType = strings.TrimSpace(t.ToolType)
		if t.ToolType == "" {
			t.ToolType = defaultAgentToolType
		}
		cfg := strings.TrimSpace(toolConfig.String)
		if cfg == "" || cfg == "null" {
			cfg = defaultAgentToolConfig
		}
		t.ToolConfig = json.RawMessage(cfg)
		ts, err := parseTime(createdAt)
		if err != nil {
			return nil, fmt.Errorf("store: parse meeting tool created_at: %w", err)
		}
		t.CreatedAt = ts
		tools = append(tools, t)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: iterate meeting tools: %w", err)
	}
	return tools, nil
}

// ListMeetingParticipants 列出会议参与人快照（按 speak_order 升序）。
func (s *Store) ListMeetingParticipants(ctx context.Context, meetingID string) ([]MeetingParticipant, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+participantColumns+` FROM meeting_participants WHERE meeting_id = ? ORDER BY speak_order ASC, id ASC`,
		meetingID,
	)
	if err != nil {
		return nil, fmt.Errorf("store: list meeting participants: %w", err)
	}
	defer rows.Close()

	participants := make([]MeetingParticipant, 0)
	for rows.Next() {
		var p MeetingParticipant
		var agentID sql.NullString
		if err := rows.Scan(&p.ID, &p.MeetingID, &agentID, &p.Name, &p.Role, &p.Responsibilities,
			&p.SystemPrompt, &p.SpeakOrder, &p.RoleSource); err != nil {
			return nil, fmt.Errorf("store: scan meeting participant: %w", err)
		}
		p.AgentID = stringFromNull(agentID)
		participants = append(participants, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: iterate meeting participants: %w", err)
	}
	return participants, nil
}

// ListMeetingPhases 列出会议阶段（按 order_index 升序）。
func (s *Store) ListMeetingPhases(ctx context.Context, meetingID string) ([]MeetingPhase, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+phaseColumns+` FROM meeting_phases WHERE meeting_id = ? ORDER BY order_index ASC, id ASC`,
		meetingID,
	)
	if err != nil {
		return nil, fmt.Errorf("store: list meeting phases: %w", err)
	}
	defer rows.Close()

	phases := make([]MeetingPhase, 0)
	for rows.Next() {
		ph, err := scanPhase(rows)
		if err != nil {
			return nil, fmt.Errorf("store: scan meeting phase: %w", err)
		}
		phases = append(phases, *ph)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: iterate meeting phases: %w", err)
	}
	return phases, nil
}

func scanPhase(sc scanner) (*MeetingPhase, error) {
	var ph MeetingPhase
	var artifact, startedAt, endedAt sql.NullString
	if err := sc.Scan(&ph.ID, &ph.MeetingID, &ph.PhaseKey, &ph.PhaseName, &ph.OrderIndex, &ph.Goal,
		&ph.Instructions, &ph.Status, &artifact, &startedAt, &endedAt); err != nil {
		return nil, err
	}
	if artifact.Valid && artifact.String != "" {
		var a PhaseArtifact
		if err := unmarshalJSON(artifact.String, &a); err != nil {
			return nil, fmt.Errorf("store: parse phase artifact: %w", err)
		}
		ph.Artifact = &a
	}
	var err error
	if ph.StartedAt, err = parseNullTime(startedAt); err != nil {
		return nil, fmt.Errorf("store: parse phase started_at: %w", err)
	}
	if ph.EndedAt, err = parseNullTime(endedAt); err != nil {
		return nil, fmt.Errorf("store: parse phase ended_at: %w", err)
	}
	return &ph, nil
}

// UpdateMeeting 更新会议的配置、状态、总结与时间字段（不修改 id/environment_id/created_at）。
func (s *Store) UpdateMeeting(ctx context.Context, m *Meeting) error {
	keyPoints, err := marshalJSON(m.KeyPoints)
	if err != nil {
		return err
	}
	decisions, err := marshalJSON(m.Decisions)
	if err != nil {
		return err
	}
	unresolvedIssues, err := marshalJSON(m.UnresolvedIssues)
	if err != nil {
		return err
	}
	completionCheck, err := marshalJSON(m.CompletionCheck)
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx,
		`UPDATE meetings SET topic = ?, agenda = ?, protocol = ?, protocol_reason = ?, protocol_source = ?,
			role_mode = ?, auto_role_count = ?, phase_rounds = ?, host_agent_id = ?, status = ?, current_phase_key = ?,
			summary = ?, key_points = ?, decisions = ?, unresolved_issues = ?, completion_check = ?,
			started_at = ?, ended_at = ?
		 WHERE id = ?`,
		m.Topic, m.Agenda, m.Protocol, m.ProtocolReason, m.ProtocolSource,
		m.RoleMode, m.AutoRoleCount, m.PhaseRounds, nullString(m.HostAgentID), m.Status, m.CurrentPhaseKey,
		m.Summary, keyPoints, decisions, unresolvedIssues, completionCheck,
		formatNullTime(m.StartedAt), formatNullTime(m.EndedAt),
		m.ID,
	)
	if err != nil {
		return fmt.Errorf("store: update meeting: %w", err)
	}
	if err := ensureAffected(res); err != nil {
		return err
	}
	return nil
}

// UpdateMeetingStatus 更新会议状态与当前阶段。
func (s *Store) UpdateMeetingStatus(ctx context.Context, id, status, currentPhaseKey string) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE meetings SET status = ?, current_phase_key = ? WHERE id = ?`,
		status, currentPhaseKey, id,
	)
	if err != nil {
		return fmt.Errorf("store: update meeting status: %w", err)
	}
	if err := ensureAffected(res); err != nil {
		return err
	}
	return nil
}

// UpdateMeetingSummary 更新会议总结、要点、决议、未决问题与完成检查。
func (s *Store) UpdateMeetingSummary(ctx context.Context, id, summary string, keyPoints, decisions []string, unresolvedIssues []UnresolvedIssue, completionCheck []CompletionCheckItem) error {
	kp, err := marshalJSON(keyPoints)
	if err != nil {
		return err
	}
	dc, err := marshalJSON(decisions)
	if err != nil {
		return err
	}
	ui, err := marshalJSON(unresolvedIssues)
	if err != nil {
		return err
	}
	cc, err := marshalJSON(completionCheck)
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx,
		`UPDATE meetings SET summary = ?, key_points = ?, decisions = ?, unresolved_issues = ?, completion_check = ? WHERE id = ?`,
		summary, kp, dc, ui, cc, id,
	)
	if err != nil {
		return fmt.Errorf("store: update meeting summary: %w", err)
	}
	if err := ensureAffected(res); err != nil {
		return err
	}
	return nil
}

// UpdateMeetingPhase 按 id 或 meeting_id+phase_key 更新阶段状态、产物与时间。
func (s *Store) UpdateMeetingPhase(ctx context.Context, phase *MeetingPhase) error {
	var artifact any
	if phase.Artifact != nil {
		b, err := marshalJSON(phase.Artifact)
		if err != nil {
			return err
		}
		artifact = b
	}

	var res sql.Result
	var err error
	if phase.ID != "" {
		res, err = s.db.ExecContext(ctx,
			`UPDATE meeting_phases SET status = ?, artifact = ?, started_at = ?, ended_at = ? WHERE id = ?`,
			phase.Status, artifact, formatNullTime(phase.StartedAt), formatNullTime(phase.EndedAt), phase.ID,
		)
	} else {
		res, err = s.db.ExecContext(ctx,
			`UPDATE meeting_phases SET status = ?, artifact = ?, started_at = ?, ended_at = ? WHERE meeting_id = ? AND phase_key = ?`,
			phase.Status, artifact, formatNullTime(phase.StartedAt), formatNullTime(phase.EndedAt), phase.MeetingID, phase.PhaseKey,
		)
	}
	if err != nil {
		return fmt.Errorf("store: update meeting phase: %w", err)
	}
	if err := ensureAffected(res); err != nil {
		return err
	}
	return nil
}

// SavePhaseArtifact 按 meeting_id+phase_key 保存阶段产物。
func (s *Store) SavePhaseArtifact(ctx context.Context, meetingID, phaseKey string, artifact PhaseArtifact) error {
	b, err := marshalJSON(artifact)
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx,
		`UPDATE meeting_phases SET artifact = ? WHERE meeting_id = ? AND phase_key = ?`,
		b, meetingID, phaseKey,
	)
	if err != nil {
		return fmt.Errorf("store: save phase artifact: %w", err)
	}
	if err := ensureAffected(res); err != nil {
		return err
	}
	return nil
}

// AddMessage 追加一条会议消息；ID 为空时自动生成，CreatedAt 为空时取当前 UTC 时间。
func (s *Store) AddMessage(ctx context.Context, msg *Message) error {
	if msg.ID == "" {
		msg.ID = uuid.NewString()
	}
	if msg.CreatedAt.IsZero() {
		msg.CreatedAt = nowUTC()
	} else {
		msg.CreatedAt = msg.CreatedAt.UTC()
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO messages (id, meeting_id, phase_key, phase_index, round, sender_type, sender_agent_id, sender_name, role, content, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		msg.ID, msg.MeetingID, msg.PhaseKey, msg.PhaseIndex, msg.Round, msg.SenderType,
		nullString(msg.SenderAgentID), msg.SenderName, msg.Role, msg.Content, formatTime(msg.CreatedAt),
	)
	if err != nil {
		return fmt.Errorf("store: add message: %w", err)
	}
	return nil
}

// ListMessages 按 created_at,rowid 顺序列出会议消息。
func (s *Store) ListMessages(ctx context.Context, meetingID string) ([]Message, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+messageColumns+` FROM messages WHERE meeting_id = ? ORDER BY created_at ASC, rowid ASC`,
		meetingID,
	)
	if err != nil {
		return nil, fmt.Errorf("store: list messages: %w", err)
	}
	defer rows.Close()

	messages := make([]Message, 0)
	for rows.Next() {
		var msg Message
		var senderAgentID sql.NullString
		var createdAt string
		if err := rows.Scan(&msg.ID, &msg.MeetingID, &msg.PhaseKey, &msg.PhaseIndex, &msg.Round,
			&msg.SenderType, &senderAgentID, &msg.SenderName, &msg.Role, &msg.Content, &createdAt); err != nil {
			return nil, fmt.Errorf("store: scan message: %w", err)
		}
		msg.SenderAgentID = stringFromNull(senderAgentID)
		t, err := parseTime(createdAt)
		if err != nil {
			return nil, fmt.Errorf("store: parse message created_at: %w", err)
		}
		msg.CreatedAt = t
		messages = append(messages, msg)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: iterate messages: %w", err)
	}
	return messages, nil
}

// DeleteMeeting 删除会议（级联删除参与人、阶段、消息与待办）；不存在时返回 sql.ErrNoRows。
func (s *Store) DeleteMeeting(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM meetings WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("store: delete meeting: %w", err)
	}
	if err := ensureAffected(res); err != nil {
		return err
	}
	return nil
}

// CreateActionItems 在单个事务内批量创建待办；自动补全 ID/时间，空 status 默认 PENDING_CONFIRM。
func (s *Store) CreateActionItems(ctx context.Context, items []ActionItem) error {
	if len(items) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin create action items tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	now := nowUTC()
	for i := range items {
		it := &items[i]
		if it.ID == "" {
			it.ID = uuid.NewString()
		}
		if it.Status == "" {
			it.Status = ActionItemStatusPendingConfirm
		}
		if it.CreatedAt.IsZero() {
			it.CreatedAt = now
		} else {
			it.CreatedAt = it.CreatedAt.UTC()
		}
		if it.UpdatedAt.IsZero() {
			it.UpdatedAt = now
		} else {
			it.UpdatedAt = it.UpdatedAt.UTC()
		}
		if err := insertActionItem(ctx, tx, it); err != nil {
			return fmt.Errorf("store: create action item: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit create action items: %w", err)
	}
	return nil
}

func insertActionItem(ctx context.Context, ex execer, it *ActionItem) error {
	_, err := ex.ExecContext(ctx,
		`INSERT INTO action_items (id, meeting_id, title, description, assignee_agent_id, priority, status, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		it.ID, it.MeetingID, it.Title, it.Description, nullString(it.AssigneeAgentID), it.Priority, it.Status,
		formatTime(it.CreatedAt), formatTime(it.UpdatedAt),
	)
	return err
}

// ListActionItemsByMeeting 按 created_at 顺序列出会议待办。
func (s *Store) ListActionItemsByMeeting(ctx context.Context, meetingID string) ([]ActionItem, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+actionItemColumns+` FROM action_items WHERE meeting_id = ? ORDER BY created_at ASC, rowid ASC`,
		meetingID,
	)
	if err != nil {
		return nil, fmt.Errorf("store: list action items by meeting: %w", err)
	}
	return scanActionItems(rows)
}

// ListActionItemsByStatus 按状态列出待办；status 为空表示全部。
func (s *Store) ListActionItemsByStatus(ctx context.Context, status string) ([]ActionItem, error) {
	var rows *sql.Rows
	var err error
	if status == "" {
		rows, err = s.db.QueryContext(ctx, `SELECT `+actionItemColumns+` FROM action_items ORDER BY created_at ASC, rowid ASC`)
	} else {
		rows, err = s.db.QueryContext(ctx,
			`SELECT `+actionItemColumns+` FROM action_items WHERE status = ? ORDER BY created_at ASC, rowid ASC`, status)
	}
	if err != nil {
		return nil, fmt.Errorf("store: list action items by status: %w", err)
	}
	return scanActionItems(rows)
}

func scanActionItems(rows *sql.Rows) ([]ActionItem, error) {
	defer rows.Close()
	items := make([]ActionItem, 0)
	for rows.Next() {
		var it ActionItem
		var assignee sql.NullString
		var createdAt, updatedAt string
		if err := rows.Scan(&it.ID, &it.MeetingID, &it.Title, &it.Description, &assignee,
			&it.Priority, &it.Status, &createdAt, &updatedAt); err != nil {
			return nil, fmt.Errorf("store: scan action item: %w", err)
		}
		it.AssigneeAgentID = stringFromNull(assignee)
		t, err := parseTime(createdAt)
		if err != nil {
			return nil, fmt.Errorf("store: parse action item created_at: %w", err)
		}
		it.CreatedAt = t
		t, err = parseTime(updatedAt)
		if err != nil {
			return nil, fmt.Errorf("store: parse action item updated_at: %w", err)
		}
		it.UpdatedAt = t
		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: iterate action items: %w", err)
	}
	return items, nil
}

// UpdateActionItem 更新待办字段；不存在时返回 sql.ErrNoRows。
func (s *Store) UpdateActionItem(ctx context.Context, item *ActionItem) error {
	item.UpdatedAt = nowUTC()
	res, err := s.db.ExecContext(ctx,
		`UPDATE action_items SET title = ?, description = ?, assignee_agent_id = ?, priority = ?, status = ?, updated_at = ? WHERE id = ?`,
		item.Title, item.Description, nullString(item.AssigneeAgentID), item.Priority, item.Status,
		formatTime(item.UpdatedAt), item.ID,
	)
	if err != nil {
		return fmt.Errorf("store: update action item: %w", err)
	}
	if err := ensureAffected(res); err != nil {
		return err
	}
	return nil
}

// DeleteActionItem 删除待办；不存在时返回 sql.ErrNoRows。
func (s *Store) DeleteActionItem(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM action_items WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("store: delete action item: %w", err)
	}
	if err := ensureAffected(res); err != nil {
		return err
	}
	return nil
}
