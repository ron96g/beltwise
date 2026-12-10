// Package evidence builds the check-evidence artifact a verifying run reads (ADR-0157): the item's newest finished
// checks of the candidate commit, with their scope, result and a bounded log tail plus extracted failures. Pure.
package evidence

import (
	"sort"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/checkfail"
	"github.com/ron96g/beltwise/controlplane/internal/loop"
)

// Type is the ArtifactType name.
const Type = "check-evidence"

// Bounds: at most MaxChecks checks; a passed check keeps a short tail.
const (
	MaxChecks  = 50
	PassedTail = 1 << 10
)

// Content is the check-evidence artifact (its ArtifactType's schema).
type Content struct {
	Commit string  `json:"commit"`
	Checks []Check `json:"checks"`
}

// Scope is the module scope a check ran with (ADR-0155).
type Scope struct {
	Mode    string   `json:"mode"`
	Modules []string `json:"modules,omitempty"`
}

// Check is one check's evidence.
type Check struct {
	Repository string              `json:"repository"`
	Check      string              `json:"check"`
	Result     string              `json:"result"`
	ExitCode   int                 `json:"exitCode"`
	Scope      *Scope              `json:"scope,omitempty"`
	Stage      string              `json:"stage,omitempty"`
	CheckRun   string              `json:"checkRun"`
	Message    string              `json:"message,omitempty"`
	Failures   []checkfail.Failure `json:"failures,omitempty"`
	LogTail    string              `json:"logTail"`
}

// Build selects the item's finished, live (non-superseded) checks of commit, keeping only the newest round/attempt of
// each, and returns their evidence; ok is false when there is none (never fabricated). log returns a check's full log
// (the caller's transcript store or the clipped evidence).
func Build(item, commit string, checks []factoryv1.CheckRun, log func(*factoryv1.CheckRun) string) (Content, bool) {
	var cands []*factoryv1.CheckRun
	var names []string
	for i := range checks {
		cr := &checks[i]
		if cr.Spec.WorkItemRef.Name != item || cr.Spec.Commit != commit || commit == "" || factoryv1.IsSuperseded(cr.Labels) {
			continue
		}
		if cr.Status.Phase != factoryv1.CheckRunSucceeded && cr.Status.Phase != factoryv1.CheckRunFailed {
			continue
		}
		cands = append(cands, cr)
		names = append(names, cr.Name)
	}
	newest := loop.NewestAttempts(names)
	out := Content{Commit: commit, Checks: []Check{}}
	sort.Slice(cands, func(i, j int) bool { return cands[i].Name < cands[j].Name })
	for _, cr := range cands {
		if !newest[cr.Name] || len(out.Checks) >= MaxChecks {
			continue
		}
		c := Check{Repository: cr.Spec.RepositoryRef.Name, Check: cr.Spec.Check, Result: string(cr.Status.Result), ExitCode: -1,
			Stage: cr.Labels[factoryv1.CheckRunStageLabel], CheckRun: cr.Name, Message: cr.Status.Message}
		if c.Result == "" {
			c.Result = string(factoryv1.CheckFail)
		}
		if ev := cr.Status.Evidence; ev != nil {
			c.ExitCode = ev.ExitCode
		}
		if sc := cr.Status.Scope; sc != nil {
			c.Scope = &Scope{Mode: sc.Mode, Modules: sc.Modules}
		}
		full := log(cr)
		if c.Result == string(factoryv1.CheckPass) {
			c.LogTail = tail(full, PassedTail)
		} else {
			c.Failures = checkfail.Extract(full)
			c.LogTail = checkfail.Tail(full)
		}
		out.Checks = append(out.Checks, c)
	}
	return out, len(out.Checks) > 0
}

func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return "…" + s[len(s)-n:]
}
