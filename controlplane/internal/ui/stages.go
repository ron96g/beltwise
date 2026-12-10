package ui

import (
	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/fanout"
	"github.com/ron96g/beltwise/controlplane/internal/loop"
)

// Stage states the console's phase → stages view renders (ADR-0133 §3).
const (
	stagePending    = "pending"
	stageActive     = "active"
	stageWaiting    = "waiting-at-gate"
	stageDone       = "done"
	stageFailed     = "failed"
	stageSuperseded = "superseded"
)

// deriveStages derives each workflow stage's state from the item's status and its children (ADR-0133 §3): the current
// stage reflects the item's phase; an earlier stage with live (non-superseded) children is done; a stage whose only
// children a restart superseded is superseded; anything else is pending. Nothing is stored — it is recomputed per read.
func deriveStages(item *factoryv1.WorkItem, wf *factoryv1.Workflow, d ItemDetail) []StageState {
	out := []StageState{}
	if wf == nil {
		return out
	}
	for _, phase := range wf.Spec.Phases {
		for _, stage := range phase.Stages {
			st := StageState{Name: stage.Name, Phase: phase.Name, Steps: stageSteps(stage, d.Runs, d.Artifacts)}
			if stage.Gate != nil {
				st.GateType = stage.Gate.Type
			}
			st.GateState = gateState(stage.Name, d)
			st.State = stageStateOf(item, stage.Name, d)
			if lp := stage.Loop; lp != nil && lp.When != nil {
				st.Loop = &StageLoopState{Signal: loop.Describe(lp), MaxAttempts: int(lp.MaxAttempts), Used: loopUsed(stage.Name, d)}
			}
			st.IntentChanged = intentChanged(stage.Name, d)
			out = append(out, st)
		}
	}
	return out
}

// intentChanged reports whether a live run of the stage read a signal version that is no longer the item's live one
// (ADR-0175 §3). d.Artifacts holds only live artifacts, so the live signal is the one listed there; a run that recorded
// no inputs (one started before C27) is not judged.
func intentChanged(stage string, d ItemDetail) bool {
	live := ""
	for _, a := range d.Artifacts {
		if a.Type == "signal" {
			live = a.Name
		}
	}
	if live == "" {
		return false
	}
	versions := map[string]bool{}
	for _, a := range d.SignalVersions {
		versions[a] = true
	}
	for _, r := range d.Runs {
		if r.Stage != stage || r.Superseded {
			continue
		}
		for _, in := range r.InputArtifacts {
			if in != live && versions[in] {
				return true
			}
		}
	}
	return false
}

func stageStateOf(item *factoryv1.WorkItem, stage string, d ItemDetail) string {
	if item.Status.Stage == stage {
		switch item.Status.Phase {
		case "AwaitingApproval", "Blocked":
			return stageWaiting
		case "Failed":
			return stageFailed
		case "Done", "Closed":
			return stageDone
		default:
			return stageActive
		}
	}
	live, superseded := false, false
	mark := func(s bool) {
		if s {
			superseded = true
		} else {
			live = true
		}
	}
	for _, r := range d.Runs {
		if r.Stage == stage {
			mark(r.Superseded)
		}
	}
	for _, a := range d.Approvals {
		if a.Stage == stage {
			mark(a.Superseded)
		}
	}
	for _, c := range d.Checks {
		if c.Stage == stage {
			mark(c.Superseded)
		}
	}
	switch {
	case live:
		return stageDone
	case superseded:
		return stageSuperseded
	default:
		return stagePending
	}
}

// gateState is the stage's latest live approval phase, else its latest live check result.
func gateState(stage string, d ItemDetail) string {
	state := ""
	for _, a := range d.Approvals {
		if a.Stage == stage && !a.Superseded {
			state = a.Phase
			if state == "" {
				// The Approval controller has not projected the decision yet; the spec decision is authoritative.
				switch a.Decision {
				case "approve":
					state = "Approved"
				case "reject":
					state = "Rejected"
				default:
					state = "Pending"
				}
			}
		}
	}
	if state != "" {
		return state
	}
	for _, c := range d.Checks {
		if c.Stage == stage && !c.Superseded {
			state = string(c.Result)
			if state == "" {
				state = string(c.Phase)
			}
		}
	}
	return state
}

// stageSteps lists a stage's steps with each one's latest live run (runs are chronological, so the last match wins). A
// stage with declared steps lists them in order; an agent stage is one step named after the stage; a Unit stage lists
// one step per Unit attempted.
func stageSteps(stage factoryv1.StageSpec, runs []RunSummary, artifacts []ArtifactSummary) []StepState {
	steps := []StepState{}
	latest := func(match func(RunSummary) bool) *RunSummary {
		var found *RunSummary
		for i := range runs {
			if runs[i].Stage == stage.Name && !runs[i].Superseded && match(runs[i]) {
				found = &runs[i]
			}
		}
		return found
	}
	matching := func(match func(RunSummary) bool) []RunSummary {
		var out []RunSummary
		for _, r := range runs {
			if r.Stage == stage.Name && !r.Superseded && match(r) {
				out = append(out, r)
			}
		}
		return out
	}
	fill := func(s StepState, run *RunSummary) StepState {
		if run != nil {
			s.Run = run.Name
			s.Phase = run.Phase
			if run.Result != nil {
				s.Outcome = run.Result.Outcome
			}
			if s.Agent == "" && run.AgentRef != nil {
				s.Agent = run.AgentRef.Name
			}
		}
		return s
	}
	if len(stage.Steps) > 0 {
		for _, step := range stage.Steps {
			s := StepState{Name: step.Name}
			if step.AgentRef != nil {
				s.Agent = step.AgentRef.Name
			}
			name := step.Name
			if step.FanOut != nil {
				s.Branches = fanOutBranches(step, latest, matching, artifacts)
				steps = append(steps, s)
				continue
			}
			steps = append(steps, fill(s, latest(func(r RunSummary) bool { return r.Step == name && r.Unit == "" && r.Branch == "" })))
		}
		return steps
	}
	seen := map[string]bool{}
	for i := range runs {
		r := runs[i]
		if r.Stage != stage.Name || r.Superseded || r.Unit == "" || seen[r.Unit] {
			continue
		}
		seen[r.Unit] = true
		unit := r.Unit
		steps = append(steps, fill(StepState{Name: unit}, latest(func(x RunSummary) bool { return x.Unit == unit })))
	}
	if stage.AgentRef != nil {
		s := StepState{Name: stage.Name, Agent: stage.AgentRef.Name}
		steps = append([]StepState{fill(s, latest(func(r RunSummary) bool { return r.Unit == "" }))}, steps...)
	}
	return steps
}

// fanOutBranches lists a fan-out step's declared branches with each one's newest live run (ADR-0170 §6); an
// each-family branch lists its runs of the newest round, one per model family (ADR-0207).
func fanOutBranches(step factoryv1.StageStepSpec, latest func(func(RunSummary) bool) *RunSummary, matching func(func(RunSummary) bool) []RunSummary, artifacts []ArtifactSummary) []BranchState {
	findings := func(run string) *int {
		for _, a := range artifacts {
			if a.ProducedBy != nil && a.ProducedBy.Name == run && a.Type == fanout.FindingsType {
				n := len(fanout.FindingIDs(a.Content))
				return &n
			}
		}
		return nil
	}
	out := make([]BranchState, 0, len(step.FanOut.Branches))
	for _, b := range step.FanOut.Branches {
		bs := BranchState{Name: b.Name, Agent: b.AgentRef.Name}
		name := b.Name
		run := latest(func(r RunSummary) bool { return r.Step == step.Name && r.Branch == name })
		if run != nil && run.BranchFamily != "" {
			round := run.Round
			for _, fr := range matching(func(r RunSummary) bool {
				return r.Step == step.Name && r.Branch == name && r.Round == round && r.BranchFamily != ""
			}) {
				br := BranchRunState{Family: fr.BranchFamily, Run: fr.Name, Phase: fr.Phase, Findings: findings(fr.Name)}
				if fr.Phase == factoryv1.RunFailed {
					br.Message = fr.Message
				}
				bs.Runs = append(bs.Runs, br)
			}
		} else if run != nil {
			bs.Run, bs.Phase = run.Name, run.Phase
			if run.Phase == factoryv1.RunFailed {
				bs.Message = run.Message
			}
			bs.Findings = findings(run.Name)
		}
		out = append(out, bs)
	}
	return out
}

// deriveFailures lists the item's failed live children with their reason (ADR-0133 §6): failed runs and checks (with
// their stage) and failed workspaces. A superseded child is history and is not a current failure, and neither is one
// a later loop attempt or round of the same run or check replaced (ADR-0156).
func deriveFailures(d ItemDetail) []FailureSummary {
	names := make([]string, 0, len(d.Runs)+len(d.Checks))
	for _, r := range d.Runs {
		names = append(names, r.Name)
	}
	for _, c := range d.Checks {
		names = append(names, c.Name)
	}
	newest := loop.NewestAttempts(names)
	out := []FailureSummary{}
	for _, r := range d.Runs {
		if r.Phase == factoryv1.RunFailed && !r.Superseded && newest[r.Name] {
			out = append(out, FailureSummary{Kind: "AgentRun", Name: r.Name, Stage: r.Stage, Message: r.Message})
		}
	}
	for _, w := range d.Workspaces {
		if w.Phase == factoryv1.WorkspaceFailed {
			out = append(out, FailureSummary{Kind: "Workspace", Name: w.Name, Message: w.Message})
		}
	}
	for _, c := range d.Checks {
		if c.Phase == factoryv1.CheckRunFailed && !c.Superseded && newest[c.Name] {
			out = append(out, FailureSummary{Kind: "CheckRun", Name: c.Name, Stage: c.Stage, Message: c.Message})
		}
	}
	return out
}

// loopUsed is how many redos a stage's loop has used (ADR-0156): for a Unit stage the most retries of any Unit, else
// the stage's live rounds after the first.
func loopUsed(stage string, d ItemDetail) int {
	used := 0
	for _, u := range d.Units.Units {
		if u.Attempt-1 > used && stageHasUnitRun(stage, u.ID, d) {
			used = u.Attempt - 1
		}
	}
	if used > 0 {
		return used
	}
	rounds := map[string]bool{}
	for _, r := range d.Runs {
		if r.Stage == stage && !r.Superseded && r.Unit == "" {
			rounds[r.Round] = true
		}
	}
	return max(len(rounds)-1, 0)
}

func stageHasUnitRun(stage, unit string, d ItemDetail) bool {
	for _, r := range d.Runs {
		if r.Stage == stage && r.Unit == unit {
			return true
		}
	}
	return false
}
