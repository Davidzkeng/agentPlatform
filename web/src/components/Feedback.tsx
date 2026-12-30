import type { ReactNode } from "react";

export function LoadingBlock({ text }: { text: string }) {
  return (
    <div className="loading-block" role="status" aria-live="polite">
      <span className="spinner" aria-hidden="true" />
      <span>{text}</span>
    </div>
  );
}

export function ErrorBlock({
  text,
  onRetry,
  retryLabel = "重试",
}: {
  text: string;
  onRetry?: () => void;
  retryLabel?: string;
}) {
  return (
    <div className="feedback-block feedback-error" role="alert">
      <span>{text}</span>
      {onRetry ? (
        <button type="button" className="btn btn-secondary btn-sm" onClick={onRetry}>
          {retryLabel}
        </button>
      ) : null}
    </div>
  );
}

export function EmptyBlock({ children }: { children: ReactNode }) {
  return <div className="empty-block">{children}</div>;
}

export function Alert({
  tone = "error",
  children,
}: {
  tone?: "error" | "success" | "info" | "warning";
  children: ReactNode;
}) {
  return (
    <div className={`alert alert-${tone}`} role={tone === "error" ? "alert" : "status"}>
      {children}
    </div>
  );
}
