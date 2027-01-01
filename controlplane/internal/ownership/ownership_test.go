package ownership

import (
	"context"
	"encoding/json"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/auth"
)

func testClient(t *testing.T, objs ...client.Object) client.Client {
	t.Helper()
	s := runtime.NewScheme()
	_ = clientgoscheme.AddToScheme(s)
	_ = factoryv1.AddToScheme(s)
	return fake.NewClientBuilder().WithScheme(s).WithObjects(objs...).Build()
}

func human(sub string) auth.Principal {
	return auth.Principal{Issuer: "https://idp", Subject: sub, Email: sub + "@example.com"}
}

func TestClaimAssignTransferIdempotencyAndAudit(t *testing.T) {
	item := &factoryv1.WorkItem{ObjectMeta: metav1.ObjectMeta{Name: "i", Namespace: "default"},
		Spec: factoryv1.WorkItemSpec{Title: "i", SourceRef: factoryv1.LocalRef{Name: "manual"}}}
	c := testClient(t, item)
	s := &Store{Client: c, Reader: c}
	ctx := context.Background()

	// Claim (idempotent by request id).
	got, err := s.Change(ctx, "default", "i", Command{Action: "claim", RequestID: "r1", Actor: human("alice")})
	if err != nil {
		t.Fatal(err)
	}
	if got.Spec.Owner == nil || got.Spec.Owner.Subject != "alice" {
		t.Fatalf("owner = %+v", got.Spec.Owner)
	}
	if got.Annotations[ChangedByAnnotation] != "https://idp#alice" {
		t.Fatalf("audit actor = %q", got.Annotations[ChangedByAnnotation])
	}
	var audit []factoryv1.OwnershipChange
	if err := json.Unmarshal([]byte(got.Annotations[AuditAnnotation]), &audit); err != nil || len(audit) != 1 ||
		audit[0].Action != "claim" || audit[0].Actor != "https://idp#alice" || audit[0].To.Subject != "alice" {
		t.Fatalf("audit queue = %+v (%v)", audit, err)
	}
	replay, err := s.Change(ctx, "default", "i", Command{Action: "claim", RequestID: "r1", Actor: human("alice")})
	if err != nil || replay.Spec.Owner.Subject != "alice" {
		t.Fatalf("replay = %+v, %v", replay.Spec.Owner, err)
	}
	// A second claim conflicts; a stale resourceVersion conflicts.
	if _, err := s.Change(ctx, "default", "i", Command{Action: "claim", Actor: human("bob")}); err == nil {
		t.Fatalf("a second claim succeeded")
	}
	if _, err := s.Change(ctx, "default", "i", Command{Action: "transfer", Target: &factoryv1.PrincipalSnapshot{Issuer: "https://idp", Subject: "bob"},
		ResourceVersion: "999999", Actor: human("alice")}); err == nil {
		t.Fatalf("a stale transfer succeeded")
	}
	// Transfer records the new owner and the audit entry.
	got, err = s.Change(ctx, "default", "i", Command{Action: "transfer",
		Target: &factoryv1.PrincipalSnapshot{Issuer: "https://idp", Subject: "bob", Email: "bob@example.com"}, RequestID: "r2", Actor: human("alice")})
	if err != nil || got.Spec.Owner.Subject != "bob" {
		t.Fatalf("transfer = %+v, %v", got.Spec.Owner, err)
	}
	if err := json.Unmarshal([]byte(got.Annotations[AuditAnnotation]), &audit); err != nil || len(audit) != 2 || audit[1].Action != "transfer" ||
		audit[1].From == nil || audit[1].From.Subject != "alice" || audit[1].To.Subject != "bob" {
		t.Fatalf("audit after transfer = %+v (%v)", audit, err)
	}
	// Never a Kubernetes ownerReference, and deleting a user is not a thing here: the item stays owned.
	for _, ref := range got.OwnerReferences {
		if ref.Kind == "User" || ref.Kind == "Principal" {
			t.Fatalf("ownership became an ownerReference: %+v", ref)
		}
	}
}

func TestAssignOnUnassignedAndMachineRefusal(t *testing.T) {
	item := &factoryv1.WorkItem{ObjectMeta: metav1.ObjectMeta{Name: "i", Namespace: "default"},
		Spec: factoryv1.WorkItemSpec{Title: "i", SourceRef: factoryv1.LocalRef{Name: "manual"}}}
	c := testClient(t, item)
	s := &Store{Client: c, Reader: c}
	ctx := context.Background()
	got, err := s.Change(ctx, "default", "i", Command{Action: "assign",
		Target: &factoryv1.PrincipalSnapshot{Issuer: "https://idp", Subject: "carol", Email: "carol@example.com"}, Actor: human("alice")})
	if err != nil || got.Spec.Owner.Subject != "carol" {
		t.Fatalf("assign = %+v, %v", got.Spec.Owner, err)
	}
	// A machine principal can never change ownership.
	machine := auth.Principal{Issuer: "machine", Subject: "system:serviceaccount:x:y"}
	if _, err := s.Change(ctx, "default", "i", Command{Action: "transfer", Target: &factoryv1.PrincipalSnapshot{Issuer: "https://idp", Subject: "bob"}, Actor: machine}); err == nil {
		t.Fatalf("a machine principal changed ownership")
	}
	// Assigning a non-human target is refused.
	if _, err := s.Change(ctx, "default", "i", Command{Action: "transfer",
		Target: &factoryv1.PrincipalSnapshot{Issuer: "machine", Subject: "system:x"}, Actor: human("alice")}); err == nil {
		t.Fatalf("a machine target owner was accepted")
	}
}
