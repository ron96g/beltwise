// The registered artifact renderers (ADR-0137 §1). A new dedicated renderer is added by registering it here; the
// generic schema-driven renderer covers every other structured type.

import { diagramSummary } from "./DiagramSummary";
import { PrReviewReportView } from "./PrReviewReport";
import { RetrospectiveDecisionDetail, RetrospectiveReportView, retrospectiveSummary } from "./RetrospectiveReport";
import { PlanTabs } from "./PlanTabs";
import { PlanView } from "./PlanView";
import { VerificationReportView, verificationSummary } from "./VerificationReport";
import { registerArtifactRenderer, registerArtifactSummary, registerDecisionDetail, registerStageView } from "./registry";
import { classificationSummary, planSummary, researchSummary, triageSummary, unitsSummary } from "./summaries";

registerArtifactRenderer("pr-review-report", PrReviewReportView);
registerArtifactRenderer("implementation-plan", PlanView);
registerArtifactRenderer("verification-report", VerificationReportView);
registerArtifactRenderer("retrospective-report", RetrospectiveReportView);

// Stage-card summaries (ADR-0139 §3); an unregistered type uses the generic summary.
registerArtifactSummary("classification", classificationSummary);
registerArtifactSummary("triage-decision", triageSummary);
registerArtifactSummary("research-notes", researchSummary);
registerArtifactSummary("implementation-plan", planSummary);
registerArtifactSummary("units-of-work", unitsSummary);
registerArtifactSummary("domain-model", diagramSummary);
registerArtifactSummary("verification-report", verificationSummary);
registerArtifactSummary("retrospective-report", retrospectiveSummary);

// A decision sheet's type-specific card body, read-only and in Action required (ADR-0196).
registerDecisionDetail("retrospective-report", RetrospectiveDecisionDetail);

// The plan stage reads as tabs.
registerStageView("implementation-plan", PlanTabs);

export { artifactRenderer, artifactSummarizer, decisionDetail, stageView } from "./registry";
