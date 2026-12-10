package planvalidate

import (
	"context"
	"encoding/json"
	"fmt"

	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/retro"
)

// RetroBaselines fills every action item's expectedEffect.baseline and the report's previousEffects from the item's
// newest retrospective-evidence (ADR-0196 §2): the baseline is the factory's measurement, never the agent's.
type RetroBaselines struct {
	Client client.Reader
}

// Enrich implements tools.ArtifactEnricher.
func (b *RetroBaselines) Enrich(ctx context.Context, item *factoryv1.WorkItem, _ *factoryv1.AgentRun, _, content string) (string, error) {
	var list factoryv1.ArtifactList
	if err := b.Client.List(ctx, &list, client.InNamespace(item.Namespace)); err != nil {
		return "", err
	}
	var newest *factoryv1.Artifact
	for i := range list.Items {
		a := &list.Items[i]
		if a.Spec.WorkItemRef.Name != item.Name || a.Spec.ArtifactTypeRef.Name != retro.EvidenceType || factoryv1.IsSuperseded(a.Labels) {
			continue
		}
		if newest == nil || a.CreationTimestamp.After(newest.CreationTimestamp.Time) ||
			(a.CreationTimestamp.Equal(&newest.CreationTimestamp) && a.Name > newest.Name) {
			newest = a
		}
	}
	// No evidence: every baseline is "no baseline" (zero samples), never the agent's number.
	var ev retro.Content
	if newest != nil {
		if err := json.Unmarshal([]byte(newest.Spec.Content), &ev); err != nil {
			return "", fmt.Errorf("parse %s %s: %w", retro.EvidenceType, newest.Name, err)
		}
	}
	return retro.FillBaselines(content, ev)
}
