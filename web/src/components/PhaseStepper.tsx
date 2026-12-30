import type { MeetingPhase, PhaseKey } from "@/lib/protocol";
import { PHASE_KEY_TEXT } from "@/lib/labels";
import { PhaseStatusBadge } from "./Badge";

export interface PhaseStepperProps {
  phases: MeetingPhase[];
  currentPhaseKey: PhaseKey | "";
}

export default function PhaseStepper({ phases, currentPhaseKey }: PhaseStepperProps) {
  const ordered = [...phases].sort((a, b) => a.orderIndex - b.orderIndex);
  const current = currentPhaseKey
    ? ordered.find((phase) => phase.phaseKey === currentPhaseKey)
    : undefined;

  return (
    <div>
      <div className="stepper" aria-label="阶段进度">
        {ordered.map((phase, index) => {
          const isCurrent = currentPhaseKey !== "" && phase.phaseKey === currentPhaseKey;
          const classes = [
            "step",
            isCurrent ? "step-current" : "",
            phase.status === "DONE" ? "step-done" : "",
            phase.status === "SKIPPED" ? "step-skipped" : "",
          ]
            .filter(Boolean)
            .join(" ");
          return (
            <div key={phase.id} className={classes}>
              <div className="step-top">
                <span className="step-index" aria-hidden="true">
                  {index + 1}
                </span>
                <span>
                  <span className="step-name">{phase.phaseName}</span>
                  <span className="step-key">
                    {" "}
                    {phase.phaseKey} · {PHASE_KEY_TEXT[phase.phaseKey] ?? phase.phaseKey}
                  </span>
                </span>
              </div>
              <div className="step-badges">
                <PhaseStatusBadge status={phase.status} />
                {isCurrent ? <span className="badge badge-accent">当前阶段</span> : null}
              </div>
              <span className="step-goal" title={phase.goal}>
                {phase.goal || "—"}
              </span>
            </div>
          );
        })}
      </div>
      <div className="phase-goal-bar">
        {current ? (
          <>
            <strong>当前阶段目标：</strong>
            <span>
              {current.phaseName}（{current.phaseKey}）— {current.goal || "—"}
            </span>
          </>
        ) : (
          <>
            <strong>当前阶段目标：</strong>
            <span>尚未开始，将按 frame → propose → challenge → converge 依次推进。</span>
          </>
        )}
      </div>
    </div>
  );
}
