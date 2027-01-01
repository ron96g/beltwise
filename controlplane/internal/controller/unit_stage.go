/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/loop"
	"github.com/ron96g/beltwise/controlplane/internal/units"
	"github.com/ron96g/beltwise/controlplane/internal/workflow"
)

// unitProgress is the derived state of one Unit (units.Progress): ready, or not with a diagnostic. There is no stored
// Unit status — it is computed from the item's runs, artifacts and checks, so there is no second state to drift
// (ADR-0114 §1). The readiness rule itself lives in the pure `units` package, shared with the read-only UI API.
type unitProgress = units.Progress

// reconcileUnitStage implements the plan's Units one at a time (ADR-0114 §2/§3/§4): it reads the item's units-of-work
// manifest, derives the ledger, starts one AgentRun for the next Unit whose dependencies are ready, runs that Unit's
// readiness checks after its attempt publishes a unit-result, and leaves the stage only when every Unit is ready.
// Level-triggered and idempotent: every child has a deterministic name (rule 6).
func (r *WorkItemReconciler) reconcileUnitStage(ctx context.Context, item *factoryv1.WorkItem, compiled *workflow.Compiled, stage workflow.Stage, ready []factoryv1.Workspace) (ctrl.Result, error) {
	content, err := r.unitManifest(ctx, item, compiled.UnitManifest)
	if err != nil {
		return ctrl.Result{}, err
	}
	if content == "" {
		return r.fail(ctx, item, fmt.Errorf("the unit stage %q has no %s manifest", stage.Name, compiled.UnitManifest))
	}
	// The plan's acceptance criteria are not yet a structured input in v2, so the engine enforces the manifest's
	// structural rules; the criterion-coverage rule is exercised by the pure parser (ADR-0114 §1, §5 deferred).
	// The readiness-check allowlist (the item's repositories and their declared checks) is enforced here, so a
	// manifest that invents a repository or a check is rejected early with the allowed names — not when a Unit's
	// readiness CheckRun cannot resolve (ADR-0114 §3).
	allowed, err := r.unitAllowlist(ctx, item)
	if err != nil {
		return ctrl.Result{}, err
	}
	manifest, err := units.ParseUnitManifest(content, nil, allowed)
	if err != nil {
		return r.fail(ctx, item, fmt.Errorf("the %s manifest is invalid: %w", compiled.UnitManifest, err))
	}

	redo, err := r.unitRedo(ctx, item, stage.Name, manifest)
	if err != nil {
		return ctrl.Result{}, err
	}
	// Every finished attempt of this visit is folded before the barrier is judged: a last Unit without readiness checks
	// is ready the moment it succeeds, and the stage must not be left before its export became the candidate (the
	// ADR-0179 incident: the docs Unit's commit never reached the review).
	if err := r.foldUnitExports(ctx, item, stage.Name); err != nil {
		return ctrl.Result{}, err
	}
	ledger, err := r.unitLedger(ctx, item, stage.Name, compiled.UnitResult, manifest, redo)
	if err != nil {
		return ctrl.Result{}, err
	}
	// The completeness barrier: the item leaves the Unit stage only when every Unit is ready (ADR-0114 §4).
	if allUnitsReady(ledger) {
		return r.advance(ctx, item, compiled, stage.Name, "complete")
	}

	next, ok := manifest.NextUnit(readySet(ledger))
	if !ok {
		return r.fail(ctx, item, fmt.Errorf("no unit is ready to implement at stage %q", stage.Name))
	}

	current, err := r.currentUnitRun(ctx, item, stage.Name, next.ID)
	if err != nil {
		return ctrl.Result{}, err
	}
	if current == nil {
		// The first attempt for the next Unit; the run carries the Unit id so the data plane knows what it implements.
		if err := r.createUnitRun(ctx, item, compiled, stage, next, ready, 1, redo, ""); err != nil {
			return ctrl.Result{}, err
		}
		item.Status.Phase = phaseRunning
		item.Status.Message = fmt.Sprintf("unit %s started", next.ID)
		setWaiting(item, "unit", stage.Name, next.ID, next.ID)
		return r.updateStatus(ctx, item)
	}
	run := *current

	switch run.Status.Phase {
	case factoryv1.RunFailed:
		if runFailureClass(&run) == "" {
			// A hand-made or pre-C29 failure without a class keeps the legacy failure (ADR-0178 §1: real runs are
			// classified by the AgentRun controller).
			item.Status.Phase = phaseFailed
			item.Status.Message = fmt.Sprintf("unit %s: %s", next.ID, runFailureMessage(&run))
			return r.updateStatus(ctx, item)
		}
		return r.recoverRunFailure(ctx, item, compiled, stage, &run, ready, redo)
	case factoryv1.RunSucceeded:
		// An attempt that ended without its unit-result (or another declared output) is incomplete: retried through the
		// loop or Blocked — the engine never waits for an output that will not come (ADR-0176 §3).
		if incompleteRun(&run) {
			return r.retryIncompleteUnit(ctx, item, compiled, stage, next, &run, ready, redo)
		}
		// The attempt's ingested commit becomes the item's candidate, so the next Unit (and the code-review after the
		// stage) starts from the code this attempt produced — not the pinned base (ADR-0127 §1); a stale export is never
		// folded (ADR-0179 §1). The Unit's readiness checks run against the attempt's exported commit (ADR-0114 §3).
		// foldUnitExports already folded this attempt when it recorded its start commit; this call still folds an
		// attempt from before start commits were recorded (BaseCommit empty), which the fold skips.
		recordRunExport(item, &run)
		created, err := r.ensureUnitChecks(ctx, item, stage.Name, &run, next)
		if err != nil {
			return ctrl.Result{}, err
		}
		if created {
			item.Status.Phase = phaseRunning
			item.Status.Message = fmt.Sprintf("waiting for unit %s readiness checks", next.ID)
			setWaiting(item, "check", stage.Name, next.ID, next.ID)
			return r.updateStatus(ctx, item)
		}
		// Recompute now that the checks may have finished; advance when the barrier is met, else stay visibly incomplete.
		ledger, err = r.unitLedger(ctx, item, stage.Name, compiled.UnitResult, manifest, redo)
		if err != nil {
			return ctrl.Result{}, err
		}
		if allUnitsReady(ledger) {
			return r.advance(ctx, item, compiled, stage.Name, "complete")
		}
		// A failed readiness check fires the stage's `check: failed` loop on this Unit only (ADR-0156).
		if loop.Fires(stage.Loop, "check", "failed") {
			if handled, res, err := r.retryUnit(ctx, item, compiled, stage, next, &run, ready, redo); handled || err != nil {
				return res, err
			}
		}
		item.Status.Phase = phaseRunning
		item.Status.Message = unitDiagnostic(next.ID, ledger[next.ID])
		return r.updateStatus(ctx, item)
	default:
		item.Status.Phase = phaseRunning
		item.Status.Message = fmt.Sprintf("waiting for unit %s", next.ID)
		setWaiting(item, "unit", stage.Name, next.ID, next.ID)
		return r.updateStatus(ctx, item)
	}
}

// foldUnitExports folds the exports of the stage's succeeded Unit attempts in the current visit onto the candidate, in
// the order they were built on each other (each started from the previous candidate, ADR-0179 §1).
func (r *WorkItemReconciler) foldUnitExports(ctx context.Context, item *factoryv1.WorkItem, stage string) error {
	var runs factoryv1.AgentRunList
	if err := r.List(ctx, &runs, client.InNamespace(item.Namespace)); err != nil {
		return err
	}
	round := strconv.Itoa(int(item.Status.Round))
	// Each pass folds at least one export that starts from the current candidate, and an export is a commit built on
	// its base, so the chain has no cycle and the loop ends; the pass bound is a guard against a malformed run (an
	// export equal to its base, or a hand-made cycle) hanging the reconciler.
	for pass, changed := 0, true; changed && pass <= len(runs.Items); pass++ {
		changed = false
		for i := range runs.Items {
			run := &runs.Items[i]
			if run.Spec.WorkItemRef.Name != item.Name || run.Spec.Stage != stage || run.Spec.Unit == "" || factoryv1.IsSuperseded(run.Labels) ||
				run.Labels[factoryv1.RunRoundLabel] != round || run.Status.Phase != factoryv1.RunSucceeded ||
				run.Status.ExportRef == "" || run.Status.ExportRef == item.Status.CandidateCommit || run.Status.BaseCommit == "" {
				continue
			}
			before := item.Status.CandidateCommit
			recordRunExport(item, run)
			changed = changed || item.Status.CandidateCommit != before
		}
	}
	return nil
}

// unitTask is a Unit run's task. A Unit stage delivers the item's `units-of-work` manifest as an input file (ADR-0121
// §2), so the agent would otherwise read the manifest and assume its first Unit; the run's task must instead name the
// Unit it implements and that Unit's obligations (ADR-0114 §2), so the agent publishes a `unit-result` whose `unit` is
// exactly this run's Unit. The Unit id and obligations are run-protocol, so they belong in the task (ADR-0121 §2); the
// intent and the rest of the stage's context still travel as artifacts. Deterministic: derived from the manifest's Unit
// (rule 6).
func unitTask(stage string, u units.Unit, resultType string, outputs []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Complete the %q stage of this work item by implementing unit %q (%s).", stage, u.ID, u.Title)
	fmt.Fprintf(&b, "\nPublish a %s artifact whose \"unit\" is exactly %q, and satisfy every one of its obligations:", resultType, u.ID)
	for _, o := range u.Obligations {
		if o.Manual != nil {
			fmt.Fprintf(&b, "\n- %s: %s (verified by a human at code review and in the pull request: %s)", o.ID, o.Description, o.Manual.ReviewFocus)
			continue
		}
		fmt.Fprintf(&b, "\n- %s: %s (readiness checks: %s)", o.ID, o.Description, strings.Join(o.Checks, ", "))
	}
	if len(outputs) > 0 {
		fmt.Fprintf(&b, "\nProduce its declared outputs: %s.", strings.Join(outputs, ", "))
	}
	return b.String()
}

// unitAllowlist builds the readiness-check allowlist a Unit manifest is validated against (ADR-0114 §3) with the same
// builder publish_artifact uses (ADR-0147), so a manifest valid at publish is valid here. No resolver (a hand-made
// reconciler in a test) or no repositories yields the zero allowlist, which disables the rule.
func (r *WorkItemReconciler) unitAllowlist(ctx context.Context, item *factoryv1.WorkItem) (units.Allowlist, error) {
	if r.Repositories == nil {
		return units.Allowlist{}, nil
	}
	names := make([]string, 0, len(item.Spec.RepositoryRefs))
	for _, ref := range item.Spec.RepositoryRefs {
		names = append(names, ref.Name)
	}
	allowed, err := units.BuildAllowlist(ctx, r.Repositories, names)
	if err != nil {
		return units.Allowlist{}, fmt.Errorf("item %s: %w", item.Name, err)
	}
	return allowed, nil
}

// unitManifest returns the item's latest non-superseded manifest artifact of the given ArtifactType, or "" when the
// item has produced none (ADR-0114 §1).
func (r *WorkItemReconciler) unitManifest(ctx context.Context, item *factoryv1.WorkItem, typ string) (string, error) {
	var list factoryv1.ArtifactList
	if err := r.List(ctx, &list, client.InNamespace(item.Namespace)); err != nil {
		return "", err
	}
	if newest := newestArtifact(list.Items, item.Name, typ); newest != nil {
		return newest.Spec.Content, nil
	}
	return "", nil
}

// newestArtifact returns the item's newest non-superseded artifact of a type, or nil (ADR-0113 §1). A superseded
// artifact is history, never agent input again.
func newestArtifact(artifacts []factoryv1.Artifact, item, typ string) *factoryv1.Artifact {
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

// unitLedger derives each Unit's readiness from the item's runs, artifacts and checks (ADR-0114 §1). No Unit status is
// stored; the ledger is recomputed on every reconcile, so it is correct after a restart.
//
// On a re-entry of the stage (ADR-0179 §3) a Unit to redo is judged only on its attempts in the current stage visit, so a
// Unit without readiness checks is redone too; every other Unit keeps the readiness of its latest attempt.
func (r *WorkItemReconciler) unitLedger(ctx context.Context, item *factoryv1.WorkItem, stage, resultType string, manifest units.Manifest, redo unitRedo) (map[string]unitProgress, error) {
	var runs factoryv1.AgentRunList
	if err := r.List(ctx, &runs, client.InNamespace(item.Namespace)); err != nil {
		return nil, err
	}
	var artifacts factoryv1.ArtifactList
	if err := r.List(ctx, &artifacts, client.InNamespace(item.Namespace)); err != nil {
		return nil, err
	}
	var checks factoryv1.CheckRunList
	if err := r.List(ctx, &checks, client.InNamespace(item.Namespace)); err != nil {
		return nil, err
	}

	itemRuns := make([]factoryv1.AgentRun, 0, len(runs.Items))
	for _, run := range runs.Items {
		if run.Spec.WorkItemRef.Name == item.Name && run.Spec.Stage == stage && run.Spec.Unit != "" && !factoryv1.IsSuperseded(run.Labels) {
			itemRuns = append(itemRuns, run)
		}
	}
	itemArtifacts := make([]factoryv1.Artifact, 0, len(artifacts.Items))
	for _, a := range artifacts.Items {
		if a.Spec.WorkItemRef.Name == item.Name && !factoryv1.IsSuperseded(a.Labels) {
			itemArtifacts = append(itemArtifacts, a)
		}
	}
	itemChecks := make([]factoryv1.CheckRun, 0, len(checks.Items))
	for _, cr := range checks.Items {
		if cr.Spec.WorkItemRef.Name == item.Name && !factoryv1.IsSuperseded(cr.Labels) {
			itemChecks = append(itemChecks, cr)
		}
	}

	out := make(map[string]unitProgress, len(manifest.Units))
	attempts := make(map[string]units.Attempt, len(manifest.Units))
	round := strconv.Itoa(int(item.Status.Round))
	for _, u := range manifest.Units {
		candidates := itemRuns
		if redo.Units[u.ID] {
			candidates = nil
			for _, run := range itemRuns {
				if run.Labels[factoryv1.RunRoundLabel] == round {
					candidates = append(candidates, run)
				}
			}
		}
		run := latestUnitRun(candidates, u.ID)
		if run == nil {
			continue
		}
		attempts[u.ID] = unitAttempt(item, stage, *run, u, resultType, itemArtifacts, itemChecks)
	}
	for id, p := range manifest.Ledger(attempts) {
		out[id] = p
	}
	return out, nil
}

// unitAttempt derives the facts the readiness ledger needs about a Unit's latest attempt (ADR-0114 §3): whether the run
// succeeded, the unit-result it published, and the outcome of each of the Unit's readiness checks. It is the controller's
// mapping from resources to the pure `units.Attempt`, so the readiness rule stays in one place (rule 20).
func unitAttempt(item *factoryv1.WorkItem, stage string, run factoryv1.AgentRun, u units.Unit, resultType string, artifacts []factoryv1.Artifact, checks []factoryv1.CheckRun) units.Attempt {
	a := units.Attempt{
		Run:           run.Name,
		Succeeded:     run.Status.Phase == factoryv1.RunSucceeded,
		CheckOutcomes: map[string]string{},
	}
	if result := findArtifact(artifacts, run.Name, resultType); result != nil {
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
		// The check's name carries the round of the attempt it judges, so a Unit kept across a re-entry keeps its result.
		cr := findCheckRun(checks, unitCheckNameFor(item, stage, u.ID, repo, name, &run))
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

// ensureUnitChecks creates one CheckRun per readiness check a Unit's obligations require, against the code the
// attempt actually has (ADR-0114 §3): the run's export when it produced one, else the run's resolved base. Names are
// deterministic, so re-reconciling creates no duplicate. It reports whether it created any check, so the engine can
// wait for them before deciding readiness.
func (r *WorkItemReconciler) ensureUnitChecks(ctx context.Context, item *factoryv1.WorkItem, stage string, run *factoryv1.AgentRun, u units.Unit) (bool, error) {
	created := false
	for _, check := range units.Checks(u) {
		repo, name, ok := units.SplitCheck(check)
		if !ok {
			return false, fmt.Errorf("unit %s: readiness check %q is not repository/check", u.ID, check)
		}
		crName := unitCheckNameFor(item, stage, u.ID, repo, name, run)
		var cr factoryv1.CheckRun
		err := r.Get(ctx, types.NamespacedName{Namespace: item.Namespace, Name: crName}, &cr)
		if apierrors.IsNotFound(err) {
			cr = factoryv1.CheckRun{
				ObjectMeta: metav1.ObjectMeta{Name: crName, Namespace: item.Namespace, Labels: map[string]string{factoryv1.CheckRunStageLabel: stage}, OwnerReferences: []metav1.OwnerReference{ownerRef(item)}},
				Spec: factoryv1.CheckRunSpec{
					WorkItemRef:   factoryv1.LocalRef{Name: item.Name, Namespace: item.Namespace},
					RepositoryRef: factoryv1.LocalRef{Name: repo, Namespace: item.Namespace},
					Check:         name,
					Commit:        run.Status.CheckCommit(),
					// A Unit's readiness covers only the modules it changed (ADR-0155).
					ScopeTier: "changed",
				},
			}
			if err := r.Create(ctx, &cr); err != nil && !apierrors.IsAlreadyExists(err) {
				return false, err
			}
			created = true
		} else if err != nil {
			return false, err
		}
	}
	return created, nil
}

// latestUnitRun returns the newest attempt for a Unit at a stage (there is one per stage-visit, but the newest wins
// after a restart).
func latestUnitRun(runs []factoryv1.AgentRun, unit string) *factoryv1.AgentRun {
	var newest *factoryv1.AgentRun
	for i := range runs {
		run := &runs[i]
		if run.Spec.Unit != unit {
			continue
		}
		if newest == nil {
			newest = run
			continue
		}
		// Within a round the attempt number orders the runs (ADR-0156), ties (infrastructure retries of the same
		// attempt) by creation time/name; across rounds, the creation time.
		if run.Labels[factoryv1.RunRoundLabel] == newest.Labels[factoryv1.RunRoundLabel] {
			if runAttempt(run) > runAttempt(newest) ||
				(runAttempt(run) == runAttempt(newest) && run.CreationTimestamp.Time.After(newest.CreationTimestamp.Time) ||
					(runAttempt(run) == runAttempt(newest) && run.CreationTimestamp.Equal(&newest.CreationTimestamp) && run.Name > newest.Name)) {
				newest = run
			}
			continue
		}
		if run.CreationTimestamp.Time.After(newest.CreationTimestamp.Time) ||
			(run.CreationTimestamp.Equal(&newest.CreationTimestamp) && run.Name > newest.Name) {
			newest = run
		}
	}
	return newest
}

// findArtifact returns the artifact a run produced for a type, or nil.
func findArtifact(artifacts []factoryv1.Artifact, run, typ string) *factoryv1.Artifact {
	for i := range artifacts {
		a := &artifacts[i]
		if a.Spec.ArtifactTypeRef.Name == typ && a.Spec.ProducedBy != nil && a.Spec.ProducedBy.Name == run {
			return a
		}
	}
	return nil
}

// findCheckRun returns the check run with the given deterministic name, or nil.
func findCheckRun(checks []factoryv1.CheckRun, name string) *factoryv1.CheckRun {
	for i := range checks {
		if checks[i].Name == name {
			return &checks[i]
		}
	}
	return nil
}

func allUnitsReady(ledger map[string]unitProgress) bool {
	if len(ledger) == 0 {
		return false
	}
	for _, p := range ledger {
		if !p.Ready {
			return false
		}
	}
	return true
}

func readySet(ledger map[string]unitProgress) map[string]bool {
	out := make(map[string]bool, len(ledger))
	for id, p := range ledger {
		if p.Ready {
			out[id] = true
		}
	}
	return out
}

func unitDiagnostic(id string, p unitProgress) string {
	if p.Diagnostic == "" {
		return fmt.Sprintf("unit %s is not ready", id)
	}
	return fmt.Sprintf("unit %s is not ready: %s", id, p.Diagnostic)
}

func contains(list []string, s string) bool {
	for _, item := range list {
		if item == s {
			return true
		}
	}
	return false
}

// unitRunName is the deterministic name of a Unit's attempt run: the first attempt keeps the round-only name, a retry
// adds `-a<n>` (ADR-0156).
func unitRunName(item *factoryv1.WorkItem, stage, unit string, attempt int) string {
	return fmt.Sprintf("%s-%s-%s-r%d%s", item.Name, stage, dnsName(unit), item.Status.Round, attemptSuffix(attempt))
}

// unitCheckNameFor is the deterministic name of a Unit attempt's readiness CheckRun: keyed by the attempt run's round
// (the item's round for a run without the label) and attempt.
func unitCheckNameFor(item *factoryv1.WorkItem, stage, unit, repository, check string, run *factoryv1.AgentRun) string {
	round := run.Labels[factoryv1.RunRoundLabel]
	if round == "" {
		round = strconv.Itoa(int(item.Status.Round))
	}
	return fmt.Sprintf("%s-%s-%s-%s-%s-r%s%s", item.Name, stage, dnsName(unit), dnsName(repository), dnsName(check), round, attemptSuffix(runAttempt(run)))
}

func attemptSuffix(attempt int) string {
	if attempt <= 1 {
		return ""
	}
	return fmt.Sprintf("-a%d", attempt)
}

// dnsName lowercases s and replaces every character that is not [a-z0-9-] with '-', so a Unit id (which may contain
// '.' or '_') is a valid Kubernetes resource name.
func dnsName(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-':
			return r
		case r >= 'A' && r <= 'Z':
			return r + ('a' - 'A')
		default:
			return '-'
		}
	}, s)
}
