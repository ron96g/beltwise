// Package artifact records the Artifact resources a run produces (ADR-0113). It is shared by the AgentRun controller's
// fallback path (a run that reports drafts in its result) and the `publish_artifact` tool the agent calls in-loop.
package artifact

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1alpha1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
)

// Record creates the Artifact for a run's output — idempotent, owned by the item, produced by the run — superseding an
// older artifact of the same (stage, type, unit) (ADR-0113 §1/§3, ADR-0114 §2). It returns the artifact's name. The
// format is not stored: it is the referenced ArtifactType's.
func Record(ctx context.Context, c client.Client, item *factoryv1alpha1.WorkItem, run *factoryv1alpha1.AgentRun, typ, content string) (string, error) {
	name := Name(run.Name, typ)
	var existing factoryv1alpha1.Artifact
	err := c.Get(ctx, client.ObjectKey{Namespace: run.Namespace, Name: name}, &existing)
	if err == nil {
		return name, nil // already recorded
	}
	if !apierrors.IsNotFound(err) {
		return "", err
	}
	labels := map[string]string{}
	if id := run.Labels[factoryv1alpha1.RestartSupersededLabel]; id != "" {
		// A run a restart superseded may still deliver output: it is recorded as history (superseded with the same
		// restart id) and never supersedes the live attempt's artifacts (ADR-0133 §1).
		labels[factoryv1alpha1.RestartSupersededLabel] = id
	} else if err := supersedeOlder(ctx, c, run, typ); err != nil {
		return "", err
	}
	if run.Spec.Unit != "" {
		// The Unit is recorded as a label, so a Unit's result supersedes only an older result of the same Unit
		// (ADR-0114 §2); a stage-level artifact (unit "") is unlabelled and supersedes as before.
		labels[factoryv1alpha1.ArtifactUnitLabel] = run.Spec.Unit
	}
	if run.Spec.FanOut != nil {
		// Each branch's output is its own: a branch never supersedes another branch's findings (ADR-0170 §2).
		labels[factoryv1alpha1.ArtifactBranchLabel] = branchOf(run)
	}
	artifact := factoryv1alpha1.Artifact{
		ObjectMeta: metav1.ObjectMeta{
			Name:            name,
			Namespace:       run.Namespace,
			Labels:          labels,
			OwnerReferences: []metav1.OwnerReference{ownerRef(item)},
		},
		Spec: factoryv1alpha1.ArtifactSpec{
			WorkItemRef:     run.Spec.WorkItemRef,
			Stage:           run.Spec.Stage,
			ArtifactTypeRef: factoryv1alpha1.LocalRef{Name: typ, Namespace: run.Namespace},
			Content:         content,
			ProducedBy:      &factoryv1alpha1.LocalRef{Name: run.Name, Namespace: run.Namespace},
		},
	}
	if err := c.Create(ctx, &artifact); err != nil && !apierrors.IsAlreadyExists(err) {
		return "", err
	}
	return name, nil
}

// Name is the deterministic name of the artifact a run produced for a type.
func Name(run, typ string) string { return run + "-" + resourceName(typ) }

// DeclaredOutput reports whether typ is one of the run's declared outputs (ADR-0113 §3). It is the single authorization
// check shared by the `publish_artifact` tool and the AgentRun controller's result fallback, so both paths agree: a
// reported artifact whose type the run did not declare is refused, never recorded.
func DeclaredOutput(outputs []string, typ string) bool {
	for _, o := range outputs {
		if o == typ {
			return true
		}
	}
	return false
}

// supersedeOlder marks every existing, non-superseded artifact of the same (stage, type, unit) as superseded
// (ADR-0113 §1, ADR-0114 §2). Scoping by unit keeps one Unit's result from superseding another Unit's result in the
// same stage; stage-level artifacts (unit "") are unlabelled and behave as before.
func supersedeOlder(ctx context.Context, c client.Client, run *factoryv1alpha1.AgentRun, typ string) error {
	var list factoryv1alpha1.ArtifactList
	if err := c.List(ctx, &list, client.InNamespace(run.Namespace)); err != nil {
		return err
	}
	for i := range list.Items {
		a := &list.Items[i]
		if a.Spec.WorkItemRef.Name != run.Spec.WorkItemRef.Name || a.Spec.Stage != run.Spec.Stage || a.Spec.ArtifactTypeRef.Name != typ {
			continue
		}
		if a.Labels[factoryv1alpha1.ArtifactUnitLabel] != run.Spec.Unit {
			continue
		}
		if a.Labels[factoryv1alpha1.ArtifactBranchLabel] != branchOf(run) {
			continue
		}
		if factoryv1alpha1.IsSuperseded(a.Labels) {
			continue
		}
		if a.Labels == nil {
			a.Labels = map[string]string{}
		}
		a.Labels[factoryv1alpha1.ArtifactSupersededLabel] = "true"
		if err := c.Update(ctx, a); err != nil {
			return err
		}
	}
	return nil
}

// branchOf is the fan-out branch a run belongs to, or "" (ADR-0170 §2); an each-family run is `<branch>.<family>`
// (a label value), so the families of one branch never supersede each other (ADR-0207).
func branchOf(run *factoryv1alpha1.AgentRun) string {
	if run.Spec.FanOut == nil {
		return ""
	}
	if run.Spec.FanOut.Family != "" {
		return labelValue(run.Spec.FanOut.Branch + "." + run.Spec.FanOut.Family)
	}
	return run.Spec.FanOut.Branch
}

// labelValue keeps a branch label within Kubernetes' 63-character label limit, deterministically (a hash suffix).
func labelValue(v string) string {
	const maxLabel = 63
	if len(v) <= maxLabel {
		return v
	}
	sum := sha256.Sum256([]byte(v))
	return strings.TrimRight(v[:maxLabel-9], "-._") + "-" + hex.EncodeToString(sum[:4])
}

// ownerRef is the WorkItem controller reference the artifact is owned by (cascade delete with the item).
func ownerRef(item *factoryv1alpha1.WorkItem) metav1.OwnerReference {
	controller := true
	return metav1.OwnerReference{
		APIVersion: factoryv1alpha1.GroupVersion.String(),
		Kind:       "WorkItem",
		Name:       item.Name,
		UID:        item.UID,
		Controller: &controller,
	}
}

// resourceName lowercases s and replaces every character that is not [a-z0-9.-] with '-', so it is a valid resource name.
func resourceName(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-', r == '.':
			return r
		case r >= 'A' && r <= 'Z':
			return r + ('a' - 'A')
		default:
			return '-'
		}
	}, s)
}

// Missing returns the run's declared outputs that have no recorded Artifact (ADR-0176 §2/§3), in declaration order. It
// is the one definition of "recorded" shared by finish's ledger query and the AgentRun controller's backstop.
func Missing(ctx context.Context, c client.Reader, run *factoryv1alpha1.AgentRun) ([]string, error) {
	var missing []string
	for _, typ := range run.Spec.Outputs {
		var a factoryv1alpha1.Artifact
		err := c.Get(ctx, client.ObjectKey{Namespace: run.Namespace, Name: Name(run.Name, typ)}, &a)
		switch {
		case apierrors.IsNotFound(err):
			missing = append(missing, typ)
		case err != nil:
			return nil, err
		}
	}
	return missing, nil
}
