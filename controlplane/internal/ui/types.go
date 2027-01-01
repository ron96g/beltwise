package ui

// The UI API's JSON payloads (ADR-0105 §1). They are read-only projections of the resources, so a change to the
// cluster schema never silently changes what the dashboard renders.

import (
	"encoding/json"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/decisions"
)

// RefSummary is a LocalRef projection: just the referenced name, enough for the console to label a reference.
type RefSummary struct {
	Name string `json:"name"`
}

// BrowsableKind is one CRD the console can browse (ADR-0130 §2): its kind, its resource plural, its scope
// (runtime|definition|integration) and how many exist in the namespace.
type BrowsableKind struct {
	Kind   string `json:"kind"`
	Plural string `json:"plural"`
	Scope  string `json:"scope"`
	Count  int    `json:"count"`
}

// ExternalRefSummary is a synced item's reference in its Source (e.g. an issue's id and url on its forge).
type ExternalRefSummary struct {
	ID  string `json:"id"`
	URL string `json:"url,omitempty"`
}

// ItemSummary is one item's row in the dashboard: the list row and the detail header.
type ItemSummary struct {
	Name        string                  `json:"name"`
	Namespace   string                  `json:"namespace"`
	Title       string                  `json:"title"`
	Description string                  `json:"description,omitempty"`
	Context     string                  `json:"context,omitempty"`
	Phase       factoryv1.WorkItemPhase `json:"phase"`
	Stage       string                  `json:"stage"`
	Round       int32                   `json:"round"`
	Message     string                  `json:"message"`
	// LastOutcome is the outcome the previous stage reported, used by a decision gate to route.
	LastOutcome string `json:"lastOutcome,omitempty"`
	// SourceRef names the Source the item came from; ExternalRef is its reference in that source, when synced.
	SourceRef      *RefSummary         `json:"sourceRef,omitempty"`
	ExternalRef    *ExternalRefSummary `json:"externalRef,omitempty"`
	RepositoryRefs []RefSummary        `json:"repositoryRefs,omitempty"`
	// WorkflowRef names the Workflow that drives the item, so the items list can show a Workflow column.
	WorkflowRef *RefSummary `json:"workflowRef,omitempty"`
	// Revision is the pinned revision; Upstream what the source last reported; Outdated whether the source moved on
	// (its latest revision differs from the pinned one, ADR-0141).
	Revision string                   `json:"revision,omitempty"`
	Upstream *factoryv1.UpstreamState `json:"upstream,omitempty"`
	Outdated bool                     `json:"outdated,omitempty"`
	// AutoRebase: an outdated item's repositories opt in to the automatic re-review (ADR-0211); detail only.
	AutoRebase bool `json:"autoRebase,omitempty"`
	// PullRequest is the pull request the item opened and waits on for feedback (ADR-0161).
	PullRequest *factoryv1.PullRequestStatus `json:"pullRequest,omitempty"`
	// CreatedAt is when the item was created (RFC 3339), so the console can show a relative time.
	CreatedAt string `json:"createdAt,omitempty"`
	// UpdatedAt is when the item's status last changed (RFC 3339; creation time when never), the board's order (ADR-0212).
	UpdatedAt string `json:"updatedAt,omitempty"`
	// LastCheck is the check the last check gate ran and its result, the evidence behind the routing decision.
	LastCheck *factoryv1.CheckSummary `json:"lastCheck,omitempty"`
	// WorkflowPhase is the phase of the item's current stage in its workflow (the board's neutral badge, ADR-0194);
	// derived, omitted when the workflow or the stage is unknown.
	WorkflowPhase string `json:"workflowPhase,omitempty"`
	// Owner is the one accountable human (ADR-0220 §2); absent until an authorized human claims the item.
	Owner *factoryv1.PrincipalSnapshot `json:"owner,omitempty"`
	// OwnerHistory is the audited history of ownership changes, oldest first (ADR-0220 §2).
	OwnerHistory []factoryv1.OwnershipChange `json:"ownerHistory,omitempty"`
}

// RunResultSummary is a run's structured outcome, taken from the (untrusted) finish payload the controller validated.
type RunResultSummary struct {
	Outcome   string   `json:"outcome,omitempty"`
	Summary   string   `json:"summary,omitempty"`
	Questions []string `json:"questions,omitempty"`
}

// RunSummary is one AgentRun of the item. Its name is what the UI views a transcript for.
type RunSummary struct {
	Name     string             `json:"name"`
	Phase    factoryv1.RunPhase `json:"phase"`
	Stage    string             `json:"stage"`
	Step     string             `json:"step"`
	AgentRef *RefSummary        `json:"agentRef,omitempty"`
	Message  string             `json:"message,omitempty"`
	Result   *RunResultSummary  `json:"result,omitempty"`
	// CreatedAt is when the run was created (RFC 3339), so the console can show a relative time.
	CreatedAt string `json:"createdAt,omitempty"`
	ExportRef string `json:"exportRef,omitempty"`
	// Inputs and Outputs are the artifact types the run declares, so the stage drawer and the run inspector show them.
	Inputs  []string `json:"inputs,omitempty"`
	Outputs []string `json:"outputs,omitempty"`
	// InputArtifacts name the artifacts delivered as the run's inputs (ADR-0175).
	InputArtifacts []string `json:"inputArtifacts,omitempty"`
	// Unit is the Unit the run implements (ADR-0114); empty for a stage-level run.
	Unit string `json:"unit,omitempty"`
	// AskAbout names the run a console ask asks about, and Question is the ask's question (ADR-0140 §1).
	AskAbout string `json:"askAbout,omitempty"`
	Question string `json:"question,omitempty"`
	// Superseded marks a run a restart superseded (ADR-0133): history, ignored by the engine.
	Superseded bool `json:"superseded,omitempty"`
	// Change is what the run's export changed: counts and paths, never content (ADR-0153).
	Change *ChangeSummary `json:"change,omitempty"`
	// Attempt is a Unit run's attempt number when it is a retry (ADR-0156).
	Attempt int `json:"attempt,omitempty"`
	// Round is the stage visit the run belongs to (its round label).
	Round string `json:"round,omitempty"`
	// Branch is the fan-out branch the run belongs to (ADR-0170); empty for an ordinary run.
	Branch string `json:"branch,omitempty"`
	// BranchFamily is the model family an each-family fan-out pinned the branch run to (ADR-0207).
	BranchFamily string `json:"branchFamily,omitempty"`
	// Isolation is the isolation the run's sandbox got (ADR-0198 §4); nil when not recorded.
	Isolation *IsolationSummary `json:"isolation,omitempty"`
}

// IsolationSummary is a run's effective isolation: its class and the RuntimeClass its pod ran under.
type IsolationSummary struct {
	Class        string `json:"class"`
	RuntimeClass string `json:"runtimeClass,omitempty"`
}

// CheckSummary is one CheckRun of the item and its evidence.
type CheckSummary struct {
	Name    string                  `json:"name"`
	Phase   factoryv1.CheckRunPhase `json:"phase"`
	Check   string                  `json:"check"`
	Commit  string                  `json:"commit"`
	Result  factoryv1.CheckResult   `json:"result,omitempty"`
	Message string                  `json:"message,omitempty"`
	// Stage is the workflow stage the check ran for, derived from the run whose export it verifies (empty when unknown).
	Stage string `json:"stage,omitempty"`
	// ExitCode and Log are the captured evidence (ADR-0103 §4): the command's exit code and its clipped output.
	ExitCode int    `json:"exitCode,omitempty"`
	Log      string `json:"log,omitempty"`
	// Superseded marks a check a restart superseded (ADR-0133).
	Superseded bool `json:"superseded,omitempty"`
	// Scope is the module scope a scoped check ran with (ADR-0155).
	Scope *ScopeSummary `json:"scope,omitempty"`
}

// WorkspaceSummary is one pinned code state of the item.
type WorkspaceSummary struct {
	Name       string                   `json:"name"`
	Phase      factoryv1.WorkspacePhase `json:"phase"`
	Repository string                   `json:"repository"`
	BaseCommit string                   `json:"baseCommit,omitempty"`
	Message    string                   `json:"message,omitempty"`
}

// ArtifactSummary is one typed artifact of the item (a phase's output, ADR-0113). Superseded artifacts are omitted.
type ArtifactSummary struct {
	Name   string `json:"name"`
	Stage  string `json:"stage"`
	Type   string `json:"type"`
	Format string `json:"format"`
	// Content is the artifact body; the phase view renders it (Markdown as prose, JSON/YAML as a code block).
	Content string `json:"content"`
	// ProducedBy names the AgentRun that produced the artifact, when a run did.
	ProducedBy *RefSummary `json:"producedBy,omitempty"`
	// CreatedAt is when the artifact was recorded (RFC 3339), so the phase view can pick the latest.
	CreatedAt string `json:"createdAt,omitempty"`
}

// ApprovalSummary is a durable human decision at a gate.
type ApprovalSummary struct {
	Name      string `json:"name"`
	Phase     string `json:"phase"`
	Stage     string `json:"stage"`
	Decision  string `json:"decision,omitempty"`
	DecidedBy string `json:"decidedBy,omitempty"`
	// Criteria are the gate's review criteria, shown to the approver (ADR-0117 §5).
	Criteria []string `json:"criteria,omitempty"`
	// Approvers are the roles that may decide.
	Approvers []string `json:"approvers,omitempty"`
	// Superseded marks an approval a restart superseded (ADR-0133): it can no longer be acted on.
	Superseded bool `json:"superseded,omitempty"`
	// Comment is the human's reason; CheckedCriteria the criteria they ticked (ADR-0135).
	Comment         string   `json:"comment,omitempty"`
	CheckedCriteria []string `json:"checkedCriteria,omitempty"`
	CreatedAt       string   `json:"createdAt,omitempty"`
	// PolicyRefs are the approval's effective approval policies; Policy the one that approved (enforce) or would have
	// (dry-run); Policies every evaluated policy with its reasons (ADR-0180).
	PolicyRefs      []string                         `json:"policyRefs,omitempty"`
	PolicyEvaluated bool                             `json:"policyEvaluated,omitempty"`
	PolicyWaiting   string                           `json:"policyWaiting,omitempty"`
	Policy          *factoryv1.ApprovalPolicyResult  `json:"policy,omitempty"`
	Policies        []factoryv1.ApprovalPolicyResult `json:"policies,omitempty"`
}

// ClarificationSummary is a durable question blocking the item.
type ClarificationSummary struct {
	Name      string   `json:"name"`
	Phase     string   `json:"phase"`
	Stage     string   `json:"stage"`
	Questions []string `json:"questions,omitempty"`
	Answers   []string `json:"answers,omitempty"`
	// Superseded marks a clarification a restart superseded (ADR-0133).
	Superseded bool   `json:"superseded,omitempty"`
	AnsweredBy string `json:"answeredBy,omitempty"`
	// Decisions and DecisionAnswers carry a plan's decision sheet and a human's answers (ADR-0139 §1).
	Decisions       []factoryv1.DecisionQuestion `json:"decisions,omitempty"`
	DecisionAnswers []factoryv1.DecisionAnswer   `json:"decisionAnswers,omitempty"`
	CreatedAt       string                       `json:"createdAt,omitempty"`
}

// OutboxSummary is one outbound effect the item enqueued.
type OutboxSummary struct {
	Name       string                `json:"name"`
	Phase      factoryv1.OutboxPhase `json:"phase"`
	Action     string                `json:"action"`
	ExternalID string                `json:"externalId,omitempty"`
	Attempts   int32                 `json:"attempts"`
	Message    string                `json:"message,omitempty"`
	// LastError records why the last delivery attempt failed (redacted); Result is what the handler returned.
	LastError string         `json:"lastError,omitempty"`
	Result    map[string]any `json:"result,omitempty"`
	// Superseded marks a message a restart superseded (history only, ADR-0133 §1).
	Superseded bool `json:"superseded,omitempty"`
}

// FeedbackSummary is one inline note a human left on an artifact version (ADR-0123), so the console shows the notes on
// the artifact they annotate.
type FeedbackSummary struct {
	Name string `json:"name"`
	// Target names the Artifact the note annotates.
	Target string `json:"target"`
	// Run, Agent, Stage and Step identify the producing run/stage/step, so the console labels the note and the engine
	// delivers it to the next run of that stage/step.
	Run   string `json:"run,omitempty"`
	Agent string `json:"agent,omitempty"`
	Stage string `json:"stage,omitempty"`
	Step  string `json:"step,omitempty"`
	// Quote is the passage the human selected; Comment is their note.
	Quote   string `json:"quote,omitempty"`
	Comment string `json:"comment"`
	Author  string `json:"author,omitempty"`
	// Submitted is true once the human submitted the note (a draft is not yet delivered to a run).
	Submitted bool `json:"submitted"`
	// State is draft, submitted or addressed (a succeeded, live run received it) — derived, ADR-0140 §3.
	State string `json:"state"`
	// Batch is the submission the note went out with.
	Batch     string `json:"batch,omitempty"`
	CreatedAt string `json:"createdAt,omitempty"`
}

// FeedbackPlanSummary says what submitting the item's drafts will do (ADR-0140 §2): reject a gate (and where that sends
// the item) or restart a stage (at a step).
type FeedbackPlanSummary struct {
	Drafts int `json:"drafts"`
	// Action is "reject" or "restart".
	Action   string `json:"action"`
	Gate     string `json:"gate,omitempty"`
	Approval string `json:"approval,omitempty"`
	Stage    string `json:"stage"`
	Step     string `json:"step,omitempty"`
	// Summary is the sentence the console shows before the click.
	Summary string `json:"summary"`
}

// UnitCheckSummary is one readiness check of a Unit and its outcome.
type UnitCheckSummary struct {
	ID      string `json:"id"`
	Outcome string `json:"outcome,omitempty"`
}

// UnitSummary is one Unit of the item's approved manifest and its derived progress (ADR-0114). There is no stored Unit
// status: the state is computed from the item's runs, artifacts and checks.
type UnitSummary struct {
	ID        string   `json:"id"`
	Title     string   `json:"title"`
	DependsOn []string `json:"dependsOn,omitempty"`
	Criteria  []string `json:"criteria,omitempty"`
	// State is pending, implementing, checking, ready or blocked.
	State string `json:"state"`
	// Checks are the Unit's readiness checks and their outcomes.
	Checks []UnitCheckSummary `json:"checks,omitempty"`
	// Diagnostics explain why a Unit is not ready.
	Diagnostics []string `json:"diagnostics,omitempty"`
	// Manual are the Unit's human-verified obligations (verified at code review and in the PR, ADR-0153).
	Manual []UnitManualSummary `json:"manual,omitempty"`
	// Change is what the Unit's latest attempt changed: counts and paths, never content (ADR-0153).
	Change *ChangeSummary `json:"change,omitempty"`
	// Attempt is the Unit's current attempt (ADR-0156: a failed readiness check retries it) and MaxAttempts the
	// most it may take (0 when its stage has no `check: failed` loop); FailedCheck the failing check of the latest attempt.
	Attempt     int    `json:"attempt,omitempty"`
	MaxAttempts int    `json:"maxAttempts,omitempty"`
	FailedCheck string `json:"failedCheck,omitempty"`
}

// UnitProgress is the item's Units ledger (ADR-0114), or disabled when the item has produced no manifest.
type UnitProgress struct {
	// Enabled is false when the item has produced no units-of-work manifest (the panel is hidden).
	Enabled bool `json:"enabled"`
	// ManifestType names the artifact type of the manifest the ledger was derived from.
	ManifestType string        `json:"manifestType,omitempty"`
	Units        []UnitSummary `json:"units"`
	Ready        int           `json:"ready"`
	Total        int           `json:"total"`
	// Error is set when the manifest exists but is invalid (the panel shows it).
	Error string `json:"error,omitempty"`
}

// ItemMetrics is a compact per-item summary derived from what the UI API returns (ADR-0082): counts and durations only.
type ItemMetrics struct {
	Runs      int `json:"runs"`
	Succeeded int `json:"succeeded"`
	Failed    int `json:"failed"`
	Checks    int `json:"checks"`
	Artifacts int `json:"artifacts"`
	Stages    int `json:"stages"`
	// DurationMs is the span from the first to the last run (0 when fewer than two runs).
	DurationMs int64 `json:"durationMs,omitempty"`
}

// ItemDetail is one item's summary plus every child the UI shows, and the run names to view transcripts for.
type ItemDetail struct {
	Item     ItemSummary      `json:"item"`
	Workflow *WorkflowSummary `json:"workflow,omitempty"`
	Runs     []RunSummary     `json:"runs"`
	// SignalVersions name every version of the item's signal, oldest first; the live one is in Artifacts (ADR-0175).
	SignalVersions []string               `json:"signalVersions,omitempty"`
	Checks         []CheckSummary         `json:"checks"`
	Workspaces     []WorkspaceSummary     `json:"workspaces"`
	Approvals      []ApprovalSummary      `json:"approvals"`
	Clarifications []ClarificationSummary `json:"clarifications"`
	Outbox         []OutboxSummary        `json:"outbox"`
	// Artifacts are the item's typed outputs (a phase's main artifact, ADR-0113); superseded ones are omitted.
	Artifacts []ArtifactSummary `json:"artifacts"`
	// Feedback are the item's inline notes (ADR-0123), so the console shows them on the artifact they annotate.
	Feedback []FeedbackSummary `json:"feedback"`
	// Activity is what is running for the item right now (ADR-0152); StaleAfterSeconds is when silence is a warning.
	Activity          []ActivitySummary `json:"activity,omitempty"`
	StaleAfterSeconds int               `json:"staleAfterSeconds,omitempty"`
	// DecisionLedger is the item's decided plan decisions (ADR-0149 §1), newest answer per id.
	DecisionLedger []decisions.Entry `json:"decisionLedger,omitempty"`
	// Explanations are the questions asked of the item's agents and their answers (ADR-0144 §3).
	Explanations []ExplanationSummary `json:"explanations,omitempty"`
	// Units is the item's Units ledger (ADR-0114), derived from its runs, artifacts and checks.
	Units UnitProgress `json:"units"`
	// Metrics is a compact per-item summary derived from the above.
	Metrics ItemMetrics `json:"metrics"`
	// ArtifactTypes describes the type of each artifact listed (format, description, JSON Schema), so the console renders
	// a structured artifact human-readably (ADR-0137). Read-only; keyed by type name.
	ArtifactTypes map[string]ArtifactTypeSummary `json:"artifactTypes"`
	// Stages is each workflow stage's derived state, in declared order, with its phase, gate and steps (ADR-0133 §3).
	Stages []StageState `json:"stages"`
	// FeedbackPlan says what submitting the item's draft notes will do, when there are any (ADR-0140 §2).
	FeedbackPlan *FeedbackPlanSummary `json:"feedbackPlan,omitempty"`
	// Failures lists the item's failed live children (AgentRun, Workspace, CheckRun) with their reason, so the console
	// shows why an item failed (ADR-0133 §6).
	Failures []FailureSummary `json:"failures"`
	// Recovery is the item's recovery budget, history, last human stop and newest stall (ADR-0178).
	Recovery *RecoverySummary `json:"recovery,omitempty"`
	// Collaboration is true when owner assignment is enabled (false in the loopback-only unauthenticated mode).
	Collaboration bool `json:"collaboration"`
	// Permissions says what the caller may do on this item, so the console offers only permitted controls (ADR-0220 §4).
	Permissions PermissionsSummary `json:"permissions"`
	// Principal is the authenticated caller (never client-supplied); absent in loopback mode.
	Principal *factoryv1.PrincipalSnapshot `json:"principal,omitempty"`
}

// PermissionsSummary is what the caller may do on an item (ADR-0220 §4): the console offers claim/assign/transfer only
// where permitted.
type PermissionsSummary struct {
	CanWrite bool `json:"canWrite"`
}

// WorkflowSummary is the item's workflow: its ordered stage names (a flat list) and its phases, so the console renders
// the phase row without reading the cluster itself (ADR-0108 §4, ADR-0112). Gates carries each stage's gate criteria and
// approvers, so the console shows them to the human approver (ADR-0117 §5).
type WorkflowSummary struct {
	Name   string                 `json:"name"`
	Stages []string               `json:"stages"`
	Phases []WorkflowPhaseSummary `json:"phases"`
	Gates  []GateSummary          `json:"gates,omitempty"`
}

// GateSummary is one stage's gate: its type, review criteria and approvers (ADR-0117 §5).
type GateSummary struct {
	Stage     string   `json:"stage"`
	Type      string   `json:"type"`
	Criteria  []string `json:"criteria,omitempty"`
	Approvers []string `json:"approvers,omitempty"`
	// OnApprove / OnReject say where a decision sends the item: a stage name, or "" for the end of the workflow
	// (ADR-0135 §1). Reviews are the artifact types the gate covers (what the human reviews).
	OnApprove string   `json:"onApprove,omitempty"`
	OnReject  string   `json:"onReject,omitempty"`
	Reviews   []string `json:"reviews,omitempty"`
	// PolicyRefs are the approval policies the gate references (ADR-0180).
	PolicyRefs []string `json:"policyRefs,omitempty"`
}

// WorkflowPhaseSummary is one phase of a workflow and its ordered stage names, the unit the phase-centric item view
// groups by (ADR-0112 §1).
type WorkflowPhaseSummary struct {
	Name   string   `json:"name"`
	Stages []string `json:"stages"`
}

// TranscriptEntry is one recorded interaction.
type TranscriptEntry struct {
	Seq     int    `json:"seq"`
	Role    string `json:"role"`
	Content string `json:"content"`
	// At is when the entry was recorded (RFC 3339), when known.
	At string `json:"at,omitempty"`
}

// Transcript is a run's record: the factory's observed entries and the runtime's reported events, kept separate
// (ADR-0080 §8).
type Transcript struct {
	Run      string            `json:"run"`
	Observed []TranscriptEntry `json:"observed"`
	Reported []TranscriptEntry `json:"reported"`
}

// StageState is one workflow stage's state as the console's phase → stages view shows it (ADR-0133 §3). It is derived
// from the item's status and its non-superseded children; nothing is stored.
type StageState struct {
	Name  string `json:"name"`
	Phase string `json:"phase"`
	// State is pending, active, waiting-at-gate, done, failed or superseded.
	State string `json:"state"`
	// GateType is the stage's gate type ("" for none); GateState is its approval phase or check result ("" when the
	// gate has not been reached).
	GateType  string      `json:"gateType,omitempty"`
	GateState string      `json:"gateState,omitempty"`
	Steps     []StepState `json:"steps"`
	// Loop is the stage's loop and the redos it has used (ADR-0156); nil when the stage declares none.
	Loop *StageLoopState `json:"loop,omitempty"`
	// IntentChanged is true when a live run of the stage read a signal version other than the item's live one: the
	// item's intent changed since the stage ran (ADR-0175 §3). Derived, never stored.
	IntentChanged bool `json:"intentChanged,omitempty"`
}

// StepState is one step of a stage (a declared step, or a Unit attempt) and its latest non-superseded run.
type StepState struct {
	Name    string             `json:"name"`
	Agent   string             `json:"agent,omitempty"`
	Run     string             `json:"run,omitempty"`
	Phase   factoryv1.RunPhase `json:"phase,omitempty"`
	Outcome string             `json:"outcome,omitempty"`
	// Branches are a fan-out step's parallel branches (ADR-0170 §6); empty for an ordinary step.
	Branches []BranchState `json:"branches,omitempty"`
}

// BranchState is one branch of a fan-out step: its newest live run, state, finding count and failure reason.
type BranchState struct {
	Name     string             `json:"name"`
	Agent    string             `json:"agent,omitempty"`
	Run      string             `json:"run,omitempty"`
	Phase    factoryv1.RunPhase `json:"phase,omitempty"`
	Findings *int               `json:"findings,omitempty"`
	Message  string             `json:"message,omitempty"`
	// Runs are an each-family branch's runs of its newest round, one per model family (ADR-0207); the fields above
	// are then empty.
	Runs []BranchRunState `json:"runs,omitempty"`
}

// BranchRunState is one family's run of an each-family fan-out branch (ADR-0207).
type BranchRunState struct {
	Family   string             `json:"family"`
	Run      string             `json:"run"`
	Phase    factoryv1.RunPhase `json:"phase,omitempty"`
	Findings *int               `json:"findings,omitempty"`
	Message  string             `json:"message,omitempty"`
}

// FailureSummary is one failed child of an item and its reason (ADR-0133 §6). Stage is "" for a Workspace.
type FailureSummary struct {
	Kind    string `json:"kind"`
	Name    string `json:"name"`
	Stage   string `json:"stage,omitempty"`
	Message string `json:"message"`
}

// StatusSummary is the console's read-only view of the control plane's configuration (ADR-0133 §7): the data-plane
// backend name only — never a path or a secret.
type StatusSummary struct {
	DataPlane DataPlaneSummary `json:"dataPlane"`
}

// DataPlaneSummary names the data-plane backend the control plane runs with (`fake` simulates runs, `bwrap` executes).
type DataPlaneSummary struct {
	Backend string `json:"backend"`
}

// ArtifactTypeSummary is the read-only view of an ArtifactType the console renders with (ADR-0137).
type ArtifactTypeSummary struct {
	Format      string          `json:"format"`
	Description string          `json:"description,omitempty"`
	Schema      json.RawMessage `json:"schema,omitempty"`
	// ExportDesign marks a type that belongs to the item's design (ADR-0177); the Plan & Design tab reads it (ADR-0190).
	ExportDesign bool `json:"exportDesign,omitempty"`
}

// UnitManualSummary is one manual obligation of a Unit: verified at code review and in the PR (ADR-0153).
type UnitManualSummary struct {
	ID          string `json:"id"`
	ReviewFocus string `json:"reviewFocus"`
}

// ChangeSummary is what a run's export changed, without content (ADR-0153): counts and the changed paths.
type ChangeSummary struct {
	Files   int      `json:"files"`
	Added   int      `json:"added"`
	Deleted int      `json:"deleted"`
	Paths   []string `json:"paths,omitempty"`
}

// ScopeSummary is a scoped check's module scope: full, changed or none (ADR-0206), the modules and why (ADR-0155).
type ScopeSummary struct {
	Mode    string   `json:"mode"`
	Modules []string `json:"modules,omitempty"`
	Reason  string   `json:"reason"`
}

// StageLoopState is a stage's loop: its signal (e.g. "check failed"), its bound and the redos used (the most any of its
// Units used, for a Unit stage).
type StageLoopState struct {
	Signal      string `json:"signal"`
	MaxAttempts int    `json:"maxAttempts"`
	Used        int    `json:"used"`
}
