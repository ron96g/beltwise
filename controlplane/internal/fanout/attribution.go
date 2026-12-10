package fanout

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
)

// Ref cites one branch finding (ADR-0170 §4). The judge names the branch and the finding only; Family is the observed
// model family the control plane writes at publish (MM1, ADR-0188 §2) — an agent never supplies it.
type Ref struct {
	Branch    string `json:"branch"`
	FindingID string `json:"findingId"`
	Family    string `json:"family,omitempty"`
}

// Dropped is a branch finding the judge did not keep, with its reason.
type Dropped struct {
	Branch    string `json:"branch"`
	FindingID string `json:"findingId"`
	Reason    string `json:"reason"`
}

type judged struct {
	Findings []struct {
		RaisedBy []Ref `json:"raisedBy"`
	} `json:"findings"`
	Dropped []Dropped `json:"dropped"`
}

// FindingIDs reads a branch-findings artifact's finding ids.
func FindingIDs(content string) []string {
	var bf struct {
		Findings []struct {
			ID string `json:"id"`
		} `json:"findings"`
	}
	if json.Unmarshal([]byte(content), &bf) != nil {
		return nil
	}
	ids := make([]string, 0, len(bf.Findings))
	for _, f := range bf.Findings {
		ids = append(ids, f.ID)
	}
	return ids
}

// CheckAttribution checks a judge's report against the round's branch findings (branch → finding ids): every finding
// cites at least one branch finding, every cited or dropped finding exists, no family is supplied, and every branch
// finding is kept or dropped (no silent loss). It returns the violations, sorted.
func CheckAttribution(report string, branches map[string][]string) []string {
	var r judged
	if err := json.Unmarshal([]byte(report), &r); err != nil {
		return []string{"the report is not JSON: " + err.Error()}
	}
	known := map[string]bool{}
	for b, ids := range branches {
		for _, id := range ids {
			known[b+"/"+id] = true
		}
	}
	covered := map[string]bool{}
	var v []string
	check := func(where, branch, id string) {
		if _, ok := branches[branch]; !ok {
			v = append(v, fmt.Sprintf("%s: branch %q is not a branch of this round (branches: %s)", where, branch, names(branches)))
			return
		}
		if !known[branch+"/"+id] {
			v = append(v, fmt.Sprintf("%s: branch %q has no finding %q", where, branch, id))
			return
		}
		covered[branch+"/"+id] = true
	}
	for i, f := range r.Findings {
		where := fmt.Sprintf("/findings/%d/raisedBy", i)
		if len(f.RaisedBy) == 0 {
			v = append(v, where+": every finding names the branch finding(s) it comes from")
		}
		for _, ref := range f.RaisedBy {
			if ref.Family != "" {
				v = append(v, where+": family is observed and written by the factory; cite the branch and finding only")
			}
			check(where, ref.Branch, ref.FindingID)
		}
	}
	for i, d := range r.Dropped {
		check(fmt.Sprintf("/dropped/%d", i), d.Branch, d.FindingID)
	}
	for key := range known {
		if !covered[key] {
			v = append(v, fmt.Sprintf("branch finding %s is neither kept (raisedBy) nor dropped with a reason", key))
		}
	}
	sort.Strings(v)
	return v
}

// CheckNoAttribution refuses raisedBy and dropped in a report not produced by a judge of a fan-out step.
func CheckNoAttribution(report string) []string {
	var r judged
	if json.Unmarshal([]byte(report), &r) != nil {
		return nil
	}
	var v []string
	for i, f := range r.Findings {
		if len(f.RaisedBy) > 0 {
			v = append(v, fmt.Sprintf("/findings/%d/raisedBy: only a judge of a fan-out step cites branches", i))
		}
	}
	if len(r.Dropped) > 0 {
		v = append(v, "/dropped: only a judge of a fan-out step lists dropped branch findings")
	}
	return v
}

func names(branches map[string][]string) string {
	out := make([]string, 0, len(branches))
	for b := range branches {
		out = append(out, b)
	}
	sort.Strings(out)
	b, _ := json.Marshal(out)
	return string(b)
}

// Validator is the judge's publish-time attribution check (ADR-0170 §4), registered for the judged report types.
type Validator struct {
	Client client.Reader
}

// Validate implements the publish validator: a run reading branch findings is a judge and must attribute; any other
// run must not.
func (v *Validator) Validate(ctx context.Context, item *factoryv1.WorkItem, run *factoryv1.AgentRun, _ string, content string) ([]string, map[string]any, error) {
	var from []factoryv1.StepInputSpec
	for _, in := range run.Spec.InputsFrom {
		if in.Type == FindingsType {
			from = append(from, in)
		}
	}
	if len(from) == 0 {
		return CheckNoAttribution(content), nil, nil
	}
	branches := map[string][]string{}
	for _, in := range from {
		outs, err := Collect(ctx, v.Client, run.Namespace, item.Name, run.Spec.Stage, in.From, in.Type)
		if err != nil {
			return nil, nil, err
		}
		for _, o := range outs {
			if o.Phase != factoryv1.RunSucceeded || o.Artifact == nil {
				continue
			}
			branches[o.ID] = FindingIDs(o.Artifact.Spec.Content)
		}
	}
	violations := CheckAttribution(content, branches)
	if len(violations) == 0 {
		return nil, nil, nil
	}
	return violations, map[string]any{"repair": "cite each kept finding's branch findings in raisedBy [{branch, findingId}] and list every other branch finding under dropped [{branch, findingId, reason}], then call publish_artifact again"}, nil
}

// FamilyStamper writes each judge finding's raisedBy[].family from the cited branch run's observed model family at
// publish (ADR-0188 §2, rule 14). It runs after the Validator accepted the attribution; a report from a run that is not
// a judge is returned unchanged.
type FamilyStamper struct {
	Client client.Reader
}

// Enrich implements the publish enricher.
func (s *FamilyStamper) Enrich(ctx context.Context, item *factoryv1.WorkItem, run *factoryv1.AgentRun, _ string, content string) (string, error) {
	families := map[string]string{}
	judge := false
	for _, in := range run.Spec.InputsFrom {
		if in.Type != FindingsType {
			continue
		}
		judge = true
		outs, err := Collect(ctx, s.Client, run.Namespace, item.Name, run.Spec.Stage, in.From, in.Type)
		if err != nil {
			return "", err
		}
		for _, o := range outs {
			families[o.ID] = o.Family
		}
	}
	if !judge {
		return content, nil
	}
	return StampFamilies(content, families)
}

// StampFamilies sets findings[].raisedBy[].family from families (branch id → family), keeping every other field. A
// cited each-family id `<branch>@<family>` is recorded as the declared branch plus its observed family (ADR-0207), so
// agreement across families reads as one branch raised by several families.
func StampFamilies(content string, families map[string]string) (string, error) {
	var doc map[string]any
	if err := json.Unmarshal([]byte(content), &doc); err != nil {
		return "", err
	}
	findings, _ := doc["findings"].([]any)
	for _, f := range findings {
		fm, _ := f.(map[string]any)
		refs, _ := fm["raisedBy"].([]any)
		for _, r := range refs {
			rm, _ := r.(map[string]any)
			if rm == nil {
				continue
			}
			// Only an observed family is kept: anything the model wrote is dropped first (rule 14).
			delete(rm, "family")
			branch, _ := rm["branch"].(string)
			if fam := families[branch]; fam != "" {
				rm["family"] = fam
				if declared := strings.TrimSuffix(branch, "@"+fam); declared != branch {
					rm["branch"] = declared
				}
			}
		}
	}
	out, err := json.Marshal(doc)
	return string(out), err
}
