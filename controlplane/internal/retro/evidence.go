package retro

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/decisions"
	"github.com/ron96g/beltwise/controlplane/internal/redact"
)

// ArtifactType names.
const (
	EvidenceType    = "retrospective-evidence"
	ReportType      = "retrospective-report"
	ActionItemsType = "accepted-action-items"
)

// Bounds (ADR-0196 §1): the evidence stays readable; a cut sets `truncated`.
const (
	DefaultWindow     = 7 * 24 * time.Hour
	MaxItems          = 100
	MaxGroups         = 60
	MaxPerGroup       = 20
	MaxMetrics        = 300
	DefaultMinSamples = 5
	// MaxLookBack bounds how far back an earlier action item is measured (and transcripts are read).
	MaxLookBack = 90 * 24 * time.Hour
	// ChangeThreshold is the relative change that counts as improved or regressed.
	ChangeThreshold = 0.10
)

var windowLine = regexp.MustCompile(`(?mi)^\s*window:\s*(\d{1,3})d\s*$`)

// Window is the retrospective's window: a `window: <n>d` line in the item's description, else DefaultWindow.
func Window(description string) time.Duration {
	if m := windowLine.FindStringSubmatch(description); m != nil {
		if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
			return time.Duration(n) * 24 * time.Hour
		}
	}
	return DefaultWindow
}

// Content is the retrospective-evidence artifact (its ArtifactType's schema).
type Content struct {
	Window                 WindowInfo       `json:"window"`
	ExcludedWorkflow       string           `json:"excludedWorkflow"`
	Items                  []ItemSummary    `json:"items"`
	Groups                 []Group          `json:"groups"`
	AnsweredClarifications int              `json:"answeredClarifications"`
	Metrics                []MetricRow      `json:"metrics"`
	PreviousActionItems    []PreviousEffect `json:"previousActionItems"`
	Thresholds             string           `json:"thresholds"`
	// TranscriptUnavailable are window runs whose observed record could not be read; publish-refusals excludes them.
	TranscriptUnavailable []string `json:"transcriptUnavailable"`
	Truncated             bool     `json:"truncated"`
}

// WindowInfo is the window the evidence covers.
type WindowInfo struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
	Days int       `json:"days"`
}

// ItemSummary is one item of the window.
type ItemSummary struct {
	Item     string `json:"item"`
	Workflow string `json:"workflow"`
	Phase    string `json:"phase"`
	Message  string `json:"message,omitempty"`
	Runs     int    `json:"runs"`
}

// Group is the record of one workflow stage and agent.
type Group struct {
	Workflow     string         `json:"workflow"`
	Stage        string         `json:"stage"`
	Agent        string         `json:"agent,omitempty"`
	Runs         []string       `json:"runs"`
	MaxAttempts  int            `json:"maxAttempts"`
	Rejections   []Rejection    `json:"rejections"`
	Feedback     []FeedbackNote `json:"feedback"`
	Refusals     []Refusal      `json:"refusals"`
	FailedChecks []FailedCheck  `json:"failedChecks"`
	Stopped      []StoppedItem  `json:"stopped"`
}

// Rejection is a rejected gate with the human's reason.
type Rejection struct {
	Approval string `json:"approval"`
	Item     string `json:"item"`
	Reason   string `json:"reason"`
}

// FeedbackNote is a submitted human feedback note.
type FeedbackNote struct {
	Feedback string `json:"feedback"`
	Item     string `json:"item"`
	Run      string `json:"run,omitempty"`
	Quote    string `json:"quote,omitempty"`
	Comment  string `json:"comment"`
}

// FailedCheck is a failed CheckRun.
type FailedCheck struct {
	CheckRun     string `json:"checkRun"`
	Item         string `json:"item"`
	Check        string `json:"check"`
	FailureClass string `json:"failureClass,omitempty"`
	Message      string `json:"message,omitempty"`
}

// StoppedItem is an item that ended Blocked or Failed at the stage.
type StoppedItem struct {
	Item    string `json:"item"`
	Phase   string `json:"phase"`
	Message string `json:"message"`
}

// MetricRow is a registered metric's value for a scope over the window: the baseline an action item may cite.
type MetricRow struct {
	Metric   string   `json:"metric"`
	Scope    Scope    `json:"scope"`
	Value    float64  `json:"value"`
	Samples  int      `json:"samples"`
	Versions []string `json:"versions,omitempty"`
}

// Input is everything Build reads besides the namespace's record.
type Input struct {
	Item     string // the retrospective item
	Workflow string // its workflow: items of it are excluded from the window
	Now      time.Time
	Window   time.Duration
}

// Build is the retrospective's evidence. It is never fabricated: an empty window yields empty sets.
func Build(in Input, all *Data) Content {
	from := in.Now.Add(-in.Window)
	excluded := map[string]bool{}
	for _, i := range all.Items {
		if i.Spec.WorkflowRef != nil && i.Spec.WorkflowRef.Name == in.Workflow {
			excluded[i.Name] = true
		}
	}
	excluded[in.Item] = true
	w := windowed(all, from, excluded)
	out := Content{
		Window:           WindowInfo{From: from.UTC(), To: in.Now.UTC(), Days: int(in.Window.Hours() / 24)},
		ExcludedWorkflow: in.Workflow,
		Items:            []ItemSummary{}, Groups: []Group{}, Metrics: []MetricRow{}, TranscriptUnavailable: []string{},
		Thresholds: fmt.Sprintf("every metric is lower-is-better; improved: at or below target, or %.0f%% below the baseline; regressed: %.0f%% above it; insufficient-data: fewer samples than minSamples (default %d) on the new version; not-applied: the change is neither merged nor a new definition version ran",
			ChangeThreshold*100, ChangeThreshold*100, DefaultMinSamples),
	}
	runsPerItem := map[string]int{}
	for _, r := range w.Runs {
		runsPerItem[r.Spec.WorkItemRef.Name]++
	}
	for _, i := range w.Items {
		if len(out.Items) >= MaxItems {
			out.Truncated = true
			break
		}
		s := ItemSummary{Item: i.Name, Phase: string(i.Status.Phase), Runs: runsPerItem[i.Name]}
		if i.Spec.WorkflowRef != nil {
			s.Workflow = i.Spec.WorkflowRef.Name
		}
		if i.Status.Phase == "Blocked" || i.Status.Phase == "Failed" {
			s.Message = text(i.Status.Message)
		}
		out.Items = append(out.Items, s)
	}
	out.Groups, out.Truncated = groups(w, out.Truncated)
	for _, c := range w.Clarifications {
		if len(c.Spec.Answers) > 0 || len(c.Spec.DecisionAnswers) > 0 {
			out.AnsweredClarifications++
		}
	}
	for i := range w.Runs {
		if w.Unavailable[w.Runs[i].Name] {
			if len(out.TranscriptUnavailable) >= MaxItems {
				out.Truncated = true
				break
			}
			out.TranscriptUnavailable = append(out.TranscriptUnavailable, w.Runs[i].Name)
		}
	}
	sort.Strings(out.TranscriptUnavailable)
	out.Metrics, out.Truncated = metricTable(w, out.Truncated)
	return out
}

// windowed is the record of the window: resources created since from, of non-excluded items.
func windowed(all *Data, from time.Time, excluded map[string]bool) *Data {
	keep := func(item string, t time.Time) bool { return !excluded[item] && !t.Before(from) }
	w := &Data{Publishes: map[string]map[string]int{}, Unavailable: all.Unavailable}
	for _, i := range all.Items {
		if keep(i.Name, i.CreationTimestamp.Time) {
			w.Items = append(w.Items, i)
		}
	}
	for _, r := range all.Runs {
		if keep(r.Spec.WorkItemRef.Name, r.CreationTimestamp.Time) {
			w.Runs = append(w.Runs, r)
			w.Publishes[r.Name] = all.Publishes[r.Name]
		}
	}
	for _, a := range all.Approvals {
		if keep(a.Spec.WorkItemRef.Name, a.CreationTimestamp.Time) {
			w.Approvals = append(w.Approvals, a)
		}
	}
	for _, f := range all.Feedback {
		if keep(f.Spec.WorkItemRef.Name, f.CreationTimestamp.Time) {
			w.Feedback = append(w.Feedback, f)
		}
	}
	for _, c := range all.Clarifications {
		if keep(c.Spec.WorkItemRef.Name, c.CreationTimestamp.Time) {
			w.Clarifications = append(w.Clarifications, c)
		}
	}
	for _, c := range all.Checks {
		if keep(c.Spec.WorkItemRef.Name, c.CreationTimestamp.Time) {
			w.Checks = append(w.Checks, c)
		}
	}
	for _, x := range all.Refusals {
		if _, ok := w.Publishes[x.Run]; ok {
			w.Refusals = append(w.Refusals, x)
		}
	}
	// Runs of an item created before the window still resolve their workflow.
	w.workflows = map[string]string{}
	for _, i := range all.Items {
		if i.Spec.WorkflowRef != nil {
			w.workflows[i.Name] = i.Spec.WorkflowRef.Name
		}
	}
	return w
}

func groups(w *Data, truncated bool) ([]Group, bool) {
	byKey := map[string]*Group{}
	get := func(wf, stage, agent string) *Group {
		k := wf + "\x00" + stage + "\x00" + agent
		if g, ok := byKey[k]; ok {
			return g
		}
		g := &Group{Workflow: wf, Stage: stage, Agent: agent, Runs: []string{}, Rejections: []Rejection{}, Feedback: []FeedbackNote{},
			Refusals: []Refusal{}, FailedChecks: []FailedCheck{}, Stopped: []StoppedItem{}}
		byKey[k] = g
		return g
	}
	add := func(n int) bool {
		if n >= MaxPerGroup {
			truncated = true
			return false
		}
		return true
	}
	runAgent := map[string]*Group{}
	attempts := map[string]int{}
	for i := range w.Runs {
		r := &w.Runs[i]
		g := get(w.workflowOf(r.Spec.WorkItemRef.Name), r.Spec.Stage, r.Spec.AgentRef.Name)
		runAgent[r.Name] = g
		attempts[attemptKey(r)]++
		if n := attempts[attemptKey(r)]; n > g.MaxAttempts {
			g.MaxAttempts = n
		}
		if add(len(g.Runs)) {
			g.Runs = append(g.Runs, r.Name)
		}
	}
	for _, a := range w.Approvals {
		if a.Spec.Decision != "reject" {
			continue
		}
		wf := a.Spec.Workflow
		if wf == "" {
			wf = w.workflowOf(a.Spec.WorkItemRef.Name)
		}
		g := get(wf, a.Spec.Stage, "")
		if add(len(g.Rejections)) {
			g.Rejections = append(g.Rejections, Rejection{Approval: a.Name, Item: a.Spec.WorkItemRef.Name, Reason: text(a.Spec.Comment)})
		}
	}
	for _, f := range w.Feedback {
		if !f.Spec.Submitted {
			continue
		}
		g := runAgent[f.Spec.ProducedBy.Run]
		if g == nil {
			g = get(w.workflowOf(f.Spec.WorkItemRef.Name), f.Spec.ProducedBy.Stage, f.Spec.ProducedBy.Agent)
		}
		if add(len(g.Feedback)) {
			g.Feedback = append(g.Feedback, FeedbackNote{Feedback: f.Name, Item: f.Spec.WorkItemRef.Name, Run: f.Spec.ProducedBy.Run,
				Quote: clip(text(f.Spec.Quote), 300), Comment: clip(text(f.Spec.Comment), 600)})
		}
	}
	for _, x := range w.Refusals {
		g := runAgent[x.Run]
		if g != nil && add(len(g.Refusals)) {
			x.Violations = texts(x.Violations)
			g.Refusals = append(g.Refusals, x)
		}
	}
	for _, c := range w.Checks {
		if c.Status.Phase != factoryv1.CheckRunFailed {
			continue
		}
		g := get(w.workflowOf(c.Spec.WorkItemRef.Name), c.Labels[factoryv1.CheckRunStageLabel], "")
		if add(len(g.FailedChecks)) {
			g.FailedChecks = append(g.FailedChecks, FailedCheck{CheckRun: c.Name, Item: c.Spec.WorkItemRef.Name, Check: c.Spec.Check,
				FailureClass: c.Status.FailureClass, Message: clip(text(c.Status.Message), 300)})
		}
	}
	for _, i := range w.Items {
		if i.Status.Phase != "Blocked" && i.Status.Phase != "Failed" {
			continue
		}
		wf := ""
		if i.Spec.WorkflowRef != nil {
			wf = i.Spec.WorkflowRef.Name
		}
		g := get(wf, i.Status.Stage, "")
		if add(len(g.Stopped)) {
			g.Stopped = append(g.Stopped, StoppedItem{Item: i.Name, Phase: string(i.Status.Phase), Message: clip(text(i.Status.Message), 400)})
		}
	}
	out := make([]Group, 0, len(byKey))
	for _, g := range byKey {
		out = append(out, *g)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Workflow != b.Workflow {
			return a.Workflow < b.Workflow
		}
		if a.Stage != b.Stage {
			return a.Stage < b.Stage
		}
		return a.Agent < b.Agent
	})
	if len(out) > MaxGroups {
		out, truncated = out[:MaxGroups], true
	}
	return out, truncated
}

// scopes are the scopes the window's record names.
func scopes(w *Data) []Scope {
	seen := map[Scope]bool{}
	for i := range w.Runs {
		r := &w.Runs[i]
		wf := w.workflowOf(r.Spec.WorkItemRef.Name)
		seen[Scope{ScopeAgent, r.Spec.AgentRef.Name}] = true
		seen[Scope{ScopeStage, wf + "/" + r.Spec.Stage}] = true
		seen[Scope{ScopeWorkflow, wf}] = true
		for _, s := range runSkills(r) {
			seen[Scope{ScopeSkill, s}] = true
		}
		for t := range w.Publishes[r.Name] {
			seen[Scope{ScopeArtifactType, t}] = true
		}
	}
	for _, a := range w.Approvals {
		wf := a.Spec.Workflow
		if wf == "" {
			wf = w.workflowOf(a.Spec.WorkItemRef.Name)
		}
		seen[Scope{ScopeStage, wf + "/" + a.Spec.Stage}] = true
	}
	out := make([]Scope, 0, len(seen))
	for s := range seen {
		if s.Name != "" && s.Name != "/" {
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// versions are the recorded content hashes of an agent or skill among the runs.
func versions(runs []factoryv1.AgentRun, s Scope) []string {
	kind := map[string]string{ScopeAgent: "Agent", ScopeSkill: "Skill"}[s.Kind]
	if kind == "" {
		return nil
	}
	seen := map[string]bool{}
	for _, r := range runs {
		for _, d := range r.Status.Definitions {
			if d.Kind == kind && d.Name == s.Name {
				seen[d.Hash] = true
			}
		}
	}
	out := make([]string, 0, len(seen))
	for h := range seen {
		out = append(out, h)
	}
	sort.Strings(out)
	return out
}

func metricTable(w *Data, truncated bool) ([]MetricRow, bool) {
	out := []MetricRow{}
	for _, s := range scopes(w) {
		for _, name := range MetricNames() {
			v, ok := Metrics[name].Compute(w, s, Filter{})
			if !ok || v.Samples == 0 {
				continue
			}
			if len(out) >= MaxMetrics {
				return out, true
			}
			out = append(out, MetricRow{Metric: name, Scope: s, Value: v.Value, Samples: v.Samples, Versions: versions(w.Runs, s)})
		}
	}
	return out, truncated
}

// Lookup is the metric row of the table for a metric and scope.
func Lookup(rows []MetricRow, metric string, s Scope) (MetricRow, bool) {
	for _, r := range rows {
		if r.Metric == metric && r.Scope == s {
			return r, true
		}
	}
	return MetricRow{}, false
}

func text(s string) string { return redact.String(s) }

func texts(in []string) []string {
	out := make([]string, len(in))
	for i, s := range in {
		out[i] = text(s)
	}
	return out
}

// ---- action items ----

// Effect is an action item's expected effect: a registered metric over a scope, a target and the factory-filled
// baseline (never the agent's).
type Effect struct {
	Metric     string    `json:"metric"`
	Scope      Scope     `json:"scope"`
	Target     float64   `json:"target"`
	MinSamples int       `json:"minSamples,omitempty"`
	Baseline   *Baseline `json:"baseline,omitempty"`
}

// Baseline is the metric's value when the action item was proposed, from the evidence.
type Baseline struct {
	Value    float64  `json:"value"`
	Samples  int      `json:"samples"`
	Versions []string `json:"versions,omitempty"`
}

// ActionItem is one decision of a retrospective report's sheet, with its action-item fields.
type ActionItem struct {
	ID             string   `json:"id"`
	Question       string   `json:"question,omitempty"`
	Target         Scope    `json:"target"`
	Problem        string   `json:"problem,omitempty"`
	Evidence       []string `json:"evidence,omitempty"`
	Proposal       string   `json:"proposal,omitempty"`
	ExpectedEffect *Effect  `json:"expectedEffect,omitempty"`
	// Choice and Note are the human's decision (accept, or other with the edit).
	Choice string `json:"choice,omitempty"`
	Note   string `json:"note,omitempty"`
}

// ActionItems reads every action item the item's live reports carry (decisions[] and resolved[]); the newest full
// entry per id wins. reports are in creation order.
func ActionItems(reports []factoryv1.Artifact) map[string]ActionItem {
	out := map[string]ActionItem{}
	for _, a := range reports {
		var doc struct {
			Decisions []ActionItem `json:"decisions"`
			Resolved  []ActionItem `json:"resolved"`
		}
		if json.Unmarshal([]byte(a.Spec.Content), &doc) != nil {
			continue
		}
		for _, x := range append(doc.Decisions, doc.Resolved...) {
			if x.Proposal == "" && out[x.ID].Proposal != "" {
				continue
			}
			x.Choice, x.Note = "", ""
			out[x.ID] = x
		}
	}
	return out
}

// Accepted are the action items a human accepted (or edited: `other` with a note), in id order; rejected and
// undecided ones are never included.
func Accepted(reports []factoryv1.Artifact, ledger decisions.Ledger) []ActionItem {
	all := ActionItems(reports)
	out := []ActionItem{}
	for _, id := range ledger.IDs() {
		e := ledger[id]
		x, ok := all[id]
		if !ok || e.Choice == "reject" {
			continue
		}
		x.Choice, x.Note = e.Choice, e.Note
		if x.Choice == "" {
			x.Choice = "other"
		}
		out = append(out, x)
	}
	return out
}

// FillBaselines sets every action item's expectedEffect.baseline in a report from the evidence's metric table,
// replacing whatever the agent wrote (a metric/scope the table lacks gets a zero-sample baseline: no data), and the
// report's previousEffects from the evidence's measured verdicts — the factory's record, never the agent's claim.
func FillBaselines(content string, ev Content) (string, error) {
	rows := ev.Metrics
	var doc map[string]any
	if err := json.Unmarshal([]byte(content), &doc); err != nil {
		return content, nil
	}
	for _, key := range []string{"decisions", "resolved"} {
		list, _ := doc[key].([]any)
		for _, e := range list {
			m, _ := e.(map[string]any)
			eff, _ := m["expectedEffect"].(map[string]any)
			if eff == nil {
				continue
			}
			metric, _ := eff["metric"].(string)
			sc, _ := eff["scope"].(map[string]any)
			kind, _ := sc["kind"].(string)
			name, _ := sc["name"].(string)
			b := Baseline{Versions: []string{}}
			if r, ok := Lookup(rows, metric, Scope{kind, name}); ok {
				b = Baseline{Value: r.Value, Samples: r.Samples, Versions: r.Versions}
				if b.Versions == nil {
					b.Versions = []string{}
				}
			}
			eff["baseline"] = b
			// The console shows the metric by its registered display (ADR-0196 §3), never a hard-coded label.
			if def, ok := Metrics[metric]; ok {
				eff["display"] = def.Display(Scope{kind, name})
			}
		}
	}
	prev := ev.PreviousActionItems
	if prev == nil {
		prev = []PreviousEffect{}
	}
	doc["previousEffects"] = prev
	out, err := json.Marshal(doc)
	return string(out), err
}

// ---- previous action items ----

// Previous is an earlier retrospective: its accepted action items, when they were decided, and whether its pull
// request merged.
type Previous struct {
	Item    string
	Merged  bool
	Decided time.Time
	Items   []ActionItem
}

// PreviousEffect is the measured effect of an earlier accepted action item.
type PreviousEffect struct {
	Retrospective string  `json:"retrospective"`
	ActionItem    string  `json:"actionItem"`
	Proposal      string  `json:"proposal"`
	Metric        string  `json:"metric"`
	Scope         Scope   `json:"scope"`
	Baseline      Value   `json:"baseline"`
	Target        float64 `json:"target"`
	Current       Value   `json:"current"`
	MinSamples    int     `json:"minSamples"`
	Verdict       string  `json:"verdict"`
	// Display is the metric's registered display for its scope (ADR-0196 §3).
	Display *Display `json:"display,omitempty"`
}

// Verdicts.
const (
	Improved         = "improved"
	Regressed        = "regressed"
	NoChange         = "no-change"
	InsufficientData = "insufficient-data"
	NotApplied       = "not-applied"
)

// Compare measures each earlier accepted action item with an expected effect against the record since it was decided,
// on the new definition version (runs that recorded a baseline version are excluded).
func Compare(prev []Previous, all *Data) []PreviousEffect {
	out := []PreviousEffect{}
	for _, p := range prev {
		for _, x := range p.Items {
			eff := x.ExpectedEffect
			if eff == nil || eff.Baseline == nil || Metrics[eff.Metric].Compute == nil {
				continue
			}
			min := eff.MinSamples
			if min <= 0 {
				min = DefaultMinSamples
			}
			old := map[string]bool{}
			for _, h := range eff.Baseline.Versions {
				old[h] = true
			}
			pe := PreviousEffect{Retrospective: p.Item, ActionItem: x.ID, Proposal: clip(x.Proposal, 300), Metric: eff.Metric, Scope: eff.Scope,
				Baseline: Value{eff.Baseline.Value, eff.Baseline.Samples}, Target: eff.Target, MinSamples: min}
			disp := Metrics[eff.Metric].Display(eff.Scope)
			pe.Display = &disp
			f := Filter{Since: p.Decided, OldHashes: old}
			if !p.Merged && !newVersionRan(all, eff.Scope, f) {
				pe.Verdict = NotApplied
				out = append(out, pe)
				continue
			}
			cur, _ := Metrics[eff.Metric].Compute(all, eff.Scope, f)
			pe.Current = cur
			pe.Verdict = Verdict(pe.Baseline.Value, eff.Target, cur, min)
			out = append(out, pe)
		}
	}
	return out
}

// newVersionRan reports whether a run of the scope's agent/skill used a version other than the baseline's.
func newVersionRan(all *Data, s Scope, f Filter) bool {
	if s.Kind != ScopeAgent && s.Kind != ScopeSkill || len(f.OldHashes) == 0 {
		return false
	}
	for _, r := range all.scopedRuns(s, f) {
		if len(r.Status.Definitions) > 0 {
			return true
		}
	}
	return false
}

// Verdict compares a lower-is-better metric's current value with its baseline and target.
func Verdict(base, target float64, cur Value, minSamples int) string {
	if cur.Samples < minSamples {
		return InsufficientData
	}
	switch {
	case cur.Value < base && (cur.Value <= target || base > 0 && (cur.Value-base)/base <= -ChangeThreshold):
		return Improved
	case base == 0 && cur.Value > 0, base > 0 && (cur.Value-base)/base >= ChangeThreshold:
		return Regressed
	}
	return NoChange
}

// EffectsTable is the pull request's "Expected effects" section: each accepted action item's metric, scope, the
// factory's baseline and the target. Empty when no accepted item has an expected effect.
func EffectsTable(items []ActionItem) string {
	var rows []string
	for _, x := range items {
		e := x.ExpectedEffect
		if e == nil {
			continue
		}
		base := "no data"
		if e.Baseline != nil && e.Baseline.Samples > 0 {
			base = fmt.Sprintf("%g (n=%d)", e.Baseline.Value, e.Baseline.Samples)
		}
		rows = append(rows, fmt.Sprintf("| %s | %s | %s %s | %s | %g |", x.ID, e.Metric, e.Scope.Kind, e.Scope.Name, base, e.Target))
	}
	if len(rows) == 0 {
		return ""
	}
	return "## Expected effects\n\nMeasured by the factory from its observed record (ADR-0196); every metric is lower-is-better.\n\n" +
		"| Action item | Metric | Scope | Baseline | Target |\n|---|---|---|---|---|\n" + strings.Join(rows, "\n") + "\n"
}
