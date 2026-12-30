"use client";

import Link from "next/link";
import { useEffect, useState } from "react";
import {
  MeetingStatus,
  type ConfirmPayload,
  type MeetingDetail,
  type UnresolvedIssue,
  type UnresolvedIssueStatus,
} from "@/lib/protocol";
import { ISSUE_STATUS_TEXT, PHASE_KEY_TEXT } from "@/lib/labels";
import { Alert } from "./Feedback";
import ActionItemEditor, { type EditableActionItem } from "./ActionItemEditor";

export interface SummaryPanelProps {
  meeting: MeetingDetail;
  submitting: boolean;
  submitError: string;
  onConfirm: (payload: ConfirmPayload) => void;
}

function splitLines(text: string): string[] {
  return text
    .split(/\r?\n/)
    .map((line) => line.trim())
    .filter((line) => line.length > 0);
}

function toEditableActionItems(
  items: MeetingDetail["actionItems"],
): EditableActionItem[] {
  return items.map((item) => ({
    id: item.id,
    title: item.title,
    description: item.description,
    assigneeAgentId: item.assigneeAgentId ?? "",
    priority: item.priority,
    status: item.status,
  }));
}

const ISSUE_STATUSES: readonly UnresolvedIssueStatus[] = ["open", "resolved"];

export default function SummaryPanel({
  meeting,
  submitting,
  submitError,
  onConfirm,
}: SummaryPanelProps) {
  const editable = meeting.status === MeetingStatus.AwaitingConfirmation;
  const confirmed = meeting.status === MeetingStatus.Confirmed;

  const [summary, setSummary] = useState(meeting.summary ?? "");
  const [keyPointsText, setKeyPointsText] = useState((meeting.keyPoints ?? []).join("\n"));
  const [decisionsText, setDecisionsText] = useState((meeting.decisions ?? []).join("\n"));
  const [issues, setIssues] = useState<UnresolvedIssue[]>(meeting.unresolvedIssues ?? []);
  const [actionItems, setActionItems] = useState<EditableActionItem[]>(() =>
    toEditableActionItems(meeting.actionItems ?? []),
  );

  useEffect(() => {
    setSummary(meeting.summary ?? "");
    setKeyPointsText((meeting.keyPoints ?? []).join("\n"));
    setDecisionsText((meeting.decisions ?? []).join("\n"));
    setIssues(meeting.unresolvedIssues ?? []);
    setActionItems(toEditableActionItems(meeting.actionItems ?? []));
  }, [
    meeting.id,
    meeting.status,
    meeting.summary,
    meeting.keyPoints,
    meeting.decisions,
    meeting.unresolvedIssues,
    meeting.actionItems,
  ]);

  function updateIssue(id: string, patch: Partial<UnresolvedIssue>) {
    setIssues((prev) => prev.map((issue) => (issue.id === id ? { ...issue, ...patch } : issue)));
  }

  function removeIssue(id: string) {
    setIssues((prev) => prev.filter((issue) => issue.id !== id));
  }

  function handleConfirm() {
    const payload: ConfirmPayload = {
      summary: summary.trim(),
      keyPoints: splitLines(keyPointsText),
      decisions: splitLines(decisionsText),
      unresolvedIssues: issues
        .map((issue) => ({ ...issue, text: issue.text.trim() }))
        .filter((issue) => issue.text.length > 0),
      actionItems: actionItems.map((item) => ({
        id: item.id,
        title: item.title.trim() || "待办事项",
        description: item.description.trim(),
        assigneeAgentId: item.assigneeAgentId,
        priority: item.priority,
      })),
    };
    onConfirm(payload);
  }

  const completionCheck = meeting.completionCheck ?? [];
  const keyPoints = meeting.keyPoints ?? [];
  const decisions = meeting.decisions ?? [];

  return (
    <section className="panel summary-panel" aria-label="总结与确认">
      {confirmed ? (
        <div className="confirmed-box">
          <div>
            <h3>已确认开工</h3>
            <p className="faint">本次会议的待办已确认为开工任务（OPEN），可在开工任务看板查看。</p>
          </div>
          <Link href="/tasks" className="btn btn-primary">
            查看开工任务
          </Link>
        </div>
      ) : null}

      <div className="summary-section">
        <h3>总结</h3>
        {editable ? (
          <textarea
            className="textarea"
            aria-label="总结"
            value={summary}
            onChange={(event) => setSummary(event.target.value)}
            rows={4}
          />
        ) : (
          <p className="readonly-text">{summary || "暂无总结"}</p>
        )}
      </div>

      <div className="summary-section">
        <h3>要点</h3>
        {editable ? (
          <>
            <textarea
              className="textarea"
              aria-label="要点"
              value={keyPointsText}
              onChange={(event) => setKeyPointsText(event.target.value)}
              rows={4}
            />
            <p className="field-hint">每行一条要点。</p>
          </>
        ) : keyPoints.length > 0 ? (
          <ul className="readonly-list">
            {keyPoints.map((point, index) => (
              <li key={`${index}-${point}`}>{point}</li>
            ))}
          </ul>
        ) : (
          <p className="faint">暂无要点</p>
        )}
      </div>

      <div className="summary-section">
        <h3>决议</h3>
        {editable ? (
          <>
            <textarea
              className="textarea"
              aria-label="决议"
              value={decisionsText}
              onChange={(event) => setDecisionsText(event.target.value)}
              rows={3}
            />
            <p className="field-hint">每行一条决议。</p>
          </>
        ) : decisions.length > 0 ? (
          <ul className="readonly-list">
            {decisions.map((decision, index) => (
              <li key={`${index}-${decision}`}>{decision}</li>
            ))}
          </ul>
        ) : (
          <p className="faint">暂无决议</p>
        )}
      </div>

      <div className="summary-section">
        <h3>未决问题</h3>
        {issues.length === 0 ? (
          <p className="faint">暂无未决问题。</p>
        ) : editable ? (
          <div className="issue-list">
            {issues.map((issue) => (
              <div key={issue.id} className="issue-row">
                <div className="issue-text">
                  <input
                    className="input"
                    aria-label="未决问题文本"
                    value={issue.text}
                    onChange={(event) => updateIssue(issue.id, { text: event.target.value })}
                  />
                  <div className="issue-meta">
                    <span className="badge badge-neutral">
                      阶段：{PHASE_KEY_TEXT[issue.phaseKey] ?? issue.phaseKey} {issue.phaseKey}
                    </span>
                  </div>
                </div>
                <select
                  className="select issue-status"
                  aria-label="未决问题状态"
                  value={issue.status}
                  onChange={(event) =>
                    updateIssue(issue.id, {
                      status: event.target.value as UnresolvedIssueStatus,
                    })
                  }
                >
                  {ISSUE_STATUSES.map((status) => (
                    <option key={status} value={status}>
                      {ISSUE_STATUS_TEXT[status]}
                    </option>
                  ))}
                </select>
                <button
                  type="button"
                  className="btn btn-danger btn-sm"
                  onClick={() => removeIssue(issue.id)}
                >
                  删除
                </button>
              </div>
            ))}
          </div>
        ) : (
          <div className="issue-list">
            {issues.map((issue) => (
              <div key={issue.id} className="issue-row">
                <span className="break-word">{issue.text}</span>
                <span className="badge badge-neutral">
                  {ISSUE_STATUS_TEXT[issue.status] ?? issue.status}
                </span>
                <span className="badge badge-neutral">
                  {PHASE_KEY_TEXT[issue.phaseKey] ?? issue.phaseKey}
                </span>
              </div>
            ))}
          </div>
        )}
      </div>

      <div className="summary-section">
        <h3>完成检查</h3>
        {completionCheck.length === 0 ? (
          <div className="empty-block">暂无完成检查项。</div>
        ) : (
          <div className="table-wrap">
            <table className="data-table">
              <thead>
                <tr>
                  <th>检查项</th>
                  <th>结果</th>
                  <th>说明</th>
                </tr>
              </thead>
              <tbody>
                {completionCheck.map((check, index) => (
                  <tr
                    key={`${index}-${check.item}`}
                    className={check.passed ? "" : "check-row-fail"}
                  >
                    <td className="break-word">{check.item}</td>
                    <td>
                      <span className={check.passed ? "check-pass" : "check-fail"}>
                        {check.passed ? "通过" : "未通过"}
                      </span>
                    </td>
                    <td className="break-word">{check.note || "—"}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
        <p className="confirm-note">完成检查未通过不影响确认开工，请人工判断处理。</p>
      </div>

      <div className="summary-section">
        <h3>{confirmed ? "开工任务清单" : "待办"}</h3>
        <ActionItemEditor
          items={actionItems}
          participants={meeting.participants ?? []}
          editable={editable}
          onChange={setActionItems}
          emptyText={
            confirmed
              ? "本次会议未保留开工任务。"
              : "本次会议未产出待办，可直接确认开工。"
          }
        />
      </div>

      {editable ? (
        <div>
          {submitError ? <Alert tone="error">{submitError}</Alert> : null}
          <div className="summary-actions">
            <button
              type="button"
              className="btn btn-primary"
              onClick={handleConfirm}
              disabled={submitting}
            >
              {submitting ? "提交中…" : "确认并开工"}
            </button>
            <span className="field-hint">
              确认后保留的待办将置为已开工（OPEN），删除的待办将不再保留。
            </span>
          </div>
        </div>
      ) : null}
    </section>
  );
}
