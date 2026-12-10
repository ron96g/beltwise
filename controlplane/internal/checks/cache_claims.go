package checks

import (
	"context"
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/ron96g/beltwise/controlplane/internal/backend"
)

// LabelCacheProfile names the sandbox profile a shared cache claim belongs to (ADR-0203).
const LabelCacheProfile = "factory.ai-dlc.io/cache-profile"

// CacheClaims provides each sandbox profile's caches as one PersistentVolumeClaim in the run namespace, shared by the
// profile's checks (ADR-0187 §7, ADR-0203). The claim is created on demand and never owned or deleted by a check.
type CacheClaims struct {
	Client    client.Client
	Namespace string
	// StorageClass is the claim's storage class; empty uses the cluster's default.
	StorageClass string
	// AccessMode is ReadWriteMany to share across nodes; ReadWriteOnce serves a single-node cluster.
	AccessMode corev1.PersistentVolumeAccessMode
	Size       resource.Quantity
}

// CacheClaimName is the profile's shared cache claim: deterministic, one per profile, never shared across profiles.
func CacheClaimName(profile string) string { return "factory-cache-" + profile }

// Ensure returns the profile's claim, creating it when absent. A claim being deleted, or one of another access mode or
// not labelled as the profile's, is refused, so the caller degrades to an emptyDir instead of mounting it.
func (c *CacheClaims) Ensure(ctx context.Context, profile string) (string, error) {
	if profile == "" || strings.ContainsAny(profile, "/. ") {
		return "", fmt.Errorf("invalid profile name %q", profile)
	}
	name := CacheClaimName(profile)
	var pvc corev1.PersistentVolumeClaim
	err := c.Client.Get(ctx, types.NamespacedName{Namespace: c.Namespace, Name: name}, &pvc)
	if apierrors.IsNotFound(err) {
		pvc = c.claim(name, profile)
		err = c.Client.Create(ctx, &pvc)
		if apierrors.IsAlreadyExists(err) {
			err = c.Client.Get(ctx, types.NamespacedName{Namespace: c.Namespace, Name: name}, &pvc)
		}
	}
	if err != nil {
		return "", err
	}
	switch {
	case pvc.DeletionTimestamp != nil:
		return "", fmt.Errorf("claim %s is being deleted", name)
	case pvc.Labels[LabelCacheProfile] != backend.LabelValue(profile):
		return "", fmt.Errorf("claim %s is not the factory's cache of profile %s", name, profile)
	case pvc.Status.Phase == corev1.ClaimLost:
		return "", fmt.Errorf("claim %s lost its volume", name)
	}
	return name, nil
}

func (c *CacheClaims) claim(name, profile string) corev1.PersistentVolumeClaim {
	mode := c.AccessMode
	if mode == "" {
		mode = corev1.ReadWriteMany
	}
	size := c.Size
	if size.IsZero() {
		size = resource.MustParse("20Gi")
	}
	pvc := corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: c.Namespace,
			Labels: map[string]string{backend.LabelManagedBy: "software-factory", LabelCacheProfile: backend.LabelValue(profile)}},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes: []corev1.PersistentVolumeAccessMode{mode},
			Resources:   corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: size}},
		},
	}
	if c.StorageClass != "" {
		pvc.Spec.StorageClassName = &c.StorageClass
	}
	return pvc
}
