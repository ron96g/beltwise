package ui

import (
	"encoding/json"
	"strconv"
	"time"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/units"
)

// The read-only derivations the item-detail panels need (ADR-0114 units, ADR-0082 metrics). They read the item's
// resources and never mutate them; the readiness rule itself is shared with the engine through the pure `units` package.

// unitManifestType is the ArtifactType name of the approved units-of-work manifest (ADR-0114 §1).
const unitManifestType = "units-of-work"

// unitResultType is the ArtifactType name of a Unit attempt's result (ADR-0114 §2).
const unitResultType = "unit-result"

// deriveUnits computes the item's Units ledger (ADR-0114) from its artifacts, runs and checks, so the console shows the
// same readiness the engine acts on. There is no stored Unit status; a missing manifest disables the panel.
func deriveUnits(item *factoryv1.WorkItem, artifacts []factoryv1.Artifact, runs []factoryv1.AgentRun, checks []factoryv1.CheckRun) UnitProgress {
	manifest := newestArtifactOfType(artifacts, item.Name, unitManifestType)
	if manifest == nil {
		return UnitProgress{Enabled: false, Units: []UnitSummary{}}
	}
	out := UnitProgress{Enabled: true, ManifestType: unitManifestType, Units: []UnitSummary{}}
	parsed, err := units.ParseUnitManifest(manifest.Spec.Content, nil, units.Allowlist{})
	if err != nil {
		out.Error = err.Error()
		return out
	}

	attempts := make(map[string]units.Attempt, len(parsed.Units))
	unitRuns := make(map[string]factoryv1.AgentRun, len(parsed.Units))
	for _, u := range parsed.Units {
		run := latestUnitRun(runs, item.Name, u.ID)
		if run == nil {
			continue
		}
		unitRuns[u.ID] = *run
		attempts[u.ID] = unitAttempt(*run, u, artifacts, checks)
	}
	ledger := parsed.Ledger(attempts)

	for _, u := range parsed.Units {
		summary := UnitSummary{
			ID:        u.ID,
			Title:     u.Title,
			DependsOn: u.DependsOn,
			Criteria:  u.Criteria,
		}
		run, hasRun := unitRuns[u.ID]
		p := ledger[u.ID]
		switch {
		case !hasRun:
			summary.State = "pending"
		case p.Ready:
			summary.State = "ready"
		case run.Status.Phase == factoryv1.RunFailed:
			summary.State = "blocked"
		case run.Status.Phase != factoryv1.RunSucceeded:
			summary.State = "implementing"
		default:
			summary.State = "checking"
		}
		if p.Diagnostic != "" && !p.Ready {
			summary.Diagnostics = []string{p.Diagnostic}
		}
		for _, check := range units.Checks(u) {
			summary.Checks = append(summary.Checks, UnitCheckSummary{ID: check, Outcome: attempts[u.ID].CheckOutcomes[check]})
		}
		// Manual obligations are verified at code review and in the PR (ADR-0153); the ledger lists them.
		for _, o := range units.ManualObligations(u) {
			summary.Manual = append(summary.Manual, UnitManualSummary{ID: o.ID, ReviewFocus: o.Manual.ReviewFocus})
		}
		if hasRun {
			summary.Attempt = 1
			if n, err := strconv.Atoi(run.Labels[factoryv1.RunAttemptLabel]); err == nil && n > 0 {
				summary.Attempt = n
			}
			for _, check := range units.Checks(u) {
				if attempts[u.ID].CheckOutcomes[check] == "fail" && summary.FailedCheck == "" {
					summary.FailedCheck = check
				}
			}
		}
		if hasRun && run.Status.Change != nil {
			c := run.Status.Change
			summary.Change = &ChangeSummary{Files: c.Files, Added: c.Added, Deleted: c.Deleted, Paths: c.Paths}
		}
		if p.Ready {
			out.Ready++
		}
		out.Units = append(out.Units, summary)
	}
	out.Total = len(parsed.Units)
	return out
}

// unitAttempt maps a Unit's latest attempt to the pure units.Attempt: whether the run succeeded, the unit-result it
// published, and each readiness check's outcome (matched by repository/check against the commit the engine checked,
// AgentRunStatus.CheckCommit).
func unitAttempt(run factoryv1.AgentRun, u units.Unit, artifacts []factoryv1.Artifact, checks []factoryv1.CheckRun) units.Attempt {
	a := units.Attempt{
		Run:           run.Name,
		Succeeded:     run.Status.Phase == factoryv1.RunSucceeded,
		CheckOutcomes: map[string]string{},
	}
	if result := artifactProducedBy(artifacts, run.Name, unitResultType); result != nil {
		a.HasResult = true
		var body struct {
			Unit    string `json:"unit"`
			Outcome string `json:"outcome"`
		}
		if err := json.Unmarshal([]byte(result.Spec.Content), &body); err == nil {
			a.ResultUnit = body.Unit
			a.ResultOutcome = body.Outcome
		}
	}
	for _, check := range units.Checks(u) {
		repo, name, ok := units.SplitCheck(check)
		if !ok {
			continue
		}
		cr := findCheckForCommit(checks, repo, name, run.Status.CheckCommit())
		switch {
		case cr == nil:
			// leave "" — the ledger reports it as "has not run"
		case cr.Status.Phase == factoryv1.CheckRunFailed || cr.Status.Result == factoryv1.CheckFail:
			a.CheckOutcomes[check] = "fail"
		case cr.Status.Phase == factoryv1.CheckRunSucceeded && cr.Status.Result == factoryv1.CheckPass:
			a.CheckOutcomes[check] = "pass"
		default:
			a.CheckOutcomes[check] = "pending"
		}
	}
	return a
}

// deriveMetrics is a compact per-item summary derived from what the UI API already returns (ADR-0082): counts and the
// span from the first to the last run.
func deriveMetrics(detail ItemDetail) ItemMetrics {
	m := ItemMetrics{
		Runs:      len(detail.Runs),
		Checks:    len(detail.Checks),
		Artifacts: len(detail.Artifacts),
	}
	stages := map[string]bool{}
	var first, last time.Time
	for _, run := range detail.Runs {
		stages[run.Stage] = true
		if run.Phase == "Succeeded" {
			m.Succeeded++
		}
		if run.Phase == "Failed" {
			m.Failed++
		}
		if run.CreatedAt == "" {
			continue
		}
		t, err := time.Parse(time.RFC3339, run.CreatedAt)
		if err != nil {
			continue
		}
		if first.IsZero() || t.Before(first) {
			first = t
		}
		if last.IsZero() || t.After(last) {
			last = t
		}
	}
	m.Stages = len(stages)
	if !first.IsZero() && !last.IsZero() {
		m.DurationMs = last.Sub(first).Milliseconds()
	}
	return m
}

// newestArtifactOfType returns the item's newest non-superseded artifact of a type, or nil (ADR-0113 §1).
func newestArtifactOfType(artifacts []factoryv1.Artifact, item, typ string) *factoryv1.Artifact {
	var newest *factoryv1.Artifact
	for i := range artifacts {
		a := &artifacts[i]
		if a.Spec.WorkItemRef.Name != item || a.Spec.ArtifactTypeRef.Name != typ {
			continue
		}
		if factoryv1.IsSuperseded(a.Labels) {
			continue
		}
		if newest == nil || a.CreationTimestamp.Time.After(newest.CreationTimestamp.Time) ||
			(a.CreationTimestamp.Equal(&newest.CreationTimestamp) && a.Name > newest.Name) {
			newest = a
		}
	}
	return newest
}

// artifactProducedBy returns the artifact a run produced for a type, or nil.
func artifactProducedBy(artifacts []factoryv1.Artifact, run, typ string) *factoryv1.Artifact {
	for i := range artifacts {
		a := &artifacts[i]
		if a.Spec.ArtifactTypeRef.Name == typ && a.Spec.ProducedBy != nil && a.Spec.ProducedBy.Name == run {
			return a
		}
	}
	return nil
}

// latestUnitRun returns the newest attempt for a Unit of an item, or nil. The Unit-execution stage is not needed: the
// run's `spec.unit` names the Unit, so matching by it is stage-independent (a manifest's stage is the plan stage).
func latestUnitRun(runs []factoryv1.AgentRun, item, unit string) *factoryv1.AgentRun {
	var newest *factoryv1.AgentRun
	for i := range runs {
		run := &runs[i]
		if run.Spec.WorkItemRef.Name != item || run.Spec.Unit != unit {
			continue
		}
		if newest == nil || run.CreationTimestamp.Time.After(newest.CreationTimestamp.Time) ||
			(run.CreationTimestamp.Equal(&newest.CreationTimestamp) && attemptOf(run) > attemptOf(newest)) ||
			(run.CreationTimestamp.Equal(&newest.CreationTimestamp) && attemptOf(run) == attemptOf(newest) && run.Name > newest.Name) {
			newest = run
		}
	}
	return newest
}

// findCheckForCommit returns a readiness CheckRun for a repository/check against a commit, or nil.
func findCheckForCommit(checks []factoryv1.CheckRun, repo, name, commit string) *factoryv1.CheckRun {
	for i := range checks {
		cr := &checks[i]
		if cr.Spec.RepositoryRef.Name == repo && cr.Spec.Check == name && cr.Spec.Commit == commit {
			return cr
		}
	}
	return nil
}

func attemptOf(run *factoryv1.AgentRun) int {
	n, _ := strconv.Atoi(run.Labels[factoryv1.RunAttemptLabel])
	return n
}
