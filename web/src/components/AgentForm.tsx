"use client";

import { useEffect, useMemo, useState, type FormEvent, type ReactNode } from "react";
import type {
  Agent,
  AgentRequest,
  ConfigField,
  ToolPreset,
  ToolTypeDescriptor,
} from "@/lib/protocol";
import { toolTypeLabel } from "@/lib/labels";
import { Alert } from "./Feedback";

export interface AgentFormProps {
  initial?: Agent | null;
  toolTypes: ToolTypeDescriptor[];
  toolTypesLoading?: boolean;
  toolTypesError?: string;
  submitting: boolean;
  error: string;
  onSubmit: (req: AgentRequest) => void;
  onCancel: () => void;
}

type DraftValue = string | boolean;
type ConfigDraft = Record<string, DraftValue>;

function valueToDraft(field: ConfigField, value: unknown): DraftValue {
  if (field.kind === "boolean") {
    return value === true || value === "true";
  }
  if (value === undefined || value === null) {
    return "";
  }
  if (field.kind === "json") {
    try {
      const text = JSON.stringify(value, null, 2);
      return text ?? "";
    } catch {
      return "";
    }
  }
  if (typeof value === "string") {
    return value;
  }
  if (typeof value === "number" || typeof value === "boolean") {
    return String(value);
  }
  try {
    return JSON.stringify(value, null, 2) ?? "";
  } catch {
    return "";
  }
}

// 按 descriptor 声明字段生成编辑草稿：rawConfig 优先，其次 defaultConfig / field.default。
function buildDraft(
  descriptor: ToolTypeDescriptor,
  rawConfig: Record<string, unknown>,
): ConfigDraft {
  const draft: ConfigDraft = {};
  for (const field of descriptor.configFields) {
    if (
      Object.prototype.hasOwnProperty.call(rawConfig, field.key) &&
      rawConfig[field.key] !== undefined &&
      rawConfig[field.key] !== null
    ) {
      draft[field.key] = valueToDraft(field, rawConfig[field.key]);
      continue;
    }
    if (
      Object.prototype.hasOwnProperty.call(descriptor.defaultConfig, field.key) &&
      descriptor.defaultConfig[field.key] !== undefined &&
      descriptor.defaultConfig[field.key] !== null
    ) {
      draft[field.key] = valueToDraft(field, descriptor.defaultConfig[field.key]);
      continue;
    }
    if (field.default !== undefined && field.default !== null) {
      draft[field.key] = valueToDraft(field, field.default);
      continue;
    }
    draft[field.key] = field.kind === "boolean" ? false : "";
  }
  return draft;
}

function formatDefaultValue(value: unknown): string {
  if (value === undefined || value === null) {
    return "";
  }
  if (typeof value === "string") {
    return value;
  }
  if (typeof value === "number" || typeof value === "boolean") {
    return String(value);
  }
  try {
    return JSON.stringify(value);
  } catch {
    return "";
  }
}

export default function AgentForm({
  initial,
  toolTypes,
  toolTypesLoading = false,
  toolTypesError = "",
  submitting,
  error,
  onSubmit,
  onCancel,
}: AgentFormProps) {
  const initialToolType = initial?.toolType?.trim() || "llm";
  const initialDescriptor =
    toolTypes.find((item) => item.type === initialToolType) ?? null;

  const [name, setName] = useState(initial?.name ?? "");
  const [role, setRole] = useState(initial?.role ?? "");
  const [responsibilities, setResponsibilities] = useState(
    initial?.responsibilities ?? "",
  );
  const [systemPrompt, setSystemPrompt] = useState(initial?.systemPrompt ?? "");
  const [model, setModel] = useState(initial?.model ?? "");
  const [temperature, setTemperature] = useState(
    initial && initial.temperature > 0 ? String(initial.temperature) : "",
  );
  const [toolType, setToolType] = useState(initialToolType);
  const [configDraft, setConfigDraft] = useState<ConfigDraft>(() =>
    initialDescriptor
      ? buildDraft(
          initialDescriptor,
          initial ? initial.toolConfig ?? {} : initialDescriptor.defaultConfig,
        )
      : {},
  );
  const [draftType, setDraftType] = useState<string | null>(
    initialDescriptor ? initialDescriptor.type : null,
  );
  const [validationError, setValidationError] = useState("");
  const [fieldErrors, setFieldErrors] = useState<Record<string, string>>({});

  const descriptor = useMemo(
    () => toolTypes.find((item) => item.type === toolType) ?? null,
    [toolTypes, toolType],
  );

  // toolTypes 异步到达或当前类型描述符变化时，按初始配置/默认配置初始化草稿。
  useEffect(() => {
    if (!descriptor || draftType === descriptor.type) {
      return;
    }
    const sourceConfig =
      initial && toolType === initialToolType
        ? initial.toolConfig ?? {}
        : descriptor.defaultConfig;
    setConfigDraft(buildDraft(descriptor, sourceConfig));
    setDraftType(descriptor.type);
  }, [descriptor, draftType, initial, initialToolType, toolType]);

  const toolTypeOptions = useMemo(() => {
    const options = toolTypes.map((item) => ({
      type: item.type,
      label: item.label.trim() || toolTypeLabel(item.type, toolTypes),
    }));
    if (!options.some((item) => item.type === toolType)) {
      options.push({
        type: toolType,
        label: toolTypeLabel(toolType, toolTypes),
      });
    }
    return options;
  }, [toolTypes, toolType]);

  function updateField(key: string, value: DraftValue) {
    setConfigDraft((prev) => ({ ...prev, [key]: value }));
    setFieldErrors((prev) => {
      if (!(key in prev)) {
        return prev;
      }
      const next = { ...prev };
      delete next[key];
      return next;
    });
  }

  function handleToolTypeChange(nextType: string) {
    setToolType(nextType);
    setValidationError("");
    setFieldErrors({});
    const nextDescriptor =
      toolTypes.find((item) => item.type === nextType) ?? null;
    if (nextDescriptor) {
      setConfigDraft(buildDraft(nextDescriptor, nextDescriptor.defaultConfig));
      setDraftType(nextDescriptor.type);
    } else {
      setConfigDraft({});
      setDraftType(null);
    }
  }

  function applyPreset(preset: ToolPreset) {
    if (!descriptor) {
      return;
    }
    setConfigDraft(buildDraft(descriptor, preset.config));
    setValidationError("");
    setFieldErrors({});
  }

  function buildToolConfig(): {
    config: Record<string, unknown>;
    errors: Record<string, string>;
  } {
    const errors: Record<string, string> = {};
    if (toolType === "llm") {
      return { config: {}, errors };
    }
    if (!descriptor) {
      // 描述符不可用时，编辑已有 Agent 保留原配置，避免误清空。
      if (initial && toolType === initialToolType) {
        return { config: { ...(initial.toolConfig ?? {}) }, errors };
      }
      return { config: {}, errors };
    }
    const config: Record<string, unknown> = {};
    for (const field of descriptor.configFields) {
      if (!field.key) {
        continue;
      }
      const draftValue = configDraft[field.key];
      if (field.kind === "boolean") {
        config[field.key] = draftValue === true;
        continue;
      }
      const text = typeof draftValue === "string" ? draftValue : "";
      const trimmed = text.trim();
      if (!trimmed) {
        if (field.required) {
          errors[field.key] =
            field.kind === "json"
              ? `请填写${field.label}（需为合法 JSON）`
              : `请填写${field.label}`;
        }
        continue;
      }
      if (field.kind === "json") {
        try {
          config[field.key] = JSON.parse(trimmed) as unknown;
        } catch {
          errors[field.key] = `${field.label}：需为合法 JSON`;
        }
        continue;
      }
      if (field.kind === "number") {
        const parsed = Number(trimmed);
        if (!Number.isFinite(parsed)) {
          errors[field.key] = `${field.label}需为数字`;
          continue;
        }
        config[field.key] = parsed;
        continue;
      }
      // string / text / select 及未知 kind 按字符串提交。
      config[field.key] = text;
    }
    return { config, errors };
  }

  function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setFieldErrors({});
    const trimmedName = name.trim();
    const trimmedRole = role.trim();
    if (!trimmedName || !trimmedRole) {
      setValidationError("请填写名称与角色");
      return;
    }
    let temperatureValue: number | undefined;
    if (temperature.trim() !== "") {
      const parsed = Number(temperature.trim());
      if (!Number.isFinite(parsed) || parsed < 0 || parsed > 2) {
        setValidationError("温度需为数字");
        return;
      }
      temperatureValue = parsed;
    }
    const { config: toolConfig, errors: toolErrors } = buildToolConfig();
    const errorKeys = Object.keys(toolErrors);
    if (errorKeys.length > 0) {
      setFieldErrors(toolErrors);
      setValidationError(toolErrors[errorKeys[0]]);
      return;
    }
    setValidationError("");
    const req: AgentRequest = {
      name: trimmedName,
      role: trimmedRole,
      responsibilities,
      systemPrompt,
      toolType,
      toolConfig,
    };
    const trimmedModel = model.trim();
    if (trimmedModel) {
      req.model = trimmedModel;
    }
    if (temperatureValue !== undefined) {
      req.temperature = temperatureValue;
    }
    onSubmit(req);
  }

  function renderConfigField(field: ConfigField): ReactNode {
    const inputId = `agent-tool-config-${field.key}`;
    const draftValue = configDraft[field.key];
    const fieldError = fieldErrors[field.key];
    const defaultText = formatDefaultValue(field.default);
    const hintParts: string[] = [];
    if (field.help) {
      hintParts.push(field.help);
    }
    if (defaultText) {
      hintParts.push(`默认：${defaultText}`);
    }
    const hint = hintParts.join(" ");
    const placeholder =
      field.placeholder ?? (defaultText ? `默认：${defaultText}` : "");
    const labelText = `${field.label}${field.required ? " *" : ""}`;
    const hintNode = hint ? <span className="field-hint">{hint}</span> : null;
    const errorNode = fieldError ? (
      <span className="field-error" role="alert">
        {fieldError}
      </span>
    ) : null;

    if (field.kind === "boolean") {
      return (
        <div className="field" key={field.key}>
          <label className="checkbox-field" htmlFor={inputId}>
            <input
              id={inputId}
              type="checkbox"
              checked={draftValue === true}
              onChange={(event) => updateField(field.key, event.target.checked)}
              disabled={submitting}
            />
            <span>{labelText}</span>
          </label>
          {hintNode}
          {errorNode}
        </div>
      );
    }

    const textValue = typeof draftValue === "string" ? draftValue : "";
    let control: ReactNode;
    if (field.kind === "select") {
      const optionValues = field.options ?? [];
      const options =
        textValue && !optionValues.includes(textValue)
          ? [...optionValues, textValue]
          : optionValues;
      control = (
        <select
          id={inputId}
          className="select"
          value={textValue}
          onChange={(event) => updateField(field.key, event.target.value)}
          disabled={submitting}
        >
          {options.length === 0 ? <option value="">（无选项）</option> : null}
          {options.map((option) => (
            <option key={option} value={option}>
              {option}
            </option>
          ))}
        </select>
      );
    } else if (field.kind === "text") {
      control = (
        <textarea
          id={inputId}
          className="textarea"
          rows={3}
          value={textValue}
          onChange={(event) => updateField(field.key, event.target.value)}
          placeholder={placeholder}
          disabled={submitting}
        />
      );
    } else if (field.kind === "json") {
      control = (
        <textarea
          id={inputId}
          className="textarea textarea-json"
          rows={4}
          value={textValue}
          onChange={(event) => updateField(field.key, event.target.value)}
          placeholder={placeholder}
          disabled={submitting}
          spellCheck={false}
        />
      );
    } else if (field.kind === "number") {
      control = (
        <input
          id={inputId}
          className="input"
          type="number"
          step="any"
          value={textValue}
          onChange={(event) => updateField(field.key, event.target.value)}
          placeholder={placeholder}
          disabled={submitting}
        />
      );
    } else {
      control = (
        <input
          id={inputId}
          className="input"
          type="text"
          value={textValue}
          onChange={(event) => updateField(field.key, event.target.value)}
          placeholder={placeholder}
          disabled={submitting}
        />
      );
    }

    return (
      <div className="field" key={field.key}>
        <label htmlFor={inputId}>{labelText}</label>
        {control}
        {hintNode}
        {errorNode}
      </div>
    );
  }

  const currentTypeDescription = descriptor?.description ?? "";

  return (
    <form className="form-panel card" onSubmit={handleSubmit}>
      <div className="section-head">
        <h2 className="section-title">{initial ? "编辑 Agent" : "新建 Agent"}</h2>
      </div>
      {validationError ? <Alert tone="error">{validationError}</Alert> : null}
      {error ? <Alert tone="error">{error}</Alert> : null}
      <div className="form-grid">
        <div className="field">
          <label htmlFor="agent-name">名称</label>
          <input
            id="agent-name"
            className="input"
            value={name}
            onChange={(event) => setName(event.target.value)}
            placeholder="例如：项目经理"
            disabled={submitting}
            required
          />
        </div>
        <div className="field">
          <label htmlFor="agent-role">角色</label>
          <input
            id="agent-role"
            className="input"
            value={role}
            onChange={(event) => setRole(event.target.value)}
            placeholder="例如：主持人/项目经理"
            disabled={submitting}
            required
          />
        </div>
      </div>
      <div className="field mt-12">
        <label htmlFor="agent-responsibilities">分工/职责</label>
        <textarea
          id="agent-responsibilities"
          className="textarea"
          value={responsibilities}
          onChange={(event) => setResponsibilities(event.target.value)}
          placeholder="描述该 Agent 在团队中的分工与职责"
          disabled={submitting}
        />
      </div>
      <div className="field">
        <label htmlFor="agent-prompt">System Prompt</label>
        <textarea
          id="agent-prompt"
          className="textarea"
          value={systemPrompt}
          onChange={(event) => setSystemPrompt(event.target.value)}
          placeholder="该 Agent 的系统提示词"
          disabled={submitting}
          rows={4}
        />
      </div>
      <div className="form-grid">
        <div className="field">
          <label htmlFor="agent-model">模型（可选）</label>
          <input
            id="agent-model"
            className="input"
            value={model}
            onChange={(event) => setModel(event.target.value)}
            placeholder="例如：gpt-4o-mini"
            disabled={submitting}
          />
          {toolType === "llm" ? (
            <span className="field-hint">
              平台模型工具沿用此处的模型与温度顶层配置。
            </span>
          ) : null}
        </div>
        <div className="field">
          <label htmlFor="agent-temperature">温度（可选）</label>
          <input
            id="agent-temperature"
            className="input"
            value={temperature}
            onChange={(event) => setTemperature(event.target.value)}
            placeholder="0–2，例如 0.7"
            inputMode="decimal"
            disabled={submitting}
          />
          <span className="field-hint">留空使用服务端默认值。</span>
        </div>
      </div>

      <section className="tool-section" aria-label="工具类型与配置">
        <div className="section-head">
          <h3 className="section-title">工具类型与配置</h3>
        </div>
        {toolTypesError ? (
          <Alert tone="warning">
            工具类型加载失败：{toolTypesError}。仍可编辑基本信息；未加载描述符的工具类型保存时将沿用原有配置。
          </Alert>
        ) : null}
        <div className="field">
          <label htmlFor="agent-tool-type">工具类型</label>
          <select
            id="agent-tool-type"
            className="select"
            value={toolType}
            onChange={(event) => handleToolTypeChange(event.target.value)}
            disabled={submitting}
          >
            {toolTypeOptions.map((option) => (
              <option key={option.type} value={option.type}>
                {option.label}（{option.type}）
              </option>
            ))}
          </select>
          {currentTypeDescription ? (
            <span className="field-hint">{currentTypeDescription}</span>
          ) : null}
          {toolTypesLoading ? (
            <span className="field-hint">正在加载工具类型…</span>
          ) : null}
        </div>

        {toolType === "cli" ? (
          <Alert tone="warning">
            CLI 工具会在服务端直接执行本机命令，请确认命令、参数与工作目录可信；arg
            模式下 args 必须包含 {"{{prompt}}"} 占位符。
          </Alert>
        ) : null}
        {toolType === "http" || toolType === "remote" ? (
          <Alert tone="warning">
            apiKeyEnv 请填写环境变量名（如 LLM_API_KEY），不要填写明文密钥。
          </Alert>
        ) : null}
        {toolType === "llm" ? (
          <Alert tone="info">
            平台模型工具沿用 Agent
            顶层的模型与温度配置，无需额外工具配置（保存为 {"{}"}）。
          </Alert>
        ) : null}

        {descriptor ? (
          <>
            {descriptor.presets.length > 0 ? (
              <div className="field">
                <span className="field-label">快速预设</span>
                <div className="preset-list">
                  {descriptor.presets.map((preset) => (
                    <button
                      key={preset.name}
                      type="button"
                      className="preset-card"
                      onClick={() => applyPreset(preset)}
                      disabled={submitting}
                    >
                      <span className="preset-name">{preset.name}</span>
                      {preset.description ? (
                        <span className="preset-desc">{preset.description}</span>
                      ) : null}
                    </button>
                  ))}
                </div>
                <span className="field-hint">
                  点击预设会覆盖当前工具配置，可再按需调整字段。
                </span>
              </div>
            ) : null}
            {descriptor.configFields.length > 0 ? (
              <div className="form-grid">
                {descriptor.configFields.map(renderConfigField)}
              </div>
            ) : null}
          </>
        ) : toolType !== "llm" ? (
          <span className="field-hint">
            未找到工具类型「{toolType}」的描述，保存时将保留原有配置。
          </span>
        ) : null}
      </section>

      <div className="form-actions">
        <button type="submit" className="btn btn-primary" disabled={submitting}>
          {submitting ? "保存中…" : "保存"}
        </button>
        <button
          type="button"
          className="btn btn-secondary"
          onClick={onCancel}
          disabled={submitting}
        >
          取消
        </button>
      </div>
    </form>
  );
}
