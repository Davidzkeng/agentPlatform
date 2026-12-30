"use client";

import type {
  ActionItemStatus,
  MeetingParticipant,
  Priority,
} from "@/lib/protocol";
import { PRIORITY_TEXT } from "@/lib/labels";
import { ActionItemStatusBadge, PriorityBadge } from "./Badge";

export interface EditableActionItem {
  id: string;
  title: string;
  description: string;
  assigneeAgentId: string;
  priority: Priority;
  status?: ActionItemStatus;
}

export interface ActionItemEditorProps {
  items: EditableActionItem[];
  participants: MeetingParticipant[];
  editable: boolean;
  onChange: (items: EditableActionItem[]) => void;
  emptyText?: string;
}

const PRIORITIES: readonly Priority[] = ["high", "medium", "low"];

export default function ActionItemEditor({
  items,
  participants,
  editable,
  onChange,
  emptyText = "本次会议未产出待办，可直接确认开工。",
}: ActionItemEditorProps) {
  const assignable = participants.filter((participant) => participant.agentId.trim() !== "");

  function updateItem(id: string, patch: Partial<EditableActionItem>) {
    onChange(items.map((item) => (item.id === id ? { ...item, ...patch } : item)));
  }

  function removeItem(id: string) {
    onChange(items.filter((item) => item.id !== id));
  }

  if (items.length === 0) {
    return <div className="empty-block">{emptyText}</div>;
  }

  return (
    <div className="table-wrap">
      <table className="data-table">
        <thead>
          <tr>
            <th>标题</th>
            <th>描述</th>
            <th>负责人</th>
            <th>优先级</th>
            {!editable ? <th>状态</th> : null}
            {editable ? <th>操作</th> : null}
          </tr>
        </thead>
        <tbody>
          {items.map((item) => {
            const hasCurrentOption =
              item.assigneeAgentId === "" ||
              assignable.some((participant) => participant.agentId === item.assigneeAgentId);
            return (
              <tr key={item.id}>
                <td>
                  {editable ? (
                    <input
                      className="input"
                      aria-label="待办标题"
                      value={item.title}
                      onChange={(event) => updateItem(item.id, { title: event.target.value })}
                    />
                  ) : (
                    <span className="break-word">{item.title || "—"}</span>
                  )}
                </td>
                <td>
                  {editable ? (
                    <textarea
                      className="textarea"
                      aria-label="待办描述"
                      value={item.description}
                      onChange={(event) =>
                        updateItem(item.id, { description: event.target.value })
                      }
                      rows={2}
                    />
                  ) : (
                    <span className="break-word">{item.description || "—"}</span>
                  )}
                </td>
                <td>
                  {editable ? (
                    <select
                      className="select"
                      aria-label="待办负责人"
                      value={item.assigneeAgentId}
                      onChange={(event) =>
                        updateItem(item.id, { assigneeAgentId: event.target.value })
                      }
                    >
                      <option value="">未分配</option>
                      {assignable.map((participant) => (
                        <option key={participant.id} value={participant.agentId}>
                          {participant.name}（{participant.role}）
                        </option>
                      ))}
                      {!hasCurrentOption ? (
                        <option value={item.assigneeAgentId}>当前负责人（不可用）</option>
                      ) : null}
                    </select>
                  ) : (
                    <span className="break-word">
                      {item.assigneeAgentId
                        ? assignable.find((p) => p.agentId === item.assigneeAgentId)?.name ??
                          "未分配"
                        : "未分配"}
                    </span>
                  )}
                </td>
                <td>
                  {editable ? (
                    <select
                      className="select"
                      aria-label="待办优先级"
                      value={item.priority}
                      onChange={(event) =>
                        updateItem(item.id, { priority: event.target.value as Priority })
                      }
                    >
                      {PRIORITIES.map((priority) => (
                        <option key={priority} value={priority}>
                          {PRIORITY_TEXT[priority]} {priority}
                        </option>
                      ))}
                    </select>
                  ) : (
                    <PriorityBadge priority={item.priority} />
                  )}
                </td>
                {!editable ? (
                  <td>
                    {item.status ? <ActionItemStatusBadge status={item.status} /> : "—"}
                  </td>
                ) : null}
                {editable ? (
                  <td className="col-actions">
                    <button
                      type="button"
                      className="btn btn-danger btn-sm"
                      onClick={() => removeItem(item.id)}
                    >
                      删除
                    </button>
                  </td>
                ) : null}
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}
