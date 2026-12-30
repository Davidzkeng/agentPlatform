"use client";

import Link from "next/link";
import { useCallback, useEffect, useState, type FormEvent } from "react";
import { api, getErrorMessage } from "@/lib/api";
import type { Environment } from "@/lib/protocol";
import { Alert, EmptyBlock, ErrorBlock, LoadingBlock } from "@/components/Feedback";
import ConfirmDialog from "@/components/ConfirmDialog";

interface EnvironmentSummary {
  environment: Environment;
  memberCount: number;
  meetingCount: number;
}

export default function HomePage() {
  const [environments, setEnvironments] = useState<EnvironmentSummary[]>([]);
  const [agentCount, setAgentCount] = useState(0);
  const [pendingTaskCount, setPendingTaskCount] = useState(0);
  const [openTaskCount, setOpenTaskCount] = useState(0);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState("");
  const [actionError, setActionError] = useState("");
  const [notice, setNotice] = useState("");

  const [showCreate, setShowCreate] = useState(false);
  const [name, setName] = useState("");
  const [description, setDescription] = useState("");
  const [formError, setFormError] = useState("");
  const [creating, setCreating] = useState(false);

  const [deleteTarget, setDeleteTarget] = useState<Environment | null>(null);
  const [deleting, setDeleting] = useState(false);

  const loadData = useCallback(async () => {
    setLoading(true);
    setLoadError("");
    try {
      const [envList, agents, actionItems] = await Promise.all([
        api.listEnvironments(),
        api.listAgents(),
        api.listActionItems(),
      ]);
      const details = await Promise.all(
        envList.map((env) => api.getEnvironment(env.id)),
      );
      setEnvironments(
        envList.map((env, index) => ({
          environment: env,
          memberCount: details[index]?.members.length ?? 0,
          meetingCount: details[index]?.meetings.length ?? 0,
        })),
      );
      setAgentCount(agents.length);
      setPendingTaskCount(
        actionItems.filter((item) => item.status === "PENDING_CONFIRM").length,
      );
      setOpenTaskCount(actionItems.filter((item) => item.status === "OPEN").length);
    } catch {
      setLoadError("加载环境失败，请重试");
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void loadData();
  }, [loadData]);

  async function handleCreate(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setActionError("");
    setNotice("");
    const trimmed = name.trim();
    if (!trimmed) {
      setFormError("请填写环境名称");
      return;
    }
    setFormError("");
    setCreating(true);
    try {
      await api.createEnvironment({ name: trimmed, description });
      setShowCreate(false);
      setName("");
      setDescription("");
      setNotice("环境已创建");
      await loadData();
    } catch (err) {
      setActionError(getErrorMessage(err));
    } finally {
      setCreating(false);
    }
  }

  async function handleDelete() {
    if (!deleteTarget) {
      return;
    }
    setDeleting(true);
    setActionError("");
    setNotice("");
    try {
      await api.deleteEnvironment(deleteTarget.id);
      setDeleteTarget(null);
      setNotice("环境已删除");
      await loadData();
    } catch (err) {
      setActionError(getErrorMessage(err));
      setDeleteTarget(null);
    } finally {
      setDeleting(false);
    }
  }

  return (
    <div className="container">
      <header className="page-header">
        <div>
          <h1 className="page-title">智能体大脑协作平台</h1>
          <p className="page-subtitle">
            环境 / 会议先行模块：管理智能体角色，在环境中发起结构化会议，经人工确认后把待办转为开工任务。
          </p>
        </div>
        <div className="page-actions">
          <button
            type="button"
            className="btn btn-primary"
            onClick={() => {
              setShowCreate((prev) => !prev);
              setFormError("");
              setActionError("");
            }}
          >
            {showCreate ? "收起表单" : "新建环境"}
          </button>
        </div>
      </header>

      <div className="quick-links">
        <Link href="/agents" className="btn btn-secondary">
          Agent 库
        </Link>
        <Link href="/tasks" className="btn btn-secondary">
          开工任务
        </Link>
      </div>

      {actionError ? <Alert tone="error">{actionError}</Alert> : null}
      {notice ? <Alert tone="success">{notice}</Alert> : null}

      <section className="stats-grid" aria-label="概览">
        <div className="stat-card">
          <span className="stat-label">Agent 数量</span>
          <span className="stat-value">{agentCount}</span>
          <span className="stat-hint">可复用的智能体大脑角色</span>
        </div>
        <div className="stat-card">
          <span className="stat-label">环境数量</span>
          <span className="stat-value">{environments.length}</span>
          <span className="stat-hint">对应现实空间 / 场合</span>
        </div>
        <div className="stat-card">
          <span className="stat-label">待确认任务</span>
          <span className="stat-value">{pendingTaskCount}</span>
          <span className="stat-hint">PENDING_CONFIRM，确认前不会开工</span>
        </div>
        <div className="stat-card">
          <span className="stat-label">开工任务</span>
          <span className="stat-value">{openTaskCount}</span>
          <span className="stat-hint">OPEN，已确认开工</span>
        </div>
      </section>

      {showCreate ? (
        <form className="form-panel card" onSubmit={handleCreate}>
          <div className="section-head">
            <h2 className="section-title">新建环境</h2>
          </div>
          {formError ? <Alert tone="error">{formError}</Alert> : null}
          <div className="field">
            <label htmlFor="env-name">环境名称</label>
            <input
              id="env-name"
              className="input"
              value={name}
              onChange={(event) => setName(event.target.value)}
              placeholder="例如：产品周会"
              disabled={creating}
            />
          </div>
          <div className="field">
            <label htmlFor="env-description">描述（可选）</label>
            <textarea
              id="env-description"
              className="textarea"
              value={description}
              onChange={(event) => setDescription(event.target.value)}
              placeholder="描述该环境的用途或会议场景"
              disabled={creating}
              rows={2}
            />
          </div>
          <div className="form-actions">
            <button type="submit" className="btn btn-primary" disabled={creating}>
              {creating ? "创建中…" : "创建"}
            </button>
            <button
              type="button"
              className="btn btn-secondary"
              onClick={() => {
                setShowCreate(false);
                setFormError("");
              }}
              disabled={creating}
            >
              取消
            </button>
          </div>
        </form>
      ) : null}

      <section aria-label="环境列表">
        <div className="section-head">
          <h2 className="section-title">
            环境
            <span className="section-count">共 {environments.length} 个</span>
          </h2>
        </div>
        {loading ? (
          <LoadingBlock text="加载环境中…" />
        ) : loadError ? (
          <ErrorBlock
            text={loadError}
            onRetry={() => {
              void loadData();
            }}
          />
        ) : environments.length === 0 ? (
          <EmptyBlock>还没有环境，点击「新建环境」创建第一个环境。</EmptyBlock>
        ) : (
          <div className="env-grid">
            {environments.map(({ environment, memberCount, meetingCount }) => (
              <article key={environment.id} className="card env-card">
                <h3>{environment.name}</h3>
                <p className="env-desc">{environment.description || "暂无描述"}</p>
                <div className="env-meta">
                  <span className="badge badge-neutral">成员 {memberCount}</span>
                  <span className="badge badge-neutral">会议 {meetingCount}</span>
                </div>
                <div className="env-card-actions">
                  <Link
                    href={`/environments/${environment.id}`}
                    className="btn btn-primary btn-sm"
                  >
                    进入环境
                  </Link>
                  <button
                    type="button"
                    className="btn btn-danger btn-sm"
                    onClick={() => setDeleteTarget(environment)}
                  >
                    删除
                  </button>
                </div>
              </article>
            ))}
          </div>
        )}
      </section>

      {deleteTarget ? (
        <ConfirmDialog
          title="删除环境"
          message={`确认删除环境「${deleteTarget.name}」？其成员、会议、阶段、消息与待办将一并删除。`}
          confirmLabel="删除"
          busy={deleting}
          onCancel={() => setDeleteTarget(null)}
          onConfirm={() => {
            void handleDelete();
          }}
        />
      ) : null}
    </div>
  );
}
