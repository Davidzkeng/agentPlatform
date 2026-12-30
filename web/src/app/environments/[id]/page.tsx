"use client";

import Link from "next/link";
import { useParams, useRouter } from "next/navigation";
import { useCallback, useEffect, useMemo, useState, type FormEvent } from "react";
import { api, ApiClientError, getErrorMessage } from "@/lib/api";
import {
  MeetingStatus,
  PROTOCOL_SOURCE_LABELS,
  type Agent,
  type EnvironmentDetailResponse,
  type EnvironmentMember,
  type Meeting,
} from "@/lib/protocol";
import { formatDateTime } from "@/lib/labels";
import { Alert, EmptyBlock, ErrorBlock, LoadingBlock } from "@/components/Feedback";
import { MeetingStatusBadge, ProtocolBadge } from "@/components/Badge";
import ConfirmDialog from "@/components/ConfirmDialog";
import MeetingSetup from "@/components/MeetingSetup";

export default function EnvironmentDetailPage() {
  const params = useParams();
  const router = useRouter();
  const envId = typeof params.id === "string" ? params.id : "";

  const [detail, setDetail] = useState<EnvironmentDetailResponse | null>(null);
  const [agents, setAgents] = useState<Agent[]>([]);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState("");
  const [pageError, setPageError] = useState("");
  const [notice, setNotice] = useState("");

  const [editingInfo, setEditingInfo] = useState(false);
  const [editName, setEditName] = useState("");
  const [editDescription, setEditDescription] = useState("");
  const [savingInfo, setSavingInfo] = useState(false);
  const [infoError, setInfoError] = useState("");

  const [addAgentId, setAddAgentId] = useState("");
  const [addRoleInEnv, setAddRoleInEnv] = useState("");
  const [addingMember, setAddingMember] = useState(false);
  const [memberError, setMemberError] = useState("");

  const [removeTarget, setRemoveTarget] = useState<EnvironmentMember | null>(null);
  const [removing, setRemoving] = useState(false);

  const [showMeetingSetup, setShowMeetingSetup] = useState(false);
  const [deleteMeetingTarget, setDeleteMeetingTarget] = useState<Meeting | null>(null);
  const [deletingMeeting, setDeletingMeeting] = useState(false);

  const loadAll = useCallback(async () => {
    if (!envId) {
      setLoading(false);
      setLoadError("环境不存在或已删除");
      return;
    }
    setLoading(true);
    setLoadError("");
    try {
      const [envDetail, agentList] = await Promise.all([
        api.getEnvironment(envId),
        api.listAgents(),
      ]);
      setDetail(envDetail);
      setAgents(agentList);
      setEditName(envDetail.environment.name);
      setEditDescription(envDetail.environment.description);
    } catch (err) {
      if (err instanceof ApiClientError && err.status === 404) {
        setLoadError(err.message);
      } else {
        setLoadError("加载环境失败，请重试");
      }
      setDetail(null);
    } finally {
      setLoading(false);
    }
  }, [envId]);

  useEffect(() => {
    void loadAll();
  }, [loadAll]);

  const availableAgents = useMemo(() => {
    const joined = new Set((detail?.members ?? []).map((member) => member.agentId));
    return agents.filter((agent) => !joined.has(agent.id));
  }, [agents, detail]);

  useEffect(() => {
    if (addAgentId && !availableAgents.some((agent) => agent.id === addAgentId)) {
      setAddAgentId("");
    }
  }, [addAgentId, availableAgents]);

  async function handleSaveInfo(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setInfoError("");
    setPageError("");
    setNotice("");
    if (!detail) {
      return;
    }
    const trimmedName = editName.trim();
    if (!trimmedName) {
      setInfoError("请填写环境名称");
      return;
    }
    setSavingInfo(true);
    try {
      await api.updateEnvironment(detail.environment.id, {
        name: trimmedName,
        description: editDescription,
      });
      setEditingInfo(false);
      setNotice("环境信息已更新");
      await loadAll();
    } catch (err) {
      setInfoError(getErrorMessage(err));
    } finally {
      setSavingInfo(false);
    }
  }

  async function handleAddMember(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!detail) {
      return;
    }
    setMemberError("");
    setPageError("");
    setNotice("");
    if (!addAgentId) {
      setMemberError("请选择要添加的 Agent");
      return;
    }
    setAddingMember(true);
    try {
      await api.addEnvironmentMember(detail.environment.id, {
        agentId: addAgentId,
        ...(addRoleInEnv.trim() ? { roleInEnv: addRoleInEnv.trim() } : {}),
      });
      setAddAgentId("");
      setAddRoleInEnv("");
      setNotice("成员已添加");
      await loadAll();
    } catch (err) {
      setMemberError(getErrorMessage(err));
    } finally {
      setAddingMember(false);
    }
  }

  async function handleRemoveMember() {
    if (!removeTarget || !detail) {
      return;
    }
    setRemoving(true);
    setPageError("");
    setNotice("");
    try {
      await api.removeEnvironmentMember(detail.environment.id, removeTarget.agentId);
      setRemoveTarget(null);
      setNotice("成员已移除");
      await loadAll();
    } catch (err) {
      setPageError(getErrorMessage(err));
      setRemoveTarget(null);
    } finally {
      setRemoving(false);
    }
  }

  async function handleDeleteMeeting() {
    if (!deleteMeetingTarget) {
      return;
    }
    setDeletingMeeting(true);
    setPageError("");
    setNotice("");
    try {
      await api.deleteMeeting(deleteMeetingTarget.id);
      setDeleteMeetingTarget(null);
      setNotice("会议已删除");
      await loadAll();
    } catch (err) {
      setPageError(getErrorMessage(err));
      setDeleteMeetingTarget(null);
    } finally {
      setDeletingMeeting(false);
    }
  }

  if (loading) {
    return (
      <div className="container">
        <LoadingBlock text="加载环境详情…" />
      </div>
    );
  }

  if (loadError || !detail) {
    return (
      <div className="container">
        <div className="breadcrumb">
          <Link href="/">总览</Link>
          <span>/</span>
          <span>环境详情</span>
        </div>
        <ErrorBlock
          text={loadError || "加载环境失败，请重试"}
          onRetry={() => {
            void loadAll();
          }}
        />
      </div>
    );
  }

  const { environment, members, meetings } = detail;

  return (
    <div className="container">
      <div className="breadcrumb">
        <Link href="/">总览</Link>
        <span>/</span>
        <span>环境详情</span>
      </div>

      <header className="page-header">
        <div>
          <h1 className="page-title">{environment.name}</h1>
          <p className="page-subtitle">{environment.description || "暂无描述"}</p>
          <div className="env-info-line mt-8">
            <span>成员 {members.length} 人</span>
            <span>会议 {meetings.length} 场</span>
            <span>创建于 {formatDateTime(environment.createdAt)}</span>
          </div>
        </div>
        <div className="page-actions">
          <button
            type="button"
            className="btn btn-secondary"
            onClick={() => {
              setEditingInfo((prev) => !prev);
              setInfoError("");
              setEditName(environment.name);
              setEditDescription(environment.description);
            }}
          >
            {editingInfo ? "收起编辑" : "编辑环境信息"}
          </button>
          <button
            type="button"
            className="btn btn-primary"
            onClick={() => setShowMeetingSetup(true)}
          >
            发起会议
          </button>
        </div>
      </header>

      {pageError ? <Alert tone="error">{pageError}</Alert> : null}
      {notice ? <Alert tone="success">{notice}</Alert> : null}

      {editingInfo ? (
        <form className="form-panel card" onSubmit={handleSaveInfo}>
          <div className="section-head">
            <h2 className="section-title">编辑环境信息</h2>
          </div>
          {infoError ? <Alert tone="error">{infoError}</Alert> : null}
          <div className="form-grid">
            <div className="field">
              <label htmlFor="edit-env-name">环境名称</label>
              <input
                id="edit-env-name"
                className="input"
                value={editName}
                onChange={(event) => setEditName(event.target.value)}
                disabled={savingInfo}
              />
            </div>
            <div className="field">
              <label htmlFor="edit-env-desc">描述</label>
              <textarea
                id="edit-env-desc"
                className="textarea"
                value={editDescription}
                onChange={(event) => setEditDescription(event.target.value)}
                disabled={savingInfo}
                rows={2}
              />
            </div>
          </div>
          <div className="form-actions">
            <button type="submit" className="btn btn-primary" disabled={savingInfo}>
              {savingInfo ? "保存中…" : "保存"}
            </button>
            <button
              type="button"
              className="btn btn-secondary"
              onClick={() => {
                setEditingInfo(false);
                setInfoError("");
              }}
              disabled={savingInfo}
            >
              取消
            </button>
          </div>
        </form>
      ) : null}

      <div className="two-col">
        <section className="panel" aria-label="成员管理">
          <div className="section-head">
            <h2 className="section-title">
              成员
              <span className="section-count">共 {members.length} 人</span>
            </h2>
          </div>

          {memberError ? <Alert tone="error">{memberError}</Alert> : null}

          <form onSubmit={handleAddMember}>
            <div className="add-member-row">
              <div className="field">
                <label htmlFor="add-member-agent">从 Agent 库添加成员</label>
                <select
                  id="add-member-agent"
                  className="select"
                  value={addAgentId}
                  onChange={(event) => setAddAgentId(event.target.value)}
                  disabled={addingMember || availableAgents.length === 0}
                >
                  <option value="">
                    {availableAgents.length === 0 ? "暂无可添加的 Agent" : "请选择 Agent"}
                  </option>
                  {availableAgents.map((agent) => (
                    <option key={agent.id} value={agent.id}>
                      {agent.name}（{agent.role}）
                    </option>
                  ))}
                </select>
              </div>
              <div className="field">
                <label htmlFor="add-member-role">roleInEnv（可选）</label>
                <input
                  id="add-member-role"
                  className="input"
                  value={addRoleInEnv}
                  onChange={(event) => setAddRoleInEnv(event.target.value)}
                  placeholder="默认取 Agent 角色"
                  disabled={addingMember}
                />
              </div>
              <button
                type="submit"
                className="btn btn-primary"
                disabled={addingMember || availableAgents.length === 0}
              >
                {addingMember ? "添加中…" : "添加成员"}
              </button>
            </div>
            {agents.length === 0 ? (
              <p className="field-hint mt-8">
                Agent 库为空，请先到「<Link href="/agents">Agent 库</Link>」创建 Agent。
              </p>
            ) : availableAgents.length === 0 ? (
              <p className="field-hint mt-8">Agent 库中的 Agent 已全部加入该环境。</p>
            ) : (
              <p className="field-hint mt-8">仅列出尚未加入该环境的 Agent；roleInEnv 留空时默认取 Agent 角色。</p>
            )}
          </form>

          <div className="member-list mt-16">
            {members.length === 0 ? (
              <EmptyBlock>该环境还没有成员，先点击「添加成员」从 Agent 库添加。</EmptyBlock>
            ) : (
              members.map((member) => {
                const displayName = member.agent?.name ?? member.agentId;
                const roleInEnv = member.roleInEnv || member.agent?.role || "—";
                const agentRole = member.agent?.role ?? "—";
                return (
                  <div key={member.agentId} className="member-row">
                    <div className="member-main">
                      <div className="member-name">
                        <span>{displayName}</span>
                        <span className="badge badge-accent">环境角色：{roleInEnv}</span>
                        {member.agent?.role && member.agent.role !== roleInEnv ? (
                          <span className="badge badge-neutral">Agent 角色：{agentRole}</span>
                        ) : null}
                      </div>
                      <div className="member-sub">
                        分工：{member.agent?.responsibilities || "未填写"}
                      </div>
                      <div className="member-sub">
                        加入时间：{formatDateTime(member.joinedAt)}
                      </div>
                    </div>
                    <div className="member-actions">
                      <button
                        type="button"
                        className="btn btn-danger btn-sm"
                        onClick={() => setRemoveTarget(member)}
                      >
                        移除
                      </button>
                    </div>
                  </div>
                );
              })
            )}
          </div>
        </section>

        <section className="panel" aria-label="会议历史">
          <div className="section-head">
            <h2 className="section-title">
              会议历史
              <span className="section-count">共 {meetings.length} 场</span>
            </h2>
            <button
              type="button"
              className="btn btn-primary btn-sm"
              onClick={() => setShowMeetingSetup(true)}
            >
              发起会议
            </button>
          </div>
          {meetings.length === 0 ? (
            <EmptyBlock>还没有会议，点击「发起会议」开始第一次讨论。</EmptyBlock>
          ) : (
            <div className="meeting-list">
              {meetings.map((meeting) => (
                <div key={meeting.id} className="meeting-row">
                  <div className="meeting-row-main">
                    <span className="meeting-topic">{meeting.topic}</span>
                    <div className="meeting-row-meta">
                      <MeetingStatusBadge status={meeting.status} />
                      <ProtocolBadge protocol={meeting.protocol} />
                      <span className="badge badge-neutral">
                        {PROTOCOL_SOURCE_LABELS[meeting.protocolSource] ?? meeting.protocolSource}
                      </span>
                      <span>创建于 {formatDateTime(meeting.createdAt)}</span>
                    </div>
                    {meeting.protocolReason ? (
                      <span className="faint break-word">路由理由：{meeting.protocolReason}</span>
                    ) : null}
                  </div>
                  <div className="meeting-row-actions">
                    <Link
                      href={`/meetings/${meeting.id}`}
                      className="btn btn-primary btn-sm"
                    >
                      进入会议室
                    </Link>
                    {meeting.status === MeetingStatus.Draft ? (
                      <button
                        type="button"
                        className="btn btn-danger btn-sm"
                        onClick={() => setDeleteMeetingTarget(meeting)}
                      >
                        删除
                      </button>
                    ) : null}
                  </div>
                </div>
              ))}
            </div>
          )}
        </section>
      </div>

      {showMeetingSetup ? (
        <MeetingSetup
          environmentId={environment.id}
          members={members}
          agents={agents}
          onCancel={() => setShowMeetingSetup(false)}
          onCreated={(meeting) => {
            setShowMeetingSetup(false);
            router.push(`/meetings/${meeting.id}`);
          }}
        />
      ) : null}

      {removeTarget ? (
        <ConfirmDialog
          title="移除成员"
          message={`确认移除成员「${removeTarget.agent?.name ?? removeTarget.agentId}」？`}
          confirmLabel="移除"
          busy={removing}
          onCancel={() => setRemoveTarget(null)}
          onConfirm={() => {
            void handleRemoveMember();
          }}
        />
      ) : null}

      {deleteMeetingTarget ? (
        <ConfirmDialog
          title="删除会议"
          message={`确认删除草稿会议「${deleteMeetingTarget.topic}」？其阶段、消息、产物与待办将一并删除。`}
          confirmLabel="删除"
          busy={deletingMeeting}
          onCancel={() => setDeleteMeetingTarget(null)}
          onConfirm={() => {
            void handleDeleteMeeting();
          }}
        />
      ) : null}
    </div>
  );
}
