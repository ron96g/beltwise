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
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	factoryv1alpha1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/checks"
	"github.com/ron96g/beltwise/controlplane/internal/repository"
	"github.com/ron96g/beltwise/controlplane/internal/sandboxprofile"
)

var _ = Describe("CheckRun Controller", func() {
	ctx := context.Background()

	cleanup := func(name string) {
		resource := &factoryv1alpha1.CheckRun{}
		if err := k8sClient.Get(ctx, types.NamespacedName{Name: name, Namespace: "default"}, resource); err == nil {
			Expect(k8sClient.Delete(ctx, resource)).To(Succeed())
		}
	}

	resolver := &repository.MemoryResolver{Repos: map[string]repository.Repository{
		"software-factory": {Name: "software-factory", Checks: map[string]repository.Check{
			"unit-tests": {Command: "make test"},
		}},
	}}

	newCheckRun := func(name string) *factoryv1alpha1.CheckRun {
		return &factoryv1alpha1.CheckRun{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
			Spec: factoryv1alpha1.CheckRunSpec{
				WorkItemRef:   factoryv1alpha1.LocalRef{Name: "item-1"},
				RepositoryRef: factoryv1alpha1.LocalRef{Name: "software-factory"},
				Check:         "unit-tests",
				Commit:        "c0ffee",
			},
		}
	}

	It("resolves the check and records a pass with evidence", func() {
		const name = "check-pass"
		Expect(k8sClient.Create(ctx, newCheckRun(name))).To(Succeed())
		defer cleanup(name)

		r := &CheckRunReconciler{
			Client:   k8sClient,
			Scheme:   k8sClient.Scheme(),
			Resolver: resolver,
			Executor: &checks.FakeExecutor{Result: &checks.Result{Passed: true, ExitCode: 0, Log: "all green"}},
		}
		_, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: types.NamespacedName{Name: name, Namespace: "default"}})
		Expect(err).NotTo(HaveOccurred())

		updated := &factoryv1alpha1.CheckRun{}
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: name, Namespace: "default"}, updated)).To(Succeed())
		Expect(updated.Status.Phase).To(Equal(factoryv1alpha1.CheckRunSucceeded))
		Expect(updated.Status.Result).To(Equal(factoryv1alpha1.CheckPass))
		Expect(updated.Status.Evidence).NotTo(BeNil())
		Expect(updated.Status.Evidence.Log).To(Equal("all green"))
		Expect(updated.Status.Evidence.ExitCode).To(Equal(0))
		cond := meta.FindStatusCondition(updated.Status.Conditions, "Ready")
		Expect(cond).NotTo(BeNil())
		Expect(cond.Status).To(Equal(metav1.ConditionTrue))
	})

	It("records a fail when the command fails", func() {
		const name = "check-fail"
		Expect(k8sClient.Create(ctx, newCheckRun(name))).To(Succeed())
		defer cleanup(name)

		r := &CheckRunReconciler{
			Client:   k8sClient,
			Scheme:   k8sClient.Scheme(),
			Resolver: resolver,
			Executor: &checks.FakeExecutor{Result: &checks.Result{Passed: false, ExitCode: 1, Log: "boom"}},
		}
		_, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: types.NamespacedName{Name: name, Namespace: "default"}})
		Expect(err).NotTo(HaveOccurred())

		updated := &factoryv1alpha1.CheckRun{}
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: name, Namespace: "default"}, updated)).To(Succeed())
		Expect(updated.Status.Phase).To(Equal(factoryv1alpha1.CheckRunFailed))
		Expect(updated.Status.Result).To(Equal(factoryv1alpha1.CheckFail))
		Expect(updated.Status.Evidence).NotTo(BeNil())
		Expect(updated.Status.Evidence.ExitCode).To(Equal(1))
		cond := meta.FindStatusCondition(updated.Status.Conditions, "Ready")
		Expect(cond).NotTo(BeNil())
		Expect(cond.Status).To(Equal(metav1.ConditionFalse))
	})

	It("records a failure when the repository does not declare the check", func() {
		const name = "check-missing"
		cr := newCheckRun(name)
		cr.Spec.Check = "does-not-exist"
		Expect(k8sClient.Create(ctx, cr)).To(Succeed())
		defer cleanup(name)

		r := &CheckRunReconciler{
			Client:   k8sClient,
			Scheme:   k8sClient.Scheme(),
			Resolver: resolver,
			Executor: &checks.FakeExecutor{},
		}
		_, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: types.NamespacedName{Name: name, Namespace: "default"}})
		Expect(err).NotTo(HaveOccurred())

		updated := &factoryv1alpha1.CheckRun{}
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: name, Namespace: "default"}, updated)).To(Succeed())
		Expect(updated.Status.Phase).To(Equal(factoryv1alpha1.CheckRunFailed))
		Expect(updated.Status.Result).To(BeEmpty())
		Expect(updated.Status.Message).To(ContainSubstring("declares no check"))
	})

	It("runs the check with the repository's resolved sandbox profile env", func() {
		const name = "check-env"
		Expect(k8sClient.Create(ctx, newCheckRun(name))).To(Succeed())
		defer cleanup(name)

		// The repository names a sandbox profile; the check must run with the profile's plain env (ADR-0116 §3,
		// ADR-0126), so a check that needs the repository's toolchain is not run without it.
		envRepos := &repository.MemoryResolver{Repos: map[string]repository.Repository{
			"software-factory": {Name: "software-factory", SandboxRef: "node-build", Checks: map[string]repository.Check{
				"unit-tests": {Command: "node --version"},
			}},
		}}
		exec := &checks.FakeExecutor{Result: &checks.Result{Passed: true, ExitCode: 0, Log: "ok"}}
		r := &CheckRunReconciler{
			Client:   k8sClient,
			Scheme:   k8sClient.Scheme(),
			Resolver: envRepos,
			SandboxProfiles: &sandboxprofile.MemoryResolver{Profiles: map[string]sandboxprofile.SandboxProfile{
				"node-build": {Name: "node-build", Env: map[string]string{"GOTOOLCHAIN": "go1.26.11"}},
			}},
			Executor: exec,
		}
		_, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: types.NamespacedName{Name: name, Namespace: "default"}})
		Expect(err).NotTo(HaveOccurred())

		reqs := exec.Requests()
		Expect(reqs).To(HaveLen(1))
		Expect(reqs[0].Env).To(HaveKeyWithValue("GOTOOLCHAIN", "go1.26.11"))
	})
})
