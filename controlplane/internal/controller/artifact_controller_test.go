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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	factoryv1alpha1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
)

var _ = Describe("Artifact Controller", func() {
	Context("When reconciling a resource", func() {
		const (
			resourceName      = "test-resource"
			resourceNamespace = "default"
		)

		ctx := context.Background()

		typeNamespacedName := types.NamespacedName{
			Name:      resourceName,
			Namespace: resourceNamespace,
		}

		BeforeEach(func() {
			By("creating the custom resource for the Kind Artifact")
			var existing factoryv1alpha1.Artifact
			err := k8sClient.Get(ctx, typeNamespacedName, &existing)
			if err != nil && errors.IsNotFound(err) {
				resource := &factoryv1alpha1.Artifact{
					ObjectMeta: metav1.ObjectMeta{
						Name:      resourceName,
						Namespace: resourceNamespace,
					},
					Spec: factoryv1alpha1.ArtifactSpec{
						WorkItemRef:     factoryv1alpha1.LocalRef{Name: "item-1"},
						Stage:           "plan",
						ArtifactTypeRef: factoryv1alpha1.LocalRef{Name: "plan"},
						Content:         "# Plan",
					},
				}
				Expect(k8sClient.Create(ctx, resource)).To(Succeed())
			}
		})

		AfterEach(func() {
			resource := &factoryv1alpha1.Artifact{}
			err := k8sClient.Get(ctx, typeNamespacedName, resource)
			Expect(err).NotTo(HaveOccurred())

			By("Cleanup the specific resource instance Artifact")
			Expect(k8sClient.Delete(ctx, resource)).To(Succeed())
		})

		It("records a Ready condition without mutating the immutable spec (AC-M14-1: an Artifact carries its type and format)", func() {
			controllerReconciler := &ArtifactReconciler{
				Client: k8sClient,
				Scheme: k8sClient.Scheme(),
			}

			_, err := controllerReconciler.Reconcile(ctx, reconcile.Request{
				NamespacedName: typeNamespacedName,
			})
			Expect(err).NotTo(HaveOccurred())

			var got factoryv1alpha1.Artifact
			Expect(k8sClient.Get(ctx, typeNamespacedName, &got)).To(Succeed())
			ready := meta.FindStatusCondition(got.Status.Conditions, "Ready")
			Expect(ready).NotTo(BeNil())
			Expect(ready.Status).To(Equal(metav1.ConditionTrue))
			Expect(got.Spec.Content).To(Equal("# Plan"))
			Expect(got.Spec.ArtifactTypeRef.Name).To(Equal("plan"))
		})
	})
})
