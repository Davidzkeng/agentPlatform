"use client";

import { useEffect, useMemo, useState, type FormEvent } from "react";
import { api, getErrorMessage } from "@/lib/api";
import {
  Protocol,
  RoleMode,
  type Agent,
  type CreateMeetingRequest,
  type EnvironmentMember,
  type MeetingDetail,
} from "@/lib/protocol";
import {
  PROTOCOL_ORDER,
  PROTOCOL_TEXT,
  ROLE_MODE_TEXT,
  toolTypeLabel,
} from "@/lib/labels";
import { Alert } from "./Feedback";

export interface MeetingSetupProps {
  environmentId: string;
  members: EnvironmentMember[];
  agents?: Agent[];
  onCreated: (meeting: MeetingDetail) => void;
  onCancel: () => void;
}

function memberName(member: EnvironmentMember): string {
  return member.agent?.name ?? member.agentId;
}

function memberRole(member: EnvironmentMember): string {
  return member.roleInEnv || member.agent?.role || "";
}

export default function MeetingSetup({
  environmentId,
  members,
  agents = [],
  onCreated,
  onCancel,
}: MeetingSetupProps) {
  const [topic, setTopic] = useState("");
  const [agenda, setAgenda] = useState("");
  const [protocolMode, setProtocolMode] = useState<"auto" | "manual">("auto");
  const [protocolManual, setProtocolManual] = useState<Protocol>(Protocol.ProblemSolving);
  const [roleMode, setRoleMode] = useState<RoleMode>(RoleMode.Manual);
  const [selectedIds, setSelectedIds] = useState<string[]>(() =>
    members.map((member) => member.agentId),
  );
  const [hostAgentId, setHostAgentId] = useState("");
  const [autoRoleCount, setAutoRoleCount] = useState(4);
  const [phaseRounds, setPhaseRounds] = useState(1);
  const [toolAgentIds, setToolAgentIds] = useState<string[]>([]);
  const [toolNotice, setToolNotice] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    setSelectedIds((prev) => {
      const validIds = new Set(members.map((m) => m.agentId));
      const filtered = prev.filter((id) => validIds.has(id));
      if (prev.length === 0 && members.length > 0) {
        return members.map((m) => m.agentId);
      }
      return filtered;
    });
    setHostAgentId((prev) => (prev && !members.some((m) => m.agentId === prev) ? "" : prev));
  }, [members]);

  const memberById = useMemo(() => {
    const map = new Map<string, EnvironmentMember>();
    for (const member of members) {
      map.set(member.agentId, member);
    }
    return map;
  }, [members]);

  const hostCandidates = useMemo(
    () => members.filter((member) => selectedIds.includes(member.agentId)),
    [members, selectedIds],
  );

  useEffect(() => {
    if (hostAgentId && !selectedIds.includes(hostAgentId)) {
      setHostAgentId("");
    }
  }, [hostAgentId, selectedIds]);

  // manual 模式下工具不能与参与人重叠：切换参与人导致冲突时自动取消对应工具选择并提示。
  useEffect(() => {
    if (roleMode !== RoleMode.Manual) {
      return;
    }
    const conflict = toolAgentIds.filter((id) => selectedIds.includes(id));
    if (conflict.length === 0) {
      return;
    }
    const names = conflict
      .map((id) => agents.find((agent) => agent.id === id)?.name ?? id)
      .join("、");
    setToolAgentIds((prev) => prev.filter((id) => !selectedIds.includes(id)));
    setToolNotice(`「${names}」已是本次参与人，已自动取消其工具选择`);
  }, [roleMode, selectedIds, toolAgentIds, agents]);

  function toggleParticipant(agentId: string) {
    setSelectedIds((prev) =>
      prev.includes(agentId) ? prev.filter((id) => id !== agentId) : [...prev, agentId],
    );
  }

  function toggleTool(agentId: string) {
    setToolNotice("");
    setToolAgentIds((prev) =>
      prev.includes(agentId) ? prev.filter((id) => id !== agentId) : [...prev, agentId],
    );
  }

  function handleRoleModeChange(next: RoleMode) {
    setRoleMode(next);
    if (next === RoleMode.Auto) {
      setHostAgentId("");
      setToolNotice("");
    }
  }

  const toolCandidates = useMemo(() => {
    const agentIds = new Set(agents.map((agent) => agent.id));
    return toolAgentIds.filter((id) => agentIds.has(id));
  }, [agents, toolAgentIds]);

  async function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setError("");
    const trimmedTopic = topic.trim();
    if (!trimmedTopic) {
      setError("请填写会议议题");
      return;
    }
    if (roleMode === RoleMode.Manual) {
      if (members.length === 0) {
        setError("该环境还没有成员，请先添加成员或使用自动生成角色模式");
        return;
      }
      if (selectedIds.length === 0) {
        setError("请至少选择 1 名参与人");
        return;
      }
      if (hostAgentId && !selectedIds.includes(hostAgentId)) {
        setError("主持人必须是本次会议参与人");
        return;
      }
    }
    if (roleMode === RoleMode.Auto) {
      if (!Number.isInteger(autoRoleCount) || autoRoleCount < 2 || autoRoleCount > 8) {
        setError("自动角色数量需为 2–8");
        return;
      }
    }
    if (!Number.isInteger(phaseRounds) || phaseRounds < 1 || phaseRounds > 3) {
      setError("每阶段轮数需为 1–3");
      return;
    }

    const req: CreateMeetingRequest = {
      topic: trimmedTopic,
      agenda: agenda.trim(),
      roleMode,
      phaseRounds,
    };
    if (protocolMode === "manual") {
      req.protocol = protocolManual;
    }
    if (roleMode === RoleMode.Manual) {
      req.participantAgentIds = selectedIds;
      if (hostAgentId) {
        req.hostAgentId = hostAgentId;
      }
    } else {
      req.autoRoleCount = autoRoleCount;
    }
    const effectiveToolIds = toolCandidates.filter(
      (id) => !(roleMode === RoleMode.Manual && selectedIds.includes(id)),
    );
    if (effectiveToolIds.length > 0) {
      req.toolAgentIds = effectiveToolIds;
    }

    setSubmitting(true);
    try {
      const created = await api.createMeeting(environmentId, req);
      onCreated(created);
    } catch (err) {
      setError(getErrorMessage(err));
    } finally {
      setSubmitting(false);
    }
  }

  return (
    <div
      className="modal-overlay"
      role="presentation"
      onClick={(event) => {
        if (event.target === event.currentTarget && !submitting) {
          onCancel();
        }
      }}
    >
      <div className="modal modal-wide" role="dialog" aria-modal="true" aria-label="发起会议">
        <div className="modal-header">
          <h2>发起会议</h2>
        </div>
        <form onSubmit={handleSubmit}>
          <div className="modal-body">
            {error ? <Alert tone="error">{error}</Alert> : null}

            <div className="field">
              <label htmlFor="meeting-topic">议题</label>
              <input
                id="meeting-topic"
                className="input"
                value={topic}
                onChange={(event) => setTopic(event.target.value)}
                placeholder="例如：Q1 版本上线计划"
                disabled={submitting}
              />
            </div>

            <div className="field">
              <label htmlFor="meeting-agenda">议程（可选）</label>
              <textarea
                id="meeting-agenda"
                className="textarea"
                value={agenda}
                onChange={(event) => setAgenda(event.target.value)}
                placeholder="补充讨论范围、背景或期望输出"
                disabled={submitting}
                rows={3}
              />
            </div>

            <div className="field">
              <span className="field-label">会议协议</span>
              <div className="radio-group" role="radiogroup" aria-label="会议协议">
                <label className={`radio-option${protocolMode === "auto" ? " selected" : ""}`}>
                  <input
                    type="radio"
                    name="protocol-mode"
                    checked={protocolMode === "auto"}
                    onChange={() => setProtocolMode("auto")}
                    disabled={submitting}
                  />
                  自动路由（推荐）
                </label>
                <label className={`radio-option${protocolMode === "manual" ? " selected" : ""}`}>
                  <input
                    type="radio"
                    name="protocol-mode"
                    checked={protocolMode === "manual"}
                    onChange={() => setProtocolMode("manual")}
                    disabled={submitting}
                  />
                  手动指定
                </label>
              </div>
              {protocolMode === "manual" ? (
                <div className="mt-8">
                  <label htmlFor="meeting-protocol" className="field-hint">
                    选择手动协议
                  </label>
                  <select
                    id="meeting-protocol"
                    className="select"
                    value={protocolManual}
                    onChange={(event) => setProtocolManual(event.target.value as Protocol)}
                    disabled={submitting}
                  >
                    {PROTOCOL_ORDER.map((protocol) => (
                      <option key={protocol} value={protocol}>
                        {PROTOCOL_TEXT[protocol]} {protocol}
                      </option>
                    ))}
                  </select>
                </div>
              ) : (
                <span className="field-hint">
                  将根据议题与议程自动选择 planning / problem_solving / verification / decision_selection 之一，并生成路由理由。
                </span>
              )}
            </div>

            <div className="field">
              <span className="field-label">角色模式</span>
              <div className="radio-group" role="radiogroup" aria-label="角色模式">
                <label
                  className={`radio-option${roleMode === RoleMode.Manual ? " selected" : ""}`}
                >
                  <input
                    type="radio"
                    name="role-mode"
                    checked={roleMode === RoleMode.Manual}
                    onChange={() => handleRoleModeChange(RoleMode.Manual)}
                    disabled={submitting}
                  />
                  {ROLE_MODE_TEXT[RoleMode.Manual]}
                </label>
                <label
                  className={`radio-option${roleMode === RoleMode.Auto ? " selected" : ""}`}
                >
                  <input
                    type="radio"
                    name="role-mode"
                    checked={roleMode === RoleMode.Auto}
                    onChange={() => handleRoleModeChange(RoleMode.Auto)}
                    disabled={submitting}
                  />
                  {ROLE_MODE_TEXT[RoleMode.Auto]}
                </label>
              </div>
            </div>

            {roleMode === RoleMode.Manual ? (
              <>
                <div className="field">
                  <span className="field-label">参与人</span>
                  {members.length === 0 ? (
                    <Alert tone="warning">
                      该环境还没有成员，请先添加成员或使用自动生成角色模式。
                    </Alert>
                  ) : (
                    <div className="check-list">
                      {members.map((member) => {
                        const checked = selectedIds.includes(member.agentId);
                        return (
                          <label
                            key={member.agentId}
                            className={`check-item${checked ? " selected" : ""}`}
                          >
                            <input
                              type="checkbox"
                              checked={checked}
                              onChange={() => toggleParticipant(member.agentId)}
                              disabled={submitting}
                            />
                            <span>
                              {memberName(member)}
                              <small>{memberRole(member) || "未设置角色"}</small>
                            </span>
                          </label>
                        );
                      })}
                    </div>
                  )}
                  <span className="field-hint">默认选中全部环境成员，可取消不需要的参与人。</span>
                </div>

                <div className="field">
                  <label htmlFor="meeting-host">主持人</label>
                  <select
                    id="meeting-host"
                    className="select"
                    value={hostAgentId}
                    onChange={(event) => setHostAgentId(event.target.value)}
                    disabled={submitting || hostCandidates.length === 0}
                  >
                    <option value="">不指定主持人</option>
                    {hostCandidates.map((member) => (
                      <option key={member.agentId} value={member.agentId}>
                        {memberName(member)}（{memberRole(member) || "参与人"}）
                      </option>
                    ))}
                  </select>
                  <span className="field-hint">
                    可选；指定后主持人将在每轮最后发言（仅从本次参与人中选择）。
                  </span>
                </div>
              </>
            ) : (
              <div className="field">
                <label htmlFor="meeting-auto-role-count">自动角色数量</label>
                <select
                  id="meeting-auto-role-count"
                  className="select"
                  value={autoRoleCount}
                  onChange={(event) => setAutoRoleCount(Number(event.target.value))}
                  disabled={submitting}
                >
                  {[2, 3, 4, 5, 6, 7, 8].map((count) => (
                    <option key={count} value={count}>
                      {count} 个角色
                    </option>
                  ))}
                </select>
                <span className="field-hint">
                  由 LLM 生成互补角色（2–8，默认 4），不写入全局 Agent 库；自动模式下不指定主持人与参与人。
                </span>
              </div>
            )}

            <div className="field tool-select-field">
              <span className="field-label">
                工具（可选，不占参与人席位，由 Agent 发言时自主调用）
              </span>
              {agents.length === 0 ? (
                <p className="field-hint">
                  Agent 库为空，请先到「Agent 库」创建工具 Agent。
                </p>
              ) : (
                <div className="check-list">
                  {agents.map((agent) => {
                    const isParticipant =
                      roleMode === RoleMode.Manual && selectedIds.includes(agent.id);
                    const checked = !isParticipant && toolAgentIds.includes(agent.id);
                    const typeLabel = toolTypeLabel(agent.toolType);
                    return (
                      <label
                        key={agent.id}
                        className={`check-item check-item-tool${checked ? " selected" : ""}${isParticipant ? " check-item-disabled" : ""}`}
                      >
                        <input
                          type="checkbox"
                          checked={checked}
                          onChange={() => toggleTool(agent.id)}
                          disabled={submitting || isParticipant}
                        />
                        <span>
                          {agent.name}
                          <small>
                            {agent.role || "未设置角色"} · {typeLabel}
                            {typeLabel !== agent.toolType ? `（${agent.toolType}）` : ""}
                          </small>
                          {isParticipant ? (
                            <small>已是本次参与人，不可同时作为工具</small>
                          ) : null}
                        </span>
                      </label>
                    );
                  })}
                </div>
              )}
              {toolNotice ? <span className="field-hint tool-notice">{toolNotice}</span> : null}
              <span className="field-hint">
                工具不占参与人席位，由参与人发言时自主决定是否调用；手动模式下已选参与人的 Agent 不可再选为工具，自动生成角色模式下也可选择工具。
              </span>
            </div>

            <div className="field">
              <label htmlFor="meeting-phase-rounds">每阶段轮数</label>
              <select
                id="meeting-phase-rounds"
                className="select"
                value={phaseRounds}
                onChange={(event) => setPhaseRounds(Number(event.target.value))}
                disabled={submitting}
              >
                {[1, 2, 3].map((round) => (
                  <option key={round} value={round}>
                    {round}
                  </option>
                ))}
              </select>
              <span className="field-hint">4 个阶段每阶段执行轮数（1–3，默认 1）。</span>
            </div>

            <p className="field-hint">角色模式与主持人在创建后固化，不可修改。</p>
          </div>
          <div className="modal-footer">
            <button type="button" className="btn btn-secondary" onClick={onCancel} disabled={submitting}>
              取消
            </button>
            <button type="submit" className="btn btn-primary" disabled={submitting}>
              {submitting ? "创建中…" : "创建会议"}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
}
