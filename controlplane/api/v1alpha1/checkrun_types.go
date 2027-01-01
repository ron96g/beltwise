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

package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// CheckRunStageLabel records the workflow stage whose gate (or Unit) created a CheckRun, so a restart can supersede the
// checks of the stages it restarts (ADR-0133).
const CheckRunStageLabel = "factory.ai-dlc.io/stage"

// CheckRunPhase is the lifecycle phase of a CheckRun.
// +kubebuilder:validation:Enum=Pending;Running;Succeeded;Failed
type CheckRunPhase string

const (
	// CheckRunPending is a freshly created check run that has not executed yet.
	CheckRunPending CheckRunPhase = "Pending"
	// CheckRunRunning is a check run whose command is executing.
	CheckRunRunning CheckRunPhase = "Running"
	// CheckRunSucceeded is a terminal check run whose command exited zero.
	CheckRunSucceeded CheckRunPhase = "Succeeded"
	// CheckRunFailed is a terminal check run whose command failed, or that could not run at all.
	CheckRunFailed CheckRunPhase = "Failed"
)

// CheckResult is the verdict of a check: pass or fail.
// +kubebuilder:validation:Enum=pass;fail
type CheckResult string

const (
	// CheckPass means the check's command exited zero.
	CheckPass CheckResult = "pass"
	// CheckFail means the check's command exited non-zero, or the check could not run.
	CheckFail CheckResult = "fail"
)

// CheckRunSpec defines the desired state of CheckRun: one named repository check against one candidate commit.
// Written by the WorkItem engine (AGENTS.md rule 5).
type CheckRunSpec struct {
	// WorkItemRef is the item the check verifies.
	WorkItemRef LocalRef `json:"workItemRef"`
	// RepositoryRef is the repository whose check definition (spec.checks) names the command.
	RepositoryRef LocalRef `json:"repositoryRef"`
	// Check names a Repository.spec.checks entry to run.
	Check string `json:"check"`
	// Commit is the candidate commit to run the check against (the agent run's ingested exportRef).
	Commit string `json:"commit"`
	// TimeoutSeconds bounds the check's wall-clock time; a timeout is a failure.
	// +kubebuilder:validation:Minimum=1
	// +optional
	TimeoutSeconds int32 `json:"timeoutSeconds,omitempty"`
	// ScopeTier marks a Unit's readiness check (changed), which verification.minScope never widens. Every scoped check
	// runs only the changed modules (ADR-0206); affected is deprecated and treated like the default (kept so existing
	// CheckRuns stay valid).
	// +optional
	// +kubebuilder:validation:Enum=changed;affected
	ScopeTier string `json:"scopeTier,omitempty"`
}

// CheckEvidence is what a check observed: the verdict, the exit code and the captured (clipped) output. It is the
// evidence the gate shows behind its routing decision (ADR-0103 §4).
type CheckEvidence struct {
	// Result is the verdict derived from the exit code (pass when it exited zero).
	Result CheckResult `json:"result"`
	// ExitCode is the command's exit code (-1 when it could not run).
	ExitCode int `json:"exitCode"`
	// Log is the captured stdout+stderr, clipped to a bounded size; a truncated log is marked.
	Log string `json:"log"`
}

// CheckRunStatus defines the observed state of CheckRun. Written only by the CheckRun controller (AGENTS.md rule 5).
type CheckRunStatus struct {
	// Isolation is the isolation the check's sandbox effectively got (ADR-0198 §4).
	// +optional
	Isolation *IsolationStatus `json:"isolation,omitempty"`
	// phase of the check run.
	// +optional
	Phase CheckRunPhase `json:"phase,omitempty"`
	// observedGeneration is the spec generation this status reflects.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
	// result is the check's verdict, when the command ran.
	// +optional
	Result CheckResult `json:"result,omitempty"`
	// evidence is the check's captured result and output.
	// +optional
	Evidence *CheckEvidence `json:"evidence,omitempty"`
	// message explains a non-Succeeded phase (why the check failed or could not run).
	// +optional
	Message string `json:"message,omitempty"`
	// conditions represent the current state of the CheckRun resource.
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
	// Scope is the module scope a scoped check ran with (ADR-0155).
	// +optional
	Scope *CheckScope `json:"scope,omitempty"`
	// FailureClass says why a failed check failed (ADR-0156): check (the command ran and failed — the agent can fix
	// it) or infrastructure (it never ran properly: the sandbox, the commit or a declared tool — a human must).
	// +optional
	// +kubebuilder:validation:Enum=check;infrastructure
	FailureClass string `json:"failureClass,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status

// CheckRun is one named repository check executed against a candidate commit in an isolated sandbox (ADR-0103).
type CheckRun struct {
	metav1.TypeMeta `json:",inline"`

	// metadata is a standard object metadata
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// spec defines the desired state of CheckRun
	// +required
	Spec CheckRunSpec `json:"spec"`

	// status defines the observed state of CheckRun
	// +optional
	Status CheckRunStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// CheckRunList contains a list of CheckRun
type CheckRunList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []CheckRun `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &CheckRun{}, &CheckRunList{})
		return nil
	})
}

// CheckScope is a scoped check's module scope: the mode (full, changed, none; affected only on records before ADR-0206), the modules and why.
type CheckScope struct {
	Mode string `json:"mode"`
	// +optional
	Modules []string `json:"modules,omitempty"`
	Reason  string   `json:"reason"`
}

// Failure classes (ADR-0156, ADR-0178): a check's failureClass is check or infrastructure; an AgentRun's is one of
// infrastructure, agent, work or human.
const (
	FailureClassCheck          = "check"
	FailureClassInfrastructure = "infrastructure"
	FailureClassAgent          = "agent"
	FailureClassWork           = "work"
	FailureClassHuman          = "human"
)
