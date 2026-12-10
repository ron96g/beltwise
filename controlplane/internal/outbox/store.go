package outbox

import (
	"context"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1alpha1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
)

// LabelAction and LabelSource index OutboxMessages by the action and the source, so an operator can list them
// (`kubectl get outboxmessages -l factory.ai-dlc.io/action=comment`).
const (
	LabelAction = "factory.ai-dlc.io/action"
	LabelSource = "factory.ai-dlc.io/source"
	LabelStage  = "factory.ai-dlc.io/stage"
)

// StoreOutbox enqueues effects as OutboxMessage resources. The message name is the key, so a duplicate enqueue is a
// no-op (AlreadyExists is success): enqueuing is idempotent (ADR-0104 §1).
type StoreOutbox struct {
	Client client.Client
}

// Enqueue creates the OutboxMessage named after the message key. An existing message is not an error.
func (s *StoreOutbox) Enqueue(ctx context.Context, m Message) error {
	labels := map[string]string{LabelAction: m.Action}
	msg := &factoryv1alpha1.OutboxMessage{
		ObjectMeta: metav1.ObjectMeta{
			Name:      m.Key,
			Namespace: m.Namespace,
			Labels:    labels,
		},
		Spec: factoryv1alpha1.OutboxMessageSpec{
			Action:     m.Action,
			ExternalID: m.ExternalID,
			Payload:    runtime.RawExtension{Raw: m.Payload},
		},
	}
	if m.Stage != "" {
		labels[LabelStage] = m.Stage
	}
	if m.Source != "" {
		labels[LabelSource] = m.Source
		msg.Spec.SourceRef = &factoryv1alpha1.LocalRef{Name: m.Source, Namespace: m.Namespace}
	}
	if m.Owner != nil {
		msg.OwnerReferences = []metav1.OwnerReference{*m.Owner}
	}
	if err := s.Client.Create(ctx, msg); err != nil && !apierrors.IsAlreadyExists(err) {
		return err
	}
	return nil
}
