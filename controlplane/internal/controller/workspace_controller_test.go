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
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	factoryv1alpha1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/repository"
	"github.com/ron96g/beltwise/controlplane/internal/workspace"
)

var _ = Describe("Workspace Controller", func() {
	Context("When reconciling a resource", func() {
		const (
			resourceName      = "test-workspace"
			resourceNamespace = "default"
		)

		ctx := context.Background()
		typeNamespacedName := types.NamespacedName{Name: resourceName, Namespace: resourceNamespace}

		AfterEach(func() {
			resource := &factoryv1alpha1.Workspace{}
			if err := k8sClient.Get(ctx, typeNamespacedName, resource); err != nil {
				return
			}
			Expect(k8sClient.Delete(ctx, resource)).To(Succeed())
			// Run the finalizer so the object is really gone before the next spec.
			r := &WorkspaceReconciler{Client: k8sClient, Scheme: k8sClient.Scheme(), Preparer: &workspace.FakePreparer{}}
			_, _ = r.Reconcile(ctx, reconcile.Request{NamespacedName: typeNamespacedName})
		})

		It("prepares the workspace and records Ready", func() {
			resource := &factoryv1alpha1.Workspace{
				ObjectMeta: metav1.ObjectMeta{Name: resourceName, Namespace: resourceNamespace},
				Spec: factoryv1alpha1.WorkspaceSpec{
					WorkItemRef:   factoryv1alpha1.LocalRef{Name: "item-1"},
					RepositoryRef: factoryv1alpha1.LocalRef{Name: "software-factory"},
				},
			}
			Expect(k8sClient.Create(ctx, resource)).To(Succeed())

			r := &WorkspaceReconciler{
				Client: k8sClient, Scheme: k8sClient.Scheme(),
				Resolver: &repository.MemoryResolver{Repos: map[string]repository.Repository{
					"software-factory": {Name: "software-factory", DefaultBranch: "c0ffee"},
				}},
				Preparer: &workspace.FakePreparer{Root: "/workspaces"},
			}
			_, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: typeNamespacedName})
			Expect(err).NotTo(HaveOccurred())

			updated := &factoryv1alpha1.Workspace{}
			Expect(k8sClient.Get(ctx, typeNamespacedName, updated)).To(Succeed())
			Expect(updated.Status.Phase).To(Equal(factoryv1alpha1.WorkspaceReady))
			Expect(updated.Status.BaseCommit).To(Equal("c0ffee"))
			Expect(updated.Status.Path).NotTo(BeEmpty())
			Expect(updated.Finalizers).To(ContainElement(workspaceFinalizer))
		})
	})
})
