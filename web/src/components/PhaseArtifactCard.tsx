import type { MeetingPhase } from "@/lib/protocol";
import { Badge } from "./Badge";

function TextList({ items }: { items: string[] }) {
  if (!items || items.length === 0) {
    return <p className="faint">暂无</p>;
  }
  return (
    <ul>
      {items.map((item, index) => (
        <li key={`${index}-${item}`}>{item}</li>
      ))}
    </ul>
  );
}

export default function PhaseArtifactCard({ phase }: { phase: MeetingPhase }) {
  const artifact = phase.artifact;
  if (!artifact) {
    return <div className="artifact-placeholder">该阶段暂无阶段产物。</div>;
  }
  const keyFindings = artifact.keyFindings ?? [];
  const decisions = artifact.decisions ?? [];
  const unresolvedIssues = artifact.unresolvedIssues ?? [];
  const failed = Boolean(artifact.error);

  return (
    <div className={`artifact-card${failed ? " artifact-error" : ""}`}>
      <div className="artifact-head">
        <span className="artifact-title">阶段产物</span>
        <Badge tone="accent">{phase.phaseName}</Badge>
        <Badge tone="neutral">{phase.phaseKey}</Badge>
      </div>
      {failed ? (
        <div className="alert alert-warning">
          阶段产物生成失败，已使用空产物{artifact.error ? `（${artifact.error}）` : ""}
        </div>
      ) : null}
      <div className="artifact-section">
        <h4>小结</h4>
        <p>{artifact.summary || "暂无"}</p>
      </div>
      <div className="artifact-section">
        <h4>关键发现</h4>
        <TextList items={keyFindings} />
      </div>
      <div className="artifact-section">
        <h4>决议</h4>
        <TextList items={decisions} />
      </div>
      <div className="artifact-section">
        <h4>未决问题</h4>
        <TextList items={unresolvedIssues} />
      </div>
    </div>
  );
}
