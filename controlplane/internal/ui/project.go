package ui

import (
	"encoding/json"
	"strconv"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/workflow"
)

// The projections from resources to the UI API's payloads. They read only the fields the dashboard renders and never
// mutate the resource.

// ref projects a LocalRef to the name the console shows.
func ref(r factoryv1.LocalRef) *RefSummary {
	if r.Name == "" {
		return nil
	}
	return &RefSummary{Name: r.Name}
}

// createdAt formats an object's creation timestamp (RFC 3339), or "" when it is unset.
func createdAt(t metav1.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// updatedAt is the item's last meaningful status change (status.lastActivityAt, ADR-0212), else its creation time.
func updatedAt(item *factoryv1.WorkItem) string {
	if t := item.Status.LastActivityAt; t != nil {
		return createdAt(*t)
	}
	return createdAt(item.CreationTimestamp)
}

func summariseItem(item *factoryv1.WorkItem) ItemSummary {
	s := ItemSummary{
		Name:        item.Name,
		Namespace:   item.Namespace,
		Title:       item.Spec.Title,
		Description: item.Spec.Description,
		Context:     item.Spec.Context,
		Phase:       item.Status.Phase,
		Stage:       item.Status.Stage,
		Round:       item.Status.Round,
		Message:     item.Status.Message,
		LastOutcome: item.Status.LastOutcome,
		SourceRef:   ref(item.Spec.SourceRef),
		CreatedAt:   createdAt(item.CreationTimestamp),
		UpdatedAt:   updatedAt(item),
		LastCheck:   item.Status.LastCheck,
		Revision:    item.Spec.Revision,
		Upstream:    item.Spec.Upstream,
		PullRequest: item.Status.PullRequest,
		Base:        item.Spec.Base,
	}
	if o := item.Spec.Origin; o != nil {
		s.Origin = &RefSummary{Name: o.WorkItemRef.Name}
	}
	if up := item.Spec.Upstream; up != nil && up.Revision != "" && up.Revision != item.Spec.Revision {
		s.Outdated = true
	}
	if e := item.Spec.ExternalRef; e != nil {
		s.ExternalRef = &ExternalRefSummary{ID: e.ID, URL: e.URL}
	}
	if w := item.Spec.WorkflowRef; w != nil {
		s.WorkflowRef = ref(*w)
	}
	for _, r := range item.Spec.RepositoryRefs {
		s.RepositoryRefs = append(s.RepositoryRefs, RefSummary{Name: r.Name})
	}
	return s
}

func summariseRun(run *factoryv1.AgentRun) RunSummary {
	s := RunSummary{
		Name:           run.Name,
		Phase:          run.Status.Phase,
		Stage:          run.Spec.Stage,
		Step:           run.Spec.Step,
		AgentRef:       ref(run.Spec.AgentRef),
		Message:        readyMessage(run.Status.Message, run.Status.Conditions),
		CreatedAt:      createdAt(run.CreationTimestamp),
		ExportRef:      run.Status.ExportRef,
		Inputs:         run.Spec.Inputs,
		Outputs:        run.Spec.Outputs,
		Unit:           run.Spec.Unit,
		InputArtifacts: run.Status.InputArtifacts,
		Superseded:     factoryv1.IsSuperseded(run.Labels),
		AskAbout:       run.Annotations[AskRunAnnotation],
	}
	if n, err := strconv.Atoi(run.Labels[factoryv1.RunAttemptLabel]); err == nil && n > 1 {
		s.Attempt = n
	}
	s.Round = run.Labels[factoryv1.RunRoundLabel]
	if run.Spec.FanOut != nil {
		s.Branch = run.Spec.FanOut.Branch
		s.BranchFamily = run.Spec.FanOut.Family
	}
	if s.AskAbout != "" {
		s.Question = run.Spec.Task
	}
	if c := run.Status.Change; c != nil {
		s.Change = &ChangeSummary{Files: c.Files, Added: c.Added, Deleted: c.Deleted, Paths: c.Paths}
	}
	if iso := run.Status.Isolation; iso != nil {
		s.Isolation = &IsolationSummary{Class: iso.Class, RuntimeClass: iso.RuntimeClass}
	}
	if r := run.Status.Result; r != nil {
		s.Result = &RunResultSummary{Outcome: r.Outcome, Summary: r.Summary, Questions: r.Questions}
	}
	return s
}

func summariseCheckRun(cr *factoryv1.CheckRun) CheckSummary {
	s := CheckSummary{
		Name:       cr.Name,
		Phase:      cr.Status.Phase,
		Check:      cr.Spec.Check,
		Commit:     cr.Spec.Commit,
		Result:     cr.Status.Result,
		Message:    readyMessage(cr.Status.Message, cr.Status.Conditions),
		Stage:      cr.Labels[factoryv1.CheckRunStageLabel],
		Superseded: factoryv1.IsSuperseded(cr.Labels),
	}
	if ev := cr.Status.Evidence; ev != nil {
		s.ExitCode = ev.ExitCode
		s.Log = ev.Log
	}
	if sc := cr.Status.Scope; sc != nil {
		s.Scope = &ScopeSummary{Mode: sc.Mode, Modules: sc.Modules, Reason: sc.Reason}
	}
	return s
}

func summariseWorkspace(ws *factoryv1.Workspace) WorkspaceSummary {
	return WorkspaceSummary{
		Name:       ws.Name,
		Phase:      ws.Status.Phase,
		Repository: ws.Spec.RepositoryRef.Name,
		BaseCommit: ws.Status.BaseCommit,
		Message:    readyMessage(ws.Status.Message, ws.Status.Conditions),
	}
}

// summariseArtifact projects a typed artifact (ADR-0113). The format is the referenced ArtifactType's, resolved by the
// caller (never read from the artifact). A superseded artifact is filtered out by the caller.
func summariseArtifact(a *factoryv1.Artifact, format string) ArtifactSummary {
	s := ArtifactSummary{
		Name:      a.Name,
		Stage:     a.Spec.Stage,
		Type:      a.Spec.ArtifactTypeRef.Name,
		Format:    format,
		Content:   a.Spec.Content,
		CreatedAt: createdAt(a.CreationTimestamp),
	}
	if a.Spec.ProducedBy != nil {
		s.ProducedBy = ref(*a.Spec.ProducedBy)
	}
	return s
}

func summariseApproval(a *factoryv1.Approval) ApprovalSummary {
	return ApprovalSummary{
		Name:            a.Name,
		Phase:           a.Status.Phase,
		Stage:           a.Spec.Stage,
		Decision:        a.Spec.Decision,
		DecidedBy:       a.Spec.DecidedBy,
		Criteria:        a.Spec.Criteria,
		Approvers:       a.Spec.Approvers,
		Superseded:      factoryv1.IsSuperseded(a.Labels),
		Comment:         a.Spec.Comment,
		CheckedCriteria: a.Spec.CheckedCriteria,
		CreatedAt:       createdAt(a.CreationTimestamp),
		PolicyRefs:      a.Spec.PolicyRefs,
		PolicyEvaluated: a.Status.PolicyEvaluated,
		PolicyWaiting:   a.Status.PolicyWaiting,
		Policy:          a.Status.Policy,
		Policies:        a.Status.Policies,
	}
}

func summariseClarification(c *factoryv1.Clarification) ClarificationSummary {
	return ClarificationSummary{
		Name:            c.Name,
		Phase:           c.Status.Phase,
		Stage:           c.Spec.Stage,
		Questions:       c.Spec.Questions,
		Answers:         c.Spec.Answers,
		Superseded:      factoryv1.IsSuperseded(c.Labels),
		AnsweredBy:      c.Spec.AnsweredBy,
		Decisions:       c.Spec.Decisions,
		DecisionAnswers: c.Spec.DecisionAnswers,
		CreatedAt:       createdAt(c.CreationTimestamp),
	}
}

func summariseOutbox(m *factoryv1.OutboxMessage) OutboxSummary {
	s := OutboxSummary{
		Name:       m.Name,
		Phase:      m.Status.Phase,
		Action:     m.Spec.Action,
		ExternalID: m.Spec.ExternalID,
		Attempts:   m.Status.Attempts,
		Message:    m.Status.Message,
		LastError:  m.Status.LastError,
		Superseded: factoryv1.IsSuperseded(m.Labels),
	}
	if r := m.Status.Result; r != nil && len(r.Raw) > 0 {
		var out map[string]any
		if err := json.Unmarshal(r.Raw, &out); err == nil {
			s.Result = out
		}
	}
	return s
}

// summariseFeedback projects a Feedback note (ADR-0123) for the console.
func summariseFeedback(fb *factoryv1.Feedback) FeedbackSummary {
	state := "draft"
	if fb.Spec.Submitted {
		state = "submitted"
	}
	return FeedbackSummary{
		State:     state,
		Batch:     fb.Spec.Batch,
		CreatedAt: createdAt(fb.CreationTimestamp),
		Name:      fb.Name,
		Target:    fb.Spec.TargetRef.Name,
		Run:       fb.Spec.ProducedBy.Run,
		Agent:     fb.Spec.ProducedBy.Agent,
		Stage:     fb.Spec.ProducedBy.Stage,
		Step:      fb.Spec.ProducedBy.Step,
		Quote:     fb.Spec.Quote,
		Comment:   fb.Spec.Comment,
		Author:    fb.Spec.Author,
		Submitted: fb.Spec.Submitted,
	}
}

// summariseWorkflow flattens a workflow's phases into its ordered stage names (the order the item passes through them)
// and keeps the phase boundaries, so the console renders both the phase row and the steps (ADR-0108 §4, ADR-0112).
func summariseWorkflow(wf *factoryv1.Workflow) *WorkflowSummary {
	stages := make([]string, 0)
	phases := make([]WorkflowPhaseSummary, 0, len(wf.Spec.Phases))
	gates := make([]GateSummary, 0)
	// The routes are resolved by the engine's compiler, so the console says exactly where a decision sends the item.
	compiled, _ := workflow.Compile(wf)
	var previous *factoryv1.StageSpec
	for _, phase := range wf.Spec.Phases {
		phaseStages := make([]string, 0, len(phase.Stages))
		for i := range phase.Stages {
			stage := phase.Stages[i]
			stages = append(stages, stage.Name)
			phaseStages = append(phaseStages, stage.Name)
			if g := stage.Gate; g != nil {
				gs := GateSummary{
					Stage:      stage.Name,
					Type:       g.Type,
					Criteria:   g.Criteria,
					Approvers:  gateApproverNames(g.Approvers),
					Reviews:    gateReviews(&stage, previous),
					PolicyRefs: g.PolicyRefs,
				}
				if compiled != nil {
					if next, end := compiled.Route(stage.Name, "approve"); !end {
						gs.OnApprove = next
					}
					if next, end := compiled.RejectRoute(stage.Name); !end {
						gs.OnReject = next
					}
				}
				gates = append(gates, gs)
			}
			previous = &phase.Stages[i]
		}
		phases = append(phases, WorkflowPhaseSummary{Name: phase.Name, Stages: phaseStages})
	}
	return &WorkflowSummary{Name: wf.Name, Stages: stages, Phases: phases, Gates: gates}
}

// gateApproverNames projects a gate's approvers to the role (or name) each names, for the read-only UI (ADR-0117 §5).
func gateApproverNames(approvers []factoryv1.ApproverSpec) []string {
	out := make([]string, 0, len(approvers))
	for _, a := range approvers {
		switch {
		case a.Role != "":
			out = append(out, a.Role)
		case a.Name != "":
			out = append(out, a.Name)
		}
	}
	return out
}

// readyMessage is a resource's status message, else its Ready condition's message: a controller that records the reason
// only on the condition still surfaces it (ADR-0133 §6).
func readyMessage(message string, conditions []metav1.Condition) string {
	if message != "" {
		return message
	}
	if c := meta.FindStatusCondition(conditions, "Ready"); c != nil {
		return c.Message
	}
	return ""
}

// gateReviews are the artifact types a gate covers (ADR-0135 §1): the gate stage's own outputs and inputs when it
// declares any, else the outputs of the stage before it (a review gate after the work it reviews).
func gateReviews(stage, previous *factoryv1.StageSpec) []string {
	out := []string{}
	add := func(types ...string) {
		for _, t := range types {
			if t != "" && t != "signal" && !containsString(out, t) {
				out = append(out, t)
			}
		}
	}
	collect := func(s *factoryv1.StageSpec) {
		add(s.Outputs...)
		for _, st := range s.Steps {
			add(st.Outputs...)
		}
	}
	collect(stage)
	add(stage.Inputs...)
	if len(out) == 0 && previous != nil {
		collect(previous)
	}
	return out
}
