package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
)

func newTestStore(t *testing.T) *Store {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test.db")
	st, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.Migrate(context.Background()); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	return st
}

func mustCreateAgent(t *testing.T, st *Store, name, role string) *Agent {
	t.Helper()
	a := &Agent{
		Name:             name,
		Role:             role,
		Responsibilities: name + "的职责",
		SystemPrompt:     name + "的系统提示词",
		Model:            "gpt-4o-mini",
		Temperature:      0.6,
	}
	if err := st.CreateAgent(context.Background(), a); err != nil {
		t.Fatalf("CreateAgent(%s): %v", name, err)
	}
	return a
}

func mustCreateEnv(t *testing.T, st *Store, name string) *Environment {
	t.Helper()
	e := &Environment{Name: name, Description: name + "的描述"}
	if err := st.CreateEnvironment(context.Background(), e); err != nil {
		t.Fatalf("CreateEnvironment(%s): %v", name, err)
	}
	return e
}

func queryCount(t *testing.T, st *Store, query string, args ...any) int {
	t.Helper()
	var n int
	if err := st.db.QueryRowContext(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatalf("query count %q: %v", query, err)
	}
	return n
}

func TestOpenCreatesParentDirAndEnablesForeignKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "dir", "app.db")
	st, err := Open(path)
	if err != nil {
		t.Fatalf("Open nested path: %v", err)
	}
	defer st.Close()

	var fk int
	if err := st.db.QueryRow(`PRAGMA foreign_keys`).Scan(&fk); err != nil {
		t.Fatalf("PRAGMA foreign_keys: %v", err)
	}
	if fk != 1 {
		t.Fatalf("foreign_keys = %d, want 1", fk)
	}
	var timeout int
	if err := st.db.QueryRow(`PRAGMA busy_timeout`).Scan(&timeout); err != nil {
		t.Fatalf("PRAGMA busy_timeout: %v", err)
	}
	if timeout != 5000 {
		t.Fatalf("busy_timeout = %d, want 5000", timeout)
	}
}

func TestMigrateCreatesNineTablesAndIsIdempotent(t *testing.T) {
	st := newTestStore(t)
	if err := st.Migrate(context.Background()); err != nil {
		t.Fatalf("second Migrate: %v", err)
	}

	rows, err := st.db.Query(`SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'`)
	if err != nil {
		t.Fatalf("query sqlite_master: %v", err)
	}
	defer rows.Close()

	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan table name: %v", err)
		}
		tables = append(tables, name)
	}
	sort.Strings(tables)

	want := []string{
		"action_items",
		"agents",
		"environment_members",
		"environments",
		"meeting_participants",
		"meeting_phases",
		"meeting_tools",
		"meetings",
		"messages",
	}
	if !reflect.DeepEqual(tables, want) {
		t.Fatalf("tables = %v, want %v", tables, want)
	}

	cols := tableColumns(t, st, "agents")
	for _, wantCol := range []string{"tool_type", "tool_config"} {
		if !cols[wantCol] {
			t.Errorf("agents table missing column %q: %v", wantCol, cols)
		}
	}
}

func tableColumns(t *testing.T, st *Store, table string) map[string]bool {
	t.Helper()
	rows, err := st.db.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		t.Fatalf("PRAGMA table_info(%s): %v", table, err)
	}
	defer rows.Close()
	cols := map[string]bool{}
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
			t.Fatalf("scan table_info(%s): %v", table, err)
		}
		cols[name] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate table_info(%s): %v", table, err)
	}
	return cols
}

func TestMigrateAddsToolColumnsToLegacyAgentsTable(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy.db")

	rawDB, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open legacy db: %v", err)
	}
	if _, err := rawDB.Exec(`CREATE TABLE agents (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL,
		role TEXT NOT NULL,
		responsibilities TEXT NOT NULL DEFAULT '',
		system_prompt TEXT NOT NULL DEFAULT '',
		model TEXT NOT NULL DEFAULT '',
		temperature REAL NOT NULL DEFAULT 0,
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL
	)`); err != nil {
		t.Fatalf("create legacy agents table: %v", err)
	}
	created := "2026-03-01T08:00:00Z"
	if _, err := rawDB.Exec(
		`INSERT INTO agents (id, name, role, responsibilities, system_prompt, model, temperature, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"legacy-1", "旧版 Agent", "产品经理", "梳理需求", "你是旧版产品经理", "gpt-4o-mini", 0.6, created, created,
	); err != nil {
		t.Fatalf("insert legacy agent: %v", err)
	}
	if err := rawDB.Close(); err != nil {
		t.Fatalf("close legacy db: %v", err)
	}

	st, err := Open(path)
	if err != nil {
		t.Fatalf("Open legacy db: %v", err)
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("Migrate legacy db: %v", err)
	}
	// 幂等：重复迁移不报错。
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("second Migrate legacy db: %v", err)
	}

	cols := tableColumns(t, st, "agents")
	for _, wantCol := range []string{"tool_type", "tool_config"} {
		if !cols[wantCol] {
			t.Fatalf("agents table missing column %q after migrate: %v", wantCol, cols)
		}
	}

	var rawType, rawConfig string
	if err := st.db.QueryRow(`SELECT tool_type, tool_config FROM agents WHERE id = ?`, "legacy-1").Scan(&rawType, &rawConfig); err != nil {
		t.Fatalf("query legacy row defaults: %v", err)
	}
	if rawType != "llm" || rawConfig != "{}" {
		t.Fatalf("legacy row defaults = (%q, %q), want (llm, {})", rawType, rawConfig)
	}

	a, err := st.GetAgent(ctx, "legacy-1")
	if err != nil {
		t.Fatalf("GetAgent legacy: %v", err)
	}
	if a.Name != "旧版 Agent" || a.Role != "产品经理" || a.Temperature != 0.6 {
		t.Fatalf("legacy row fields corrupted: %+v", a)
	}
	if a.ToolType != "llm" || string(a.ToolConfig) != "{}" {
		t.Fatalf("legacy agent tool fields = (%q, %s), want (llm, {})", a.ToolType, a.ToolConfig)
	}

	// 迁移后为 9 张业务表，旧库自动补建 meeting_tools。
	rows, err := st.db.Query(`SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'`)
	if err != nil {
		t.Fatalf("query tables: %v", err)
	}
	defer rows.Close()
	count := 0
	hasMeetingTools := false
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan table: %v", err)
		}
		count++
		if name == "meeting_tools" {
			hasMeetingTools = true
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate tables: %v", err)
	}
	if count != 9 {
		t.Fatalf("table count = %d, want 9", count)
	}
	if !hasMeetingTools {
		t.Fatal("legacy migrate did not create meeting_tools table")
	}
}

func TestAgentCRUD(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)

	a := &Agent{
		Name:             "产品经理",
		Role:             "产品经理",
		Responsibilities: "需求梳理",
		SystemPrompt:     "你是产品经理",
		Model:            "gpt-4o-mini",
		Temperature:      0.7,
	}
	if err := st.CreateAgent(ctx, a); err != nil {
		t.Fatalf("CreateAgent: %v", err)
	}
	if a.ID == "" {
		t.Fatal("CreateAgent did not assign ID")
	}
	if a.CreatedAt.IsZero() || a.UpdatedAt.IsZero() {
		t.Fatal("CreateAgent did not set timestamps")
	}

	// 时间以 UTC RFC3339 文本存储。
	var rawCreated string
	if err := st.db.QueryRow(`SELECT created_at FROM agents WHERE id = ?`, a.ID).Scan(&rawCreated); err != nil {
		t.Fatalf("select created_at: %v", err)
	}
	if _, err := time.Parse(time.RFC3339, rawCreated); err != nil {
		t.Fatalf("created_at %q not RFC3339: %v", rawCreated, err)
	}
	if !strings.HasSuffix(rawCreated, "Z") {
		t.Fatalf("created_at %q is not UTC", rawCreated)
	}

	got, err := st.GetAgent(ctx, a.ID)
	if err != nil {
		t.Fatalf("GetAgent: %v", err)
	}
	if got.Name != a.Name || got.Role != a.Role || got.Responsibilities != a.Responsibilities ||
		got.SystemPrompt != a.SystemPrompt || got.Model != a.Model || got.Temperature != a.Temperature {
		t.Fatalf("GetAgent mismatch: got %+v want %+v", got, a)
	}
	if got.ToolType != "llm" || string(got.ToolConfig) != "{}" {
		t.Fatalf("default tool fields = (%q, %s), want (llm, {})", got.ToolType, got.ToolConfig)
	}
	if !got.CreatedAt.Equal(a.CreatedAt) || !got.CreatedAt.Equal(got.UpdatedAt) {
		t.Fatalf("timestamps mismatch: %v / %v / %v", got.CreatedAt, got.UpdatedAt, a.CreatedAt)
	}

	list, err := st.ListAgents(ctx)
	if err != nil {
		t.Fatalf("ListAgents: %v", err)
	}
	if len(list) != 1 || list[0].ID != a.ID {
		t.Fatalf("ListAgents = %+v", list)
	}
	if list[0].ToolType != "llm" || string(list[0].ToolConfig) != "{}" {
		t.Fatalf("ListAgents tool fields = (%q, %s), want (llm, {})", list[0].ToolType, list[0].ToolConfig)
	}

	got.Name = "高级产品经理"
	got.Role = "产品负责人"
	got.Temperature = 0.3
	got.ToolType = "cli"
	got.ToolConfig = json.RawMessage(`{"command":"codex","args":["exec","--skip-git-repo-check"],"promptMode":"stdin","timeoutSeconds":120}`)
	if err := st.UpdateAgent(ctx, got); err != nil {
		t.Fatalf("UpdateAgent: %v", err)
	}
	updated, err := st.GetAgent(ctx, a.ID)
	if err != nil {
		t.Fatalf("GetAgent after update: %v", err)
	}
	if updated.Name != "高级产品经理" || updated.Role != "产品负责人" || updated.Temperature != 0.3 {
		t.Fatalf("updated agent mismatch: %+v", updated)
	}
	if updated.ToolType != "cli" {
		t.Fatalf("updated ToolType = %q, want cli", updated.ToolType)
	}
	var cfg map[string]any
	if err := json.Unmarshal(updated.ToolConfig, &cfg); err != nil {
		t.Fatalf("decode updated ToolConfig: %v (%s)", err, updated.ToolConfig)
	}
	if cfg["command"] != "codex" || cfg["promptMode"] != "stdin" {
		t.Fatalf("updated ToolConfig = %s", updated.ToolConfig)
	}
	if !updated.CreatedAt.Equal(a.CreatedAt) {
		t.Fatalf("CreatedAt changed after update: %v vs %v", updated.CreatedAt, a.CreatedAt)
	}

	// 空 toolType/toolConfig 归一化为默认值。
	updated.ToolType = "  "
	updated.ToolConfig = nil
	if err := st.UpdateAgent(ctx, updated); err != nil {
		t.Fatalf("UpdateAgent reset tool: %v", err)
	}
	reset, err := st.GetAgent(ctx, a.ID)
	if err != nil {
		t.Fatalf("GetAgent after tool reset: %v", err)
	}
	if reset.ToolType != "llm" || string(reset.ToolConfig) != "{}" {
		t.Fatalf("reset tool fields = (%q, %s), want (llm, {})", reset.ToolType, reset.ToolConfig)
	}

	if err := st.DeleteAgent(ctx, a.ID); err != nil {
		t.Fatalf("DeleteAgent: %v", err)
	}
	if _, err := st.GetAgent(ctx, a.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("GetAgent after delete err = %v, want sql.ErrNoRows", err)
	}
	if err := st.DeleteAgent(ctx, a.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("DeleteAgent nonexistent err = %v, want sql.ErrNoRows", err)
	}

	missing := &Agent{ID: "missing"}
	if err := st.UpdateAgent(ctx, missing); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("UpdateAgent nonexistent err = %v, want sql.ErrNoRows", err)
	}
}

func TestEnvironmentAndMemberCRUD(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)

	pm := mustCreateAgent(t, st, "产品经理", "产品经理")
	dev := mustCreateAgent(t, st, "研发负责人", "研发负责人")
	env := mustCreateEnv(t, st, "产品周会")
	if env.ID == "" {
		t.Fatal("CreateEnvironment did not assign ID")
	}

	// roleInEnv 为空时默认取 Agent.Role。
	if err := st.AddEnvironmentMember(ctx, &EnvironmentMember{EnvironmentID: env.ID, AgentID: pm.ID}); err != nil {
		t.Fatalf("AddEnvironmentMember pm: %v", err)
	}
	if err := st.AddEnvironmentMember(ctx, &EnvironmentMember{EnvironmentID: env.ID, AgentID: dev.ID, RoleInEnv: "后端负责人"}); err != nil {
		t.Fatalf("AddEnvironmentMember dev: %v", err)
	}
	members, err := st.ListEnvironmentMembers(ctx, env.ID)
	if err != nil {
		t.Fatalf("ListEnvironmentMembers: %v", err)
	}
	if len(members) != 2 {
		t.Fatalf("members count = %d, want 2", len(members))
	}
	found := map[string]EnvironmentMember{}
	for _, m := range members {
		found[m.AgentID] = m
	}
	if found[pm.ID].RoleInEnv != "产品经理" {
		t.Fatalf("pm roleInEnv = %q, want 产品经理", found[pm.ID].RoleInEnv)
	}
	if found[dev.ID].RoleInEnv != "后端负责人" {
		t.Fatalf("dev roleInEnv = %q, want 后端负责人", found[dev.ID].RoleInEnv)
	}
	if found[pm.ID].Agent == nil || found[pm.ID].Agent.Name != "产品经理" {
		t.Fatalf("member agent not populated: %+v", found[pm.ID])
	}
	if found[pm.ID].JoinedAt.IsZero() {
		t.Fatal("joinedAt not set")
	}

	// 重复添加同一 Agent 时 upsert 更新 role_in_env，不产生重复成员。
	if err := st.AddEnvironmentMember(ctx, &EnvironmentMember{EnvironmentID: env.ID, AgentID: pm.ID, RoleInEnv: "主持人"}); err != nil {
		t.Fatalf("upsert member: %v", err)
	}
	members, err = st.ListEnvironmentMembers(ctx, env.ID)
	if err != nil {
		t.Fatalf("ListEnvironmentMembers after upsert: %v", err)
	}
	if len(members) != 2 {
		t.Fatalf("members count after upsert = %d, want 2", len(members))
	}
	for _, m := range members {
		if m.AgentID == pm.ID && m.RoleInEnv != "主持人" {
			t.Fatalf("pm roleInEnv after upsert = %q, want 主持人", m.RoleInEnv)
		}
	}

	if err := st.RemoveEnvironmentMember(ctx, env.ID, dev.ID); err != nil {
		t.Fatalf("RemoveEnvironmentMember: %v", err)
	}
	members, err = st.ListEnvironmentMembers(ctx, env.ID)
	if err != nil {
		t.Fatalf("ListEnvironmentMembers after remove: %v", err)
	}
	if len(members) != 1 || members[0].AgentID != pm.ID {
		t.Fatalf("members after remove = %+v", members)
	}
	if err := st.RemoveEnvironmentMember(ctx, env.ID, dev.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("RemoveEnvironmentMember nonexistent err = %v, want sql.ErrNoRows", err)
	}

	env.Name = "产品周会（新）"
	env.Description = "更新后的描述"
	if err := st.UpdateEnvironment(ctx, env); err != nil {
		t.Fatalf("UpdateEnvironment: %v", err)
	}
	gotEnv, err := st.GetEnvironment(ctx, env.ID)
	if err != nil {
		t.Fatalf("GetEnvironment: %v", err)
	}
	if gotEnv.Name != "产品周会（新）" || gotEnv.Description != "更新后的描述" {
		t.Fatalf("updated env mismatch: %+v", gotEnv)
	}
	envs, err := st.ListEnvironments(ctx)
	if err != nil {
		t.Fatalf("ListEnvironments: %v", err)
	}
	if len(envs) != 1 || envs[0].ID != env.ID {
		t.Fatalf("ListEnvironments = %+v", envs)
	}

	if err := st.DeleteEnvironment(ctx, env.ID); err != nil {
		t.Fatalf("DeleteEnvironment: %v", err)
	}
	if _, err := st.GetEnvironment(ctx, env.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("GetEnvironment after delete err = %v, want sql.ErrNoRows", err)
	}
	if err := st.DeleteEnvironment(ctx, env.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("DeleteEnvironment nonexistent err = %v, want sql.ErrNoRows", err)
	}
}

type meetingFixture struct {
	env      *Environment
	host     *Agent
	pm       *Agent
	dev      *Agent
	meeting  *Meeting
	parts    []MeetingParticipant
	phases   []MeetingPhase
	fixedNow time.Time
}

func newMeetingFixture(t *testing.T, st *Store) *meetingFixture {
	t.Helper()
	ctx := context.Background()
	env := mustCreateEnv(t, st, "产品周会")
	host := mustCreateAgent(t, st, "项目经理", "主持人/项目经理")
	pm := mustCreateAgent(t, st, "产品经理", "产品经理")
	dev := mustCreateAgent(t, st, "研发负责人", "研发负责人")

	now := time.Date(2026, 3, 1, 8, 0, 0, 0, time.UTC)
	m := &Meeting{
		EnvironmentID:    env.ID,
		Topic:            "Q1 版本上线计划",
		Agenda:           "确定范围、排期与风险",
		Protocol:         ProtocolPlanning,
		ProtocolReason:   "议题涉及计划与排期",
		ProtocolSource:   ProtocolSourceAuto,
		RoleMode:         RoleModeManual,
		AutoRoleCount:    0,
		PhaseRounds:      2,
		HostAgentID:      host.ID,
		Status:           MeetingStatusDraft,
		CurrentPhaseKey:  "",
		Summary:          "",
		KeyPoints:        []string{"要点一", "要点二"},
		Decisions:        []string{"决议一"},
		UnresolvedIssues: []UnresolvedIssue{{ID: "u1", Text: "上线时间待确认", PhaseKey: "frame", Status: UnresolvedIssueStatusOpen}},
		CompletionCheck:  []CompletionCheckItem{{Item: "目标与范围明确", Passed: true, Note: "已确认"}},
		CreatedAt:        now,
	}

	// 故意乱序传入，验证按 speak_order 读出的顺序。
	parts := []MeetingParticipant{
		{AgentID: dev.ID, Name: dev.Name, Role: dev.Role, Responsibilities: dev.Responsibilities, SystemPrompt: dev.SystemPrompt, SpeakOrder: 2, RoleSource: RoleSourceAgent},
		{AgentID: host.ID, Name: host.Name, Role: host.Role, Responsibilities: host.Responsibilities, SystemPrompt: host.SystemPrompt, SpeakOrder: 0, RoleSource: RoleSourceAgent},
		{AgentID: pm.ID, Name: pm.Name, Role: pm.Role, Responsibilities: pm.Responsibilities, SystemPrompt: pm.SystemPrompt, SpeakOrder: 1, RoleSource: RoleSourceAgent},
		{AgentID: "", Name: "记录员", Role: "记录员", Responsibilities: "记录会议", SystemPrompt: "你是记录员", SpeakOrder: 3, RoleSource: RoleSourceGenerated},
	}
	phaseKeys := []struct{ key, name string }{
		{"frame", "目标与约束"},
		{"propose", "方案与分工"},
		{"challenge", "风险与依赖"},
		{"converge", "计划收敛"},
	}
	phases := make([]MeetingPhase, 0, len(phaseKeys))
	for i, pk := range phaseKeys {
		phases = append(phases, MeetingPhase{
			PhaseKey:     pk.key,
			PhaseName:    pk.name,
			OrderIndex:   i,
			Goal:         pk.name + "目标",
			Instructions: pk.name + "指令",
			Status:       PhaseStatusPending,
		})
	}

	if err := st.CreateMeeting(ctx, m, parts, phases, nil); err != nil {
		t.Fatalf("CreateMeeting: %v", err)
	}
	return &meetingFixture{env: env, host: host, pm: pm, dev: dev, meeting: m, parts: parts, phases: phases, fixedNow: now}
}

func TestCreateMeetingTransactionAndDetail(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	f := newMeetingFixture(t, st)
	m := f.meeting

	if m.ID == "" {
		t.Fatal("CreateMeeting did not assign meeting ID")
	}
	for i, p := range f.parts {
		if p.ID == "" {
			t.Fatalf("participant %d ID not assigned", i)
		}
		if p.MeetingID != m.ID {
			t.Fatalf("participant %d MeetingID = %q, want %q", i, p.MeetingID, m.ID)
		}
	}
	for i, ph := range f.phases {
		if ph.ID == "" {
			t.Fatalf("phase %d ID not assigned", i)
		}
		if ph.MeetingID != m.ID {
			t.Fatalf("phase %d MeetingID = %q, want %q", i, ph.MeetingID, m.ID)
		}
	}

	detail, err := st.GetMeetingDetail(ctx, m.ID)
	if err != nil {
		t.Fatalf("GetMeetingDetail: %v", err)
	}
	if detail.ID != m.ID || detail.Topic != m.Topic || detail.EnvironmentID != f.env.ID {
		t.Fatalf("detail meeting mismatch: %+v", detail.Meeting)
	}
	if detail.HostAgentID != f.host.ID {
		t.Fatalf("HostAgentID = %q, want %q", detail.HostAgentID, f.host.ID)
	}
	if !detail.CreatedAt.Equal(f.fixedNow) {
		t.Fatalf("CreatedAt = %v, want %v", detail.CreatedAt, f.fixedNow)
	}
	if detail.StartedAt != nil || detail.EndedAt != nil {
		t.Fatalf("StartedAt/EndedAt should be nil, got %v/%v", detail.StartedAt, detail.EndedAt)
	}

	// JSON 字段往返一致。
	if !reflect.DeepEqual(detail.KeyPoints, m.KeyPoints) {
		t.Fatalf("KeyPoints = %#v, want %#v", detail.KeyPoints, m.KeyPoints)
	}
	if !reflect.DeepEqual(detail.Decisions, m.Decisions) {
		t.Fatalf("Decisions = %#v, want %#v", detail.Decisions, m.Decisions)
	}
	if !reflect.DeepEqual(detail.UnresolvedIssues, m.UnresolvedIssues) {
		t.Fatalf("UnresolvedIssues = %#v, want %#v", detail.UnresolvedIssues, m.UnresolvedIssues)
	}
	if !reflect.DeepEqual(detail.CompletionCheck, m.CompletionCheck) {
		t.Fatalf("CompletionCheck = %#v, want %#v", detail.CompletionCheck, m.CompletionCheck)
	}

	if len(detail.Participants) != 4 {
		t.Fatalf("participants count = %d, want 4", len(detail.Participants))
	}
	wantOrder := []string{"项目经理", "产品经理", "研发负责人", "记录员"}
	for i, p := range detail.Participants {
		if p.SpeakOrder != i {
			t.Fatalf("participant %d speakOrder = %d, want %d", i, p.SpeakOrder, i)
		}
		if p.Name != wantOrder[i] {
			t.Fatalf("participant %d name = %q, want %q", i, p.Name, wantOrder[i])
		}
	}
	if detail.Participants[3].AgentID != "" || detail.Participants[3].RoleSource != RoleSourceGenerated {
		t.Fatalf("generated participant mismatch: %+v", detail.Participants[3])
	}
	if detail.Participants[0].AgentID != f.host.ID || detail.Participants[0].RoleSource != RoleSourceAgent {
		t.Fatalf("agent participant mismatch: %+v", detail.Participants[0])
	}

	if len(detail.Phases) != 4 {
		t.Fatalf("phases count = %d, want 4", len(detail.Phases))
	}
	wantPhases := []string{"frame", "propose", "challenge", "converge"}
	for i, ph := range detail.Phases {
		if ph.PhaseKey != wantPhases[i] || ph.OrderIndex != i || ph.Status != PhaseStatusPending {
			t.Fatalf("phase %d mismatch: %+v", i, ph)
		}
		if ph.Artifact != nil || ph.StartedAt != nil || ph.EndedAt != nil {
			t.Fatalf("phase %d initial fields should be empty: %+v", i, ph)
		}
	}

	// phase_rounds 未填默认 1。
	m2 := &Meeting{EnvironmentID: f.env.ID, Topic: "默认轮数"}
	if err := st.CreateMeeting(ctx, m2, nil, nil, nil); err != nil {
		t.Fatalf("CreateMeeting default rounds: %v", err)
	}
	got2, err := st.GetMeeting(ctx, m2.ID)
	if err != nil {
		t.Fatalf("GetMeeting default rounds: %v", err)
	}
	if got2.PhaseRounds != 1 {
		t.Fatalf("PhaseRounds = %d, want 1", got2.PhaseRounds)
	}
	// 未提供 JSON 字段时保持 nil 往返。
	if got2.KeyPoints != nil || got2.Decisions != nil || got2.UnresolvedIssues != nil || got2.CompletionCheck != nil {
		t.Fatalf("nil JSON fields not preserved: %+v", got2)
	}
}

func TestCreateMeetingRollbackOnError(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	f := newMeetingFixture(t, st)

	bad := &Meeting{EnvironmentID: f.env.ID, Topic: "会失败的会议"}
	dupParticipants := []MeetingParticipant{
		{Name: "甲", SpeakOrder: 0, RoleSource: RoleSourceGenerated},
		{Name: "乙", SpeakOrder: 0, RoleSource: RoleSourceGenerated},
	}
	phases := []MeetingPhase{{PhaseKey: "frame", OrderIndex: 0, Status: PhaseStatusPending}}
	if err := st.CreateMeeting(ctx, bad, dupParticipants, phases, nil); err == nil {
		t.Fatal("CreateMeeting should fail on duplicate speak_order")
	}
	if queryCount(t, st, `SELECT COUNT(*) FROM meetings WHERE topic = ?`, "会失败的会议") != 0 {
		t.Fatal("failed CreateMeeting left meeting row behind")
	}
	if queryCount(t, st, `SELECT COUNT(*) FROM meeting_phases WHERE meeting_id = ?`, bad.ID) != 0 {
		t.Fatal("failed CreateMeeting left phase row behind")
	}
	if queryCount(t, st, `SELECT COUNT(*) FROM meeting_participants WHERE meeting_id = ?`, bad.ID) != 0 {
		t.Fatal("failed CreateMeeting left participant row behind")
	}
}

func TestMeetingUpdatesAndLists(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	f := newMeetingFixture(t, st)
	m := f.meeting

	// AddMessage 与消息顺序（按 created_at, rowid）。
	t1 := f.fixedNow.Add(time.Minute)
	t2 := f.fixedNow.Add(2 * time.Minute)
	msgs := []*Message{
		{MeetingID: m.ID, PhaseKey: "frame", PhaseIndex: 0, Round: 1, SenderType: SenderTypeSystem, SenderName: "系统", Content: "会议开始", CreatedAt: t2},
		{MeetingID: m.ID, PhaseKey: "frame", PhaseIndex: 0, Round: 1, SenderType: SenderTypeAgent, SenderAgentID: f.host.ID, SenderName: f.host.Name, Role: f.host.Role, Content: "大家好", CreatedAt: t1},
	}
	for _, msg := range msgs {
		if err := st.AddMessage(ctx, msg); err != nil {
			t.Fatalf("AddMessage: %v", err)
		}
		if msg.ID == "" {
			t.Fatal("AddMessage did not assign ID")
		}
	}
	messages, err := st.ListMessages(ctx, m.ID)
	if err != nil {
		t.Fatalf("ListMessages: %v", err)
	}
	if len(messages) != 2 {
		t.Fatalf("messages count = %d, want 2", len(messages))
	}
	if messages[0].Content != "大家好" || messages[1].Content != "会议开始" {
		t.Fatalf("messages order wrong: %+v", messages)
	}
	if messages[0].SenderAgentID != f.host.ID || messages[1].SenderAgentID != "" {
		t.Fatalf("message sender agent mismatch: %+v", messages)
	}
	if !messages[0].CreatedAt.Equal(t1) || !messages[1].CreatedAt.Equal(t2) {
		t.Fatalf("message createdAt mismatch: %v / %v", messages[0].CreatedAt, messages[1].CreatedAt)
	}

	// UpdateMeetingPhase（按 id）。
	started := f.fixedNow.Add(3 * time.Minute)
	ended := f.fixedNow.Add(4 * time.Minute)
	detail, err := st.GetMeetingDetail(ctx, m.ID)
	if err != nil {
		t.Fatalf("GetMeetingDetail: %v", err)
	}
	frame := detail.Phases[0]
	frame.Status = PhaseStatusRunning
	frame.StartedAt = &started
	artifact := &PhaseArtifact{
		Summary:          "阶段小结",
		KeyFindings:      []string{"发现一", "发现二"},
		Decisions:        []string{"阶段决议"},
		UnresolvedIssues: []string{"阶段未决"},
	}
	frame.Artifact = artifact
	if err := st.UpdateMeetingPhase(ctx, &frame); err != nil {
		t.Fatalf("UpdateMeetingPhase by id: %v", err)
	}

	// UpdateMeetingPhase（按 meeting_id+phase_key）。
	propose := &MeetingPhase{
		MeetingID: m.ID,
		PhaseKey:  "propose",
		Status:    PhaseStatusDone,
		StartedAt: &started,
		EndedAt:   &ended,
	}
	if err := st.UpdateMeetingPhase(ctx, propose); err != nil {
		t.Fatalf("UpdateMeetingPhase by key: %v", err)
	}

	// SavePhaseArtifact。
	saved := PhaseArtifact{
		Summary:          "方案阶段小结",
		KeyFindings:      []string{"方案A"},
		Decisions:        []string{"选择方案A"},
		UnresolvedIssues: []string{},
		Error:            "",
	}
	if err := st.SavePhaseArtifact(ctx, m.ID, "propose", saved); err != nil {
		t.Fatalf("SavePhaseArtifact: %v", err)
	}

	detail, err = st.GetMeetingDetail(ctx, m.ID)
	if err != nil {
		t.Fatalf("GetMeetingDetail after phase updates: %v", err)
	}
	gotFrame := detail.Phases[0]
	if gotFrame.Status != PhaseStatusRunning || gotFrame.StartedAt == nil || !gotFrame.StartedAt.Equal(started) {
		t.Fatalf("frame update mismatch: %+v", gotFrame)
	}
	if gotFrame.Artifact == nil || !reflect.DeepEqual(*gotFrame.Artifact, *artifact) {
		t.Fatalf("frame artifact = %#v, want %#v", gotFrame.Artifact, artifact)
	}
	gotPropose := detail.Phases[1]
	if gotPropose.Status != PhaseStatusDone || gotPropose.EndedAt == nil || !gotPropose.EndedAt.Equal(ended) {
		t.Fatalf("propose update mismatch: %+v", gotPropose)
	}
	if gotPropose.Artifact == nil || !reflect.DeepEqual(*gotPropose.Artifact, saved) {
		t.Fatalf("propose artifact = %#v, want %#v", gotPropose.Artifact, saved)
	}

	// 不存在的阶段更新返回 sql.ErrNoRows。
	if err := st.UpdateMeetingPhase(ctx, &MeetingPhase{ID: "missing", Status: PhaseStatusDone}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("UpdateMeetingPhase missing id err = %v, want sql.ErrNoRows", err)
	}
	if err := st.SavePhaseArtifact(ctx, m.ID, "missing", saved); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("SavePhaseArtifact missing key err = %v, want sql.ErrNoRows", err)
	}

	// UpdateMeetingStatus。
	if err := st.UpdateMeetingStatus(ctx, m.ID, MeetingStatusRunning, "frame"); err != nil {
		t.Fatalf("UpdateMeetingStatus: %v", err)
	}
	gotMeeting, err := st.GetMeeting(ctx, m.ID)
	if err != nil {
		t.Fatalf("GetMeeting: %v", err)
	}
	if gotMeeting.Status != MeetingStatusRunning || gotMeeting.CurrentPhaseKey != "frame" {
		t.Fatalf("status update mismatch: %+v", gotMeeting)
	}

	// UpdateMeetingSummary。
	summary := "会议总结"
	keyPoints := []string{"要点A", "要点B", "要点C"}
	decisions := []string{"决议A", "决议B"}
	issues := []UnresolvedIssue{
		{ID: "u1", Text: "上线时间待确认", PhaseKey: "frame", Status: UnresolvedIssueStatusOpen},
		{ID: "u2", Text: "灰度范围待确认", PhaseKey: "challenge", Status: UnresolvedIssueStatusResolved},
	}
	checks := []CompletionCheckItem{
		{Item: "目标与范围明确", Passed: true, Note: "通过"},
		{Item: "关键步骤有负责人", Passed: false, Note: "待补充"},
	}
	if err := st.UpdateMeetingSummary(ctx, m.ID, summary, keyPoints, decisions, issues, checks); err != nil {
		t.Fatalf("UpdateMeetingSummary: %v", err)
	}
	gotMeeting, err = st.GetMeeting(ctx, m.ID)
	if err != nil {
		t.Fatalf("GetMeeting after summary: %v", err)
	}
	if gotMeeting.Summary != summary ||
		!reflect.DeepEqual(gotMeeting.KeyPoints, keyPoints) ||
		!reflect.DeepEqual(gotMeeting.Decisions, decisions) ||
		!reflect.DeepEqual(gotMeeting.UnresolvedIssues, issues) ||
		!reflect.DeepEqual(gotMeeting.CompletionCheck, checks) {
		t.Fatalf("summary update mismatch: %+v", gotMeeting)
	}
	if err := st.UpdateMeetingSummary(ctx, "missing", summary, keyPoints, decisions, issues, checks); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("UpdateMeetingSummary missing err = %v, want sql.ErrNoRows", err)
	}
	if err := st.UpdateMeetingStatus(ctx, "missing", MeetingStatusRunning, "frame"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("UpdateMeetingStatus missing err = %v, want sql.ErrNoRows", err)
	}

	// UpdateMeeting。
	gotMeeting.Topic = "Q1 版本上线计划（修订）"
	gotMeeting.Status = MeetingStatusAwaitingConfirmation
	gotMeeting.CurrentPhaseKey = ""
	gotMeeting.StartedAt = &started
	gotMeeting.EndedAt = &ended
	gotMeeting.HostAgentID = ""
	gotMeeting.AutoRoleCount = 3
	gotMeeting.RoleMode = RoleModeAuto
	if err := st.UpdateMeeting(ctx, gotMeeting); err != nil {
		t.Fatalf("UpdateMeeting: %v", err)
	}
	updated, err := st.GetMeeting(ctx, m.ID)
	if err != nil {
		t.Fatalf("GetMeeting after update: %v", err)
	}
	if updated.Topic != "Q1 版本上线计划（修订）" || updated.Status != MeetingStatusAwaitingConfirmation ||
		updated.HostAgentID != "" || updated.AutoRoleCount != 3 || updated.RoleMode != RoleModeAuto {
		t.Fatalf("UpdateMeeting mismatch: %+v", updated)
	}
	if updated.StartedAt == nil || !updated.StartedAt.Equal(started) || updated.EndedAt == nil || !updated.EndedAt.Equal(ended) {
		t.Fatalf("UpdateMeeting times mismatch: %v / %v", updated.StartedAt, updated.EndedAt)
	}
	if err := st.UpdateMeeting(ctx, &Meeting{ID: "missing"}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("UpdateMeeting missing err = %v, want sql.ErrNoRows", err)
	}

	// ListMeetingsByEnvironment 按 created_at DESC。
	later := f.fixedNow.Add(time.Hour)
	m3 := &Meeting{EnvironmentID: f.env.ID, Topic: "稍后的会议", CreatedAt: later}
	if err := st.CreateMeeting(ctx, m3, nil, nil, nil); err != nil {
		t.Fatalf("CreateMeeting m3: %v", err)
	}
	list, err := st.ListMeetingsByEnvironment(ctx, f.env.ID)
	if err != nil {
		t.Fatalf("ListMeetingsByEnvironment: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("meetings count = %d, want 2", len(list))
	}
	if list[0].ID != m3.ID || list[1].ID != m.ID {
		t.Fatalf("ListMeetingsByEnvironment order = [%q, %q], want [%q, %q] (created_at DESC)", list[0].ID, list[1].ID, m3.ID, m.ID)
	}

	// DeleteMeeting 级联删除子表。
	if err := st.DeleteMeeting(ctx, m.ID); err != nil {
		t.Fatalf("DeleteMeeting: %v", err)
	}
	if _, err := st.GetMeeting(ctx, m.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("GetMeeting after delete err = %v, want sql.ErrNoRows", err)
	}
	if queryCount(t, st, `SELECT COUNT(*) FROM meeting_participants WHERE meeting_id = ?`, m.ID) != 0 {
		t.Fatal("participants not deleted with meeting")
	}
	if queryCount(t, st, `SELECT COUNT(*) FROM meeting_phases WHERE meeting_id = ?`, m.ID) != 0 {
		t.Fatal("phases not deleted with meeting")
	}
	if queryCount(t, st, `SELECT COUNT(*) FROM messages WHERE meeting_id = ?`, m.ID) != 0 {
		t.Fatal("messages not deleted with meeting")
	}
	if err := st.DeleteMeeting(ctx, m.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("DeleteMeeting nonexistent err = %v, want sql.ErrNoRows", err)
	}
}

func TestActionItemsCRUD(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	f := newMeetingFixture(t, st)
	m := f.meeting
	// 另一场会议用于验证按会议过滤。
	other := &Meeting{EnvironmentID: f.env.ID, Topic: "另一场会议"}
	if err := st.CreateMeeting(ctx, other, nil, nil, nil); err != nil {
		t.Fatalf("CreateMeeting other: %v", err)
	}

	items := []ActionItem{
		{MeetingID: m.ID, Title: "梳理需求清单", Description: "明确 Q1 范围", AssigneeAgentID: f.pm.ID, Priority: PriorityHigh},
		{MeetingID: m.ID, Title: "搭建灰度环境", Description: "预留回滚方案", AssigneeAgentID: f.dev.ID, Priority: PriorityMedium, Status: ActionItemStatusOpen},
		{MeetingID: other.ID, Title: "其他会议待办", Priority: PriorityLow},
	}
	if err := st.CreateActionItems(ctx, items); err != nil {
		t.Fatalf("CreateActionItems: %v", err)
	}
	for i, it := range items {
		if it.ID == "" {
			t.Fatalf("item %d ID not assigned", i)
		}
		if it.CreatedAt.IsZero() || it.UpdatedAt.IsZero() {
			t.Fatalf("item %d timestamps not set", i)
		}
	}
	if items[0].Status != ActionItemStatusPendingConfirm {
		t.Fatalf("empty status not defaulted: %q", items[0].Status)
	}
	if items[1].Status != ActionItemStatusOpen {
		t.Fatalf("explicit status overwritten: %q", items[1].Status)
	}

	byMeeting, err := st.ListActionItemsByMeeting(ctx, m.ID)
	if err != nil {
		t.Fatalf("ListActionItemsByMeeting: %v", err)
	}
	if len(byMeeting) != 2 {
		t.Fatalf("meeting action items = %d, want 2", len(byMeeting))
	}
	if byMeeting[0].Title != "梳理需求清单" || byMeeting[1].Title != "搭建灰度环境" {
		t.Fatalf("meeting action items order mismatch: %+v", byMeeting)
	}
	if byMeeting[0].AssigneeAgentID != f.pm.ID || byMeeting[1].AssigneeAgentID != f.dev.ID {
		t.Fatalf("assignees mismatch: %+v", byMeeting)
	}

	openItems, err := st.ListActionItemsByStatus(ctx, ActionItemStatusOpen)
	if err != nil {
		t.Fatalf("ListActionItemsByStatus OPEN: %v", err)
	}
	if len(openItems) != 1 || openItems[0].ID != items[1].ID {
		t.Fatalf("OPEN items = %+v", openItems)
	}
	pendingItems, err := st.ListActionItemsByStatus(ctx, ActionItemStatusPendingConfirm)
	if err != nil {
		t.Fatalf("ListActionItemsByStatus PENDING_CONFIRM: %v", err)
	}
	if len(pendingItems) != 2 {
		t.Fatalf("PENDING_CONFIRM items = %d, want 2", len(pendingItems))
	}
	allItems, err := st.ListActionItemsByStatus(ctx, "")
	if err != nil {
		t.Fatalf("ListActionItemsByStatus all: %v", err)
	}
	if len(allItems) != 3 {
		t.Fatalf("all items = %d, want 3", len(allItems))
	}

	// 更新。
	toUpdate := byMeeting[0]
	toUpdate.Title = "梳理需求清单（修订）"
	toUpdate.Description = "明确 Q1 范围与验收标准"
	toUpdate.AssigneeAgentID = f.dev.ID
	toUpdate.Priority = PriorityLow
	toUpdate.Status = ActionItemStatusOpen
	if err := st.UpdateActionItem(ctx, &toUpdate); err != nil {
		t.Fatalf("UpdateActionItem: %v", err)
	}
	after, err := st.ListActionItemsByMeeting(ctx, m.ID)
	if err != nil {
		t.Fatalf("ListActionItemsByMeeting after update: %v", err)
	}
	var updated *ActionItem
	for i := range after {
		if after[i].ID == toUpdate.ID {
			updated = &after[i]
		}
	}
	if updated == nil {
		t.Fatal("updated action item not found")
	}
	if updated.Title != "梳理需求清单（修订）" || updated.Description != "明确 Q1 范围与验收标准" ||
		updated.AssigneeAgentID != f.dev.ID || updated.Priority != PriorityLow || updated.Status != ActionItemStatusOpen {
		t.Fatalf("updated action item mismatch: %+v", updated)
	}
	if updated.UpdatedAt.Before(toUpdate.CreatedAt) {
		t.Fatalf("UpdatedAt %v before CreatedAt %v", updated.UpdatedAt, toUpdate.CreatedAt)
	}
	if err := st.UpdateActionItem(ctx, &ActionItem{ID: "missing"}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("UpdateActionItem missing err = %v, want sql.ErrNoRows", err)
	}

	// 删除。
	if err := st.DeleteActionItem(ctx, toUpdate.ID); err != nil {
		t.Fatalf("DeleteActionItem: %v", err)
	}
	after, err = st.ListActionItemsByMeeting(ctx, m.ID)
	if err != nil {
		t.Fatalf("ListActionItemsByMeeting after delete: %v", err)
	}
	if len(after) != 1 || after[0].ID != items[1].ID {
		t.Fatalf("action items after delete = %+v", after)
	}
	if err := st.DeleteActionItem(ctx, toUpdate.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("DeleteActionItem missing err = %v, want sql.ErrNoRows", err)
	}
}

func TestCascadeDeleteEnvironment(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	f := newMeetingFixture(t, st)
	m := f.meeting

	if err := st.AddEnvironmentMember(ctx, &EnvironmentMember{EnvironmentID: f.env.ID, AgentID: f.pm.ID}); err != nil {
		t.Fatalf("AddEnvironmentMember: %v", err)
	}
	if err := st.AddMessage(ctx, &Message{MeetingID: m.ID, PhaseKey: "frame", SenderType: SenderTypeAgent, SenderAgentID: f.pm.ID, Content: "发言"}); err != nil {
		t.Fatalf("AddMessage: %v", err)
	}
	items := []ActionItem{{MeetingID: m.ID, Title: "待办", AssigneeAgentID: f.pm.ID, Priority: PriorityHigh}}
	if err := st.CreateActionItems(ctx, items); err != nil {
		t.Fatalf("CreateActionItems: %v", err)
	}

	if err := st.DeleteEnvironment(ctx, f.env.ID); err != nil {
		t.Fatalf("DeleteEnvironment: %v", err)
	}
	checks := []struct {
		name  string
		query string
		args  []any
	}{
		{"environment_members", `SELECT COUNT(*) FROM environment_members WHERE environment_id = ?`, []any{f.env.ID}},
		{"meetings", `SELECT COUNT(*) FROM meetings WHERE environment_id = ?`, []any{f.env.ID}},
		{"meeting_participants", `SELECT COUNT(*) FROM meeting_participants WHERE meeting_id = ?`, []any{m.ID}},
		{"meeting_phases", `SELECT COUNT(*) FROM meeting_phases WHERE meeting_id = ?`, []any{m.ID}},
		{"messages", `SELECT COUNT(*) FROM messages WHERE meeting_id = ?`, []any{m.ID}},
		{"action_items", `SELECT COUNT(*) FROM action_items WHERE meeting_id = ?`, []any{m.ID}},
	}
	for _, c := range checks {
		if n := queryCount(t, st, c.query, c.args...); n != 0 {
			t.Fatalf("%s remaining = %d, want 0", c.name, n)
		}
	}
	// Agent 本身不受环境删除影响。
	if _, err := st.GetAgent(ctx, f.pm.ID); err != nil {
		t.Fatalf("agent should survive environment delete: %v", err)
	}
}

func TestDeleteAgentPreservesSnapshots(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	f := newMeetingFixture(t, st)
	m := f.meeting

	env := f.env
	if err := st.AddEnvironmentMember(ctx, &EnvironmentMember{EnvironmentID: env.ID, AgentID: f.pm.ID}); err != nil {
		t.Fatalf("AddEnvironmentMember pm: %v", err)
	}
	if err := st.AddEnvironmentMember(ctx, &EnvironmentMember{EnvironmentID: env.ID, AgentID: f.host.ID}); err != nil {
		t.Fatalf("AddEnvironmentMember host: %v", err)
	}
	msg := &Message{MeetingID: m.ID, PhaseKey: "frame", SenderType: SenderTypeAgent, SenderAgentID: f.pm.ID, SenderName: f.pm.Name, Content: "发言"}
	if err := st.AddMessage(ctx, msg); err != nil {
		t.Fatalf("AddMessage: %v", err)
	}
	items := []ActionItem{
		{MeetingID: m.ID, Title: "待办1", AssigneeAgentID: f.pm.ID, Priority: PriorityHigh},
		{MeetingID: m.ID, Title: "待办2", AssigneeAgentID: f.dev.ID, Priority: PriorityMedium},
	}
	if err := st.CreateActionItems(ctx, items); err != nil {
		t.Fatalf("CreateActionItems: %v", err)
	}

	// 编辑 Agent 不影响已固化快照。
	beforeDetail, err := st.GetMeetingDetail(ctx, m.ID)
	if err != nil {
		t.Fatalf("GetMeetingDetail: %v", err)
	}
	var snapshotBefore MeetingParticipant
	for _, p := range beforeDetail.Participants {
		if p.AgentID == f.pm.ID {
			snapshotBefore = p
		}
	}
	f.pm.Name = "改名后的产品经理"
	f.pm.Role = "新角色"
	f.pm.Responsibilities = "新职责"
	f.pm.SystemPrompt = "新提示词"
	if err := st.UpdateAgent(ctx, f.pm); err != nil {
		t.Fatalf("UpdateAgent: %v", err)
	}
	midDetail, err := st.GetMeetingDetail(ctx, m.ID)
	if err != nil {
		t.Fatalf("GetMeetingDetail after agent update: %v", err)
	}
	var snapshotAfterUpdate MeetingParticipant
	for _, p := range midDetail.Participants {
		if p.ID == snapshotBefore.ID {
			snapshotAfterUpdate = p
		}
	}
	if !reflect.DeepEqual(snapshotBefore, snapshotAfterUpdate) {
		t.Fatalf("participant snapshot changed after agent update:\nbefore=%+v\nafter=%+v", snapshotBefore, snapshotAfterUpdate)
	}

	// 删除 Agent（同时是会议主持人）：
	// - 环境成员被移除；
	// - participant/assignee/sender/host 置 NULL（Go 中为空字符串）；
	// - 快照保留名称/角色/分工/Prompt。
	if err := st.DeleteAgent(ctx, f.pm.ID); err != nil {
		t.Fatalf("DeleteAgent pm: %v", err)
	}
	if err := st.DeleteAgent(ctx, f.host.ID); err != nil {
		t.Fatalf("DeleteAgent host: %v", err)
	}

	members, err := st.ListEnvironmentMembers(ctx, env.ID)
	if err != nil {
		t.Fatalf("ListEnvironmentMembers: %v", err)
	}
	if len(members) != 0 {
		t.Fatalf("environment members after agent delete = %+v, want empty", members)
	}

	detail, err := st.GetMeetingDetail(ctx, m.ID)
	if err != nil {
		t.Fatalf("GetMeetingDetail after agent delete: %v", err)
	}
	if detail.HostAgentID != "" {
		t.Fatalf("HostAgentID = %q, want empty after host delete", detail.HostAgentID)
	}

	var pmSnapshot *MeetingParticipant
	var hostSnapshot *MeetingParticipant
	for i := range detail.Participants {
		p := &detail.Participants[i]
		if p.ID == snapshotBefore.ID {
			pmSnapshot = p
		}
		if p.Name == "项目经理" {
			hostSnapshot = p
		}
	}
	if pmSnapshot == nil {
		t.Fatal("pm participant snapshot deleted with agent")
	}
	if pmSnapshot.AgentID != "" {
		t.Fatalf("deleted agent participant AgentID = %q, want empty", pmSnapshot.AgentID)
	}
	if pmSnapshot.Name != snapshotBefore.Name || pmSnapshot.Role != snapshotBefore.Role ||
		pmSnapshot.Responsibilities != snapshotBefore.Responsibilities || pmSnapshot.SystemPrompt != snapshotBefore.SystemPrompt {
		t.Fatalf("participant snapshot content lost: %+v (want %+v)", pmSnapshot, snapshotBefore)
	}
	if hostSnapshot == nil || hostSnapshot.AgentID != "" {
		t.Fatalf("host participant snapshot mismatch: %+v", hostSnapshot)
	}

	messages, err := st.ListMessages(ctx, m.ID)
	if err != nil {
		t.Fatalf("ListMessages: %v", err)
	}
	if len(messages) != 1 {
		t.Fatalf("messages count = %d, want 1", len(messages))
	}
	if messages[0].SenderAgentID != "" || messages[0].Content != "发言" || messages[0].SenderName != "产品经理" {
		t.Fatalf("message after sender delete mismatch: %+v", messages[0])
	}

	actionItems, err := st.ListActionItemsByMeeting(ctx, m.ID)
	if err != nil {
		t.Fatalf("ListActionItemsByMeeting: %v", err)
	}
	if len(actionItems) != 2 {
		t.Fatalf("action items count = %d, want 2", len(actionItems))
	}
	for _, it := range actionItems {
		switch it.Title {
		case "待办1":
			if it.AssigneeAgentID != "" {
				t.Fatalf("action item 1 assignee = %q, want empty after delete", it.AssigneeAgentID)
			}
		case "待办2":
			if it.AssigneeAgentID != f.dev.ID {
				t.Fatalf("action item 2 assignee = %q, want %q", it.AssigneeAgentID, f.dev.ID)
			}
		default:
			t.Fatalf("unexpected action item: %+v", it)
		}
	}
}

func TestMeetingToolsSnapshotOrderAndCascade(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	env := mustCreateEnv(t, st, "工具环境")
	toolAgent := mustCreateAgent(t, st, "代码评审工具", "技术评估专家")
	toolAgent.ToolType = "cli"
	toolAgent.ToolConfig = json.RawMessage(`{"command":"codex","args":["exec"],"promptMode":"stdin","timeoutSeconds":60}`)
	if err := st.UpdateAgent(ctx, toolAgent); err != nil {
		t.Fatalf("UpdateAgent tool: %v", err)
	}

	now := time.Date(2026, 3, 2, 9, 0, 0, 0, time.UTC)
	m := &Meeting{EnvironmentID: env.ID, Topic: "工具快照会议", Status: MeetingStatusDraft, CreatedAt: now}
	// 故意乱序传入，验证按 order_index 读出；第二个工具验证空 toolType/toolConfig 归一化。
	tools := []MeetingTool{
		{
			AgentID: toolAgent.ID, Name: toolAgent.Name, Role: toolAgent.Role,
			Responsibilities: toolAgent.Responsibilities, SystemPrompt: toolAgent.SystemPrompt,
			ToolType: "cli", ToolConfig: json.RawMessage(`{"command":"codex","args":["exec"],"promptMode":"stdin","timeoutSeconds":60}`),
			Model: "gpt-tool", Temperature: 0.2, OrderIndex: 1, CreatedAt: now,
		},
		{
			Name: "内联工具", Role: "通用工具", OrderIndex: 0,
		},
	}
	if err := st.CreateMeeting(ctx, m, nil, nil, tools); err != nil {
		t.Fatalf("CreateMeeting with tools: %v", err)
	}
	for i := range tools {
		if tools[i].ID == "" {
			t.Fatalf("tool[%d] ID not assigned", i)
		}
		if tools[i].MeetingID != m.ID {
			t.Fatalf("tool[%d] MeetingID = %q, want %q", i, tools[i].MeetingID, m.ID)
		}
	}

	list, err := st.ListMeetingTools(ctx, m.ID)
	if err != nil {
		t.Fatalf("ListMeetingTools: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("tools len = %d, want 2", len(list))
	}
	if list[0].OrderIndex != 0 || list[0].Name != "内联工具" {
		t.Fatalf("tools[0] order/name mismatch: %+v", list[0])
	}
	if list[0].ToolType != "llm" || string(list[0].ToolConfig) != "{}" {
		t.Errorf("tools[0] default tool fields = (%q, %s), want (llm, {})", list[0].ToolType, list[0].ToolConfig)
	}
	if list[0].CreatedAt.IsZero() {
		t.Error("tools[0] CreatedAt not set")
	}
	if list[0].AgentID != "" {
		t.Errorf("tools[0] AgentID = %q, want empty", list[0].AgentID)
	}

	got := list[1]
	if got.OrderIndex != 1 || got.AgentID != toolAgent.ID || got.Name != toolAgent.Name || got.Role != toolAgent.Role ||
		got.Responsibilities != toolAgent.Responsibilities || got.SystemPrompt != toolAgent.SystemPrompt ||
		got.ToolType != "cli" || got.Model != "gpt-tool" || got.Temperature != 0.2 || !got.CreatedAt.Equal(now) {
		t.Fatalf("tools[1] snapshot mismatch: %+v", got)
	}
	var cfg map[string]any
	if err := json.Unmarshal(got.ToolConfig, &cfg); err != nil {
		t.Fatalf("decode tool config: %v (%s)", err, got.ToolConfig)
	}
	if cfg["command"] != "codex" {
		t.Errorf("tool config mismatch: %s", got.ToolConfig)
	}

	detail, err := st.GetMeetingDetail(ctx, m.ID)
	if err != nil {
		t.Fatalf("GetMeetingDetail: %v", err)
	}
	if !reflect.DeepEqual(detail.Tools, list) {
		t.Fatalf("detail.Tools = %+v, want %+v", detail.Tools, list)
	}

	// 删除会议级联删除 meeting_tools。
	if err := st.DeleteMeeting(ctx, m.ID); err != nil {
		t.Fatalf("DeleteMeeting: %v", err)
	}
	if n := queryCount(t, st, `SELECT COUNT(*) FROM meeting_tools WHERE meeting_id = ?`, m.ID); n != 0 {
		t.Fatalf("meeting_tools remaining after meeting delete = %d, want 0", n)
	}
}

func TestMeetingToolRollbackOnDuplicateOrder(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	env := mustCreateEnv(t, st, "回滚环境")
	bad := &Meeting{EnvironmentID: env.ID, Topic: "工具回滚会议"}
	tools := []MeetingTool{
		{Name: "工具A", OrderIndex: 0},
		{Name: "工具B", OrderIndex: 0},
	}
	if err := st.CreateMeeting(ctx, bad, nil, nil, tools); err == nil {
		t.Fatal("CreateMeeting should fail on duplicate tool order_index")
	}
	if n := queryCount(t, st, `SELECT COUNT(*) FROM meetings WHERE topic = ?`, "工具回滚会议"); n != 0 {
		t.Fatalf("failed CreateMeeting left meeting row behind: %d", n)
	}
	if n := queryCount(t, st, `SELECT COUNT(*) FROM meeting_tools WHERE meeting_id = ?`, bad.ID); n != 0 {
		t.Fatalf("failed CreateMeeting left meeting_tools rows behind: %d", n)
	}
}

func TestDeleteAgentKeepsMeetingToolSnapshotWithNullAgentID(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	env := mustCreateEnv(t, st, "删除工具环境")
	toolAgent := mustCreateAgent(t, st, "机器人工具", "运维")
	toolAgent.ToolType = "remote"
	toolAgent.ToolConfig = json.RawMessage(`{"baseUrl":"http://127.0.0.1:9000","invokePath":"/invoke","timeoutSeconds":30,"capabilities":[{"name":"get_status","description":"状态","inputSchema":{"type":"object","properties":{}}}]}`)
	if err := st.UpdateAgent(ctx, toolAgent); err != nil {
		t.Fatalf("UpdateAgent tool: %v", err)
	}
	m := &Meeting{EnvironmentID: env.ID, Topic: "删除工具后快照保留", Status: MeetingStatusDraft}
	tools := []MeetingTool{{
		AgentID: toolAgent.ID, Name: toolAgent.Name, Role: toolAgent.Role,
		Responsibilities: toolAgent.Responsibilities, SystemPrompt: toolAgent.SystemPrompt,
		ToolType: toolAgent.ToolType, ToolConfig: toolAgent.ToolConfig,
		Model: toolAgent.Model, Temperature: toolAgent.Temperature, OrderIndex: 0,
	}}
	if err := st.CreateMeeting(ctx, m, nil, nil, tools); err != nil {
		t.Fatalf("CreateMeeting: %v", err)
	}

	if err := st.DeleteAgent(ctx, toolAgent.ID); err != nil {
		t.Fatalf("DeleteAgent: %v", err)
	}
	list, err := st.ListMeetingTools(ctx, m.ID)
	if err != nil {
		t.Fatalf("ListMeetingTools after agent delete: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("tools len = %d, want 1 (snapshot preserved)", len(list))
	}
	got := list[0]
	if got.AgentID != "" {
		t.Errorf("AgentID = %q, want empty after agent delete", got.AgentID)
	}
	if got.Name != "机器人工具" || got.Role != "运维" || got.ToolType != "remote" || len(got.ToolConfig) == 0 {
		t.Errorf("snapshot content lost after agent delete: %+v", got)
	}
	var cfg map[string]any
	if err := json.Unmarshal(got.ToolConfig, &cfg); err != nil || cfg["baseUrl"] != "http://127.0.0.1:9000" {
		t.Errorf("snapshot toolConfig corrupted: %s (err=%v)", got.ToolConfig, err)
	}
}

func TestSeedDemo(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "seed.db")
	st, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}

	if err := st.SeedDemo(ctx); err != nil {
		t.Fatalf("SeedDemo first: %v", err)
	}
	if n := queryCount(t, st, `SELECT COUNT(*) FROM agents`); n != 4 {
		t.Fatalf("agents = %d, want 4", n)
	}
	if n := queryCount(t, st, `SELECT COUNT(*) FROM environments`); n != 1 {
		t.Fatalf("environments = %d, want 1", n)
	}
	if n := queryCount(t, st, `SELECT COUNT(*) FROM environment_members`); n != 4 {
		t.Fatalf("environment_members = %d, want 4", n)
	}

	agents, err := st.ListAgents(ctx)
	if err != nil {
		t.Fatalf("ListAgents: %v", err)
	}
	roles := map[string]Agent{}
	names := map[string]bool{}
	for _, a := range agents {
		roles[a.Role] = a
		names[a.Name] = true
		if a.Responsibilities == "" || a.SystemPrompt == "" {
			t.Fatalf("seed agent %q missing responsibilities/systemPrompt", a.Name)
		}
		if a.ToolType != "llm" || string(a.ToolConfig) != "{}" {
			t.Fatalf("seed agent %q tool fields = (%q, %s), want (llm, {})", a.Name, a.ToolType, a.ToolConfig)
		}
	}
	if n := queryCount(t, st, `SELECT COUNT(*) FROM agents WHERE tool_type = 'llm' AND tool_config = '{}'`); n != 4 {
		t.Fatalf("seed agents with default tool fields = %d, want 4", n)
	}
	for _, wantRole := range []string{"主持人/项目经理", "产品经理", "研发负责人", "测试负责人"} {
		if _, ok := roles[wantRole]; !ok {
			t.Fatalf("seed agent role %q missing; got %v", wantRole, names)
		}
	}

	envs, err := st.ListEnvironments(ctx)
	if err != nil {
		t.Fatalf("ListEnvironments: %v", err)
	}
	if len(envs) != 1 || envs[0].Name != "产品周会" || envs[0].Description == "" {
		t.Fatalf("seed environment mismatch: %+v", envs)
	}
	members, err := st.ListEnvironmentMembers(ctx, envs[0].ID)
	if err != nil {
		t.Fatalf("ListEnvironmentMembers: %v", err)
	}
	if len(members) != 4 {
		t.Fatalf("seed members = %d, want 4", len(members))
	}
	for _, m := range members {
		if m.Agent == nil {
			t.Fatalf("seed member missing agent detail: %+v", m)
		}
		if m.RoleInEnv != m.Agent.Role {
			t.Fatalf("seed member role_in_env = %q, want agent role %q", m.RoleInEnv, m.Agent.Role)
		}
	}

	// 二次调用幂等。
	if err := st.SeedDemo(ctx); err != nil {
		t.Fatalf("SeedDemo second: %v", err)
	}
	if n := queryCount(t, st, `SELECT COUNT(*) FROM agents`); n != 4 {
		t.Fatalf("agents after second seed = %d, want 4", n)
	}
	if n := queryCount(t, st, `SELECT COUNT(*) FROM environments`); n != 1 {
		t.Fatalf("environments after second seed = %d, want 1", n)
	}
	if n := queryCount(t, st, `SELECT COUNT(*) FROM environment_members`); n != 4 {
		t.Fatalf("environment_members after second seed = %d, want 4", n)
	}
}
