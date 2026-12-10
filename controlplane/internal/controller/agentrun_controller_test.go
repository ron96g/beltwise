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
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	factoryv1alpha1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	runtimepkg "github.com/ron96g/beltwise/controlplane/internal/runtime"
)

var _ = Describe("AgentRun Controller", func() {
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
		agentrun := &factoryv1alpha1.AgentRun{}

		BeforeEach(func() {
			By("creating the custom resource for the Kind AgentRun")
			err := k8sClient.Get(ctx, typeNamespacedName, agentrun)
			if err != nil && errors.IsNotFound(err) {
				resource := &factoryv1alpha1.AgentRun{
					ObjectMeta: metav1.ObjectMeta{
						Name:      resourceName,
						Namespace: resourceNamespace,
					},
					Spec: factoryv1alpha1.AgentRunSpec{
						WorkItemRef: factoryv1alpha1.LocalRef{Name: "item-1"},
						AgentRef:    factoryv1alpha1.LocalRef{Name: "developer"},
						Stage:       "implement",
						Step:        "edit",
						MaxSteps:    40,
						TTLSeconds:  900,
					},
				}
				Expect(k8sClient.Create(ctx, resource)).To(Succeed())
			}
		})

		AfterEach(func() {
			// TODO(user): Cleanup logic after each test, like removing the resource instance.
			resource := &factoryv1alpha1.AgentRun{}
			err := k8sClient.Get(ctx, typeNamespacedName, resource)
			Expect(err).NotTo(HaveOccurred())

			By("Cleanup the specific resource instance AgentRun")
			Expect(k8sClient.Delete(ctx, resource)).To(Succeed())
		})
		It("should successfully reconcile the resource", func() {
			By("Reconciling the created resource")
			controllerReconciler := &AgentRunReconciler{
				Client:   k8sClient,
				Scheme:   k8sClient.Scheme(),
				Provider: runtimepkg.NewFake(),
			}

			_, err := controllerReconciler.Reconcile(ctx, reconcile.Request{
				NamespacedName: typeNamespacedName,
			})
			Expect(err).NotTo(HaveOccurred())

			updated := &factoryv1alpha1.AgentRun{}
			Expect(k8sClient.Get(ctx, typeNamespacedName, updated)).To(Succeed())
			Expect(updated.Status.Phase).To(Equal(factoryv1alpha1.RunRunning))
		})
	})
})
