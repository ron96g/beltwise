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

// RepositorySpec is the Repository definition in full (ADR-0115 §3): the schema is the contract, so every field the
// authored definition declares is typed and an unknown field is rejected — there is no spec-level
// preserve-unknown-fields. Only `observability` stays open, because its settings differ per monitoring backend.
// +kubebuilder:validation:XValidation:rule="has(self.git) || has(self.local)",message="a repository needs a git remote or a local path"
type RepositorySpec struct {
	// Git is the upstream the factory records for provenance and pushes branches to.
	// +optional
	Git *RepositoryGit `json:"git,omitempty"`
	// Local is the local checkout workspaces fork from.
	// +optional
	Local *RepositoryLocal `json:"local,omitempty"`
	// Index configures code search / embeddings for the code-researcher.
	// +optional
	Index *RepositoryIndex `json:"index,omitempty"`
	// Context is the documentation and owners an agent reads for this repository.
	// +optional
	Context *RepositoryContext `json:"context,omitempty"`
	// Observability lets the SRE/code-researcher map runtime errors to code. The settings differ per monitoring
	// backend, so unknown fields are preserved (ADR-0115 §3).
	// +optional
	// +kubebuilder:pruning:PreserveUnknownFields
	Observability *RepositoryObservability `json:"observability,omitempty"`
	// SandboxRef names the default SandboxProfile for agents working on this repository.
	// +optional
	SandboxRef *LocalRef `json:"sandboxRef,omitempty"`
	// Checks are the named commands a gate may ask for, keyed by check name.
	// +optional
	Checks map[string]RepositoryCheck `json:"checks,omitempty"`
	// ModuleScope is the repository-maintained dependency graph and the paths that force full validation.
	// +optional
	ModuleScope *RepositoryModuleScope `json:"moduleScope,omitempty"`
	// Review configures how generated files are recognised (ADR-0095 §7).
	// +optional
	Review *RepositoryReview `json:"review,omitempty"`
	// Verification is the configured checks per verification tier.
	// +optional
	Verification *RepositoryVerification `json:"verification,omitempty"`
	// Workspace is how a workspace is based on the repository.
	// +optional
	Workspace *RepositoryWorkspace `json:"workspace,omitempty"`
	// PullRequests configures how the factory treats its pull requests on this repository (ADR-0173).
	// +optional
	PullRequests *RepositoryPullRequests `json:"pullRequests,omitempty"`
	// ApprovalPolicyRefs narrow the approval policies a gate references for this repository (ADR-0180 §1): the
	// effective set is the intersection, so a repository never widens it. Absent: no narrowing; [] : no policy.
	// +optional
	ApprovalPolicyRefs *[]string `json:"approvalPolicyRefs,omitempty"`
}

// RepositoryPullRequests configures the factory's pull requests on the repository.
type RepositoryPullRequests struct {
	// Feedback configures which review feedback starts a feedback round.
	// +optional
	Feedback *RepositoryPullRequestFeedback `json:"feedback,omitempty"`
	// Review configures how the factory reviews pull requests of this repository (ADR-0211).
	// +optional
	Review *RepositoryPullRequestReview `json:"review,omitempty"`
}

// RepositoryPullRequestReview configures the factory's reviews of pull requests on the repository (ADR-0211).
type RepositoryPullRequestReview struct {
	// AutoRebase re-pins a review item at the pull request's new head and restarts it from its first stage, without a
	// human click, while the review is still before its verdict. Default false (the console's manual re-review).
	// +optional
	AutoRebase bool `json:"autoRebase,omitempty"`
	// SettleSeconds is how long the new head must stay unchanged before the automatic re-review starts (default 120,
	// as the feedback watcher's settle window, ADR-0164).
	// +optional
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=86400
	SettleSeconds *int32 `json:"settleSeconds,omitempty"`
}

// RepositoryPullRequestFeedback configures which review feedback starts a feedback round (ADR-0173).
type RepositoryPullRequestFeedback struct {
	// AllowedBots are the bot logins whose reviews and threads start a round like a human's. Matched exactly, ignoring
	// case (forge logins are case-insensitive).
	// +optional
	// +listType=set
	AllowedBots []string `json:"allowedBots,omitempty"`
}

// RepositoryGit is the repository's upstream.
// +kubebuilder:validation:XValidation:rule="!(has(self.secretRef) && has(self.auth))",message="secretRef and auth are mutually exclusive"
type RepositoryGit struct {
	// URL is the upstream URL.
	URL string `json:"url"`
	// DefaultBranch is the upstream default branch.
	// +optional
	DefaultBranch string `json:"defaultBranch,omitempty"`
	// SecretRef selects the Secret key holding the push token.
	// +optional
	SecretRef *SecretKeySelector `json:"secretRef,omitempty"`
	// Auth is a minted credential (a GitHub App), exclusive with secretRef (ADR-0222).
	// +optional
	Auth *ForgeAuth `json:"auth,omitempty"`
	// Commit configures the publication commit's hooks and message convention (ADR-0092).
	// +optional
	Commit *RepositoryCommit `json:"commit,omitempty"`
}

// RepositoryCommit is the publication commit's configuration.
type RepositoryCommit struct {
	// Hooks is the hook set the publication commit runs (e.g. pre-commit).
	// +optional
	Hooks string `json:"hooks,omitempty"`
	// Convention is the commit message convention (e.g. conventional).
	// +optional
	Convention string `json:"convention,omitempty"`
}

// RepositoryLocal is the repository's local checkout.
type RepositoryLocal struct {
	// Path is the local checkout to fork from.
	Path string `json:"path"`
}

// RepositoryIndex configures code search / embeddings for the code-researcher.
type RepositoryIndex struct {
	// Enabled reports whether the index is built.
	// +optional
	Enabled bool `json:"enabled,omitempty"`
	// Type is the index backend (e.g. ripgrep).
	// +optional
	Type string `json:"type,omitempty"`
	// RefreshOn are the events that rebuild the index (e.g. push).
	// +optional
	RefreshOn []string `json:"refreshOn,omitempty"`
	// Include are the globs to index.
	// +optional
	Include []string `json:"include,omitempty"`
	// Exclude are the globs to skip.
	// +optional
	Exclude []string `json:"exclude,omitempty"`
}

// RepositoryContext is the documentation and owners an agent reads for this repository.
type RepositoryContext struct {
	// Docs are the documentation paths an agent reads.
	// +optional
	Docs []string `json:"docs,omitempty"`
	// Owners are the teams responsible for the repository.
	// +optional
	Owners []RepositoryOwner `json:"owners,omitempty"`
}

// RepositoryOwner is one team responsible for a repository.
type RepositoryOwner struct {
	// Role is the owner's role (e.g. tech-lead).
	Role string `json:"role"`
	// Team is the owning team.
	// +optional
	Team string `json:"team,omitempty"`
}

// RepositoryObservability lets the SRE/code-researcher map runtime errors to code. Its settings differ per monitoring
// backend, so the field is preserved-open (ADR-0115 §3); the common fields are typed.
type RepositoryObservability struct {
	// Service is the service name as the monitoring backend knows it.
	// +optional
	Service string `json:"service,omitempty"`
	// Logs is how to reach the service's logs.
	// +optional
	Logs *RepositoryLogs `json:"logs,omitempty"`
}

// RepositoryLogs is how to reach a service's logs in the monitoring backend.
type RepositoryLogs struct {
	// Provider is the log backend (e.g. loki).
	// +optional
	Provider string `json:"provider,omitempty"`
	// Selector is the backend-specific log selector.
	// +optional
	Selector string `json:"selector,omitempty"`
}

// RepositoryModuleScope is how a scoped check is narrowed to the modules a change affects (ADR-0155). Everything is
// optional: by default the module structure is auto-discovered and a repository without one always runs in full.
type RepositoryModuleScope struct {
	// Type is how modules are discovered: auto (default: the first detector that matches), a detector name
	// (go-modules), or none (always full).
	// +optional
	// +kubebuilder:validation:Enum=auto;go-modules;none
	Type string `json:"type,omitempty"`
	// Graph is deprecated and ignored (ADR-0155: a graph-file detector is a seam); kept so existing definitions apply.
	// +optional
	Graph string `json:"graph,omitempty"`
	// SharedPaths are repository-relative globs whose change forces full validation.
	// +optional
	SharedPaths []string `json:"sharedPaths,omitempty"`
	// NonBuildPaths replace the default non-build globs (docs/**, root *.md, LICENSES/**): paths that are metadata.
	// +optional
	NonBuildPaths []string `json:"nonBuildPaths,omitempty"`
	// ExtraNonBuildPaths extend the non-build globs (the defaults or NonBuildPaths).
	// +optional
	ExtraNonBuildPaths []string `json:"extraNonBuildPaths,omitempty"`
}

// RepositoryReview configures how generated files are recognised (ADR-0095 §7).
type RepositoryReview struct {
	// GeneratedPaths are the generated files without a "DO NOT EDIT" header.
	// +optional
	GeneratedPaths []string `json:"generatedPaths,omitempty"`
}

// RepositoryVerification is the configured checks per verification tier.
type RepositoryVerification struct {
	// RequiredChecks are the checks a verification gate requires.
	// +optional
	RequiredChecks []string `json:"requiredChecks,omitempty"`
	// PreflightChecks are the same-environment prerequisites.
	// +optional
	PreflightChecks []string `json:"preflightChecks,omitempty"`
	// PreparationChecks prepare the candidate on entry, before a stage's review.
	// +optional
	PreparationChecks []string `json:"preparationChecks,omitempty"`
	// WaivableChecks are the checks an approved policy waiver may skip.
	// +optional
	WaivableChecks []string `json:"waivableChecks,omitempty"`
	// AutoWaive are the Git-declared policy waivers (ADR-0067).
	// +optional
	AutoWaive []AutoWaive `json:"autoWaive,omitempty"`
	// ReadinessChecks are the checks an approved Unit manifest may require as construction-readiness evidence.
	// +optional
	ReadinessChecks []string `json:"readinessChecks,omitempty"`
	// MinScope: full widens every check except a Unit's readiness to full (ADR-0155, ADR-0206); affected is deprecated
	// and has no effect (checks run only the changed modules).
	// +optional
	// +kubebuilder:validation:Enum=affected;full
	MinScope string `json:"minScope,omitempty"`
}

// AutoWaive is a Git-declared policy waiver (ADR-0067): a check waived automatically when its condition holds.
type AutoWaive struct {
	// Check is the check to waive.
	Check string `json:"check"`
	// When is the condition under which the check is waived (e.g. pre-existing).
	When string `json:"when"`
	// FollowUp is the artifact a waived finding becomes (e.g. finding).
	// +optional
	FollowUp string `json:"followUp,omitempty"`
}

// RepositoryWorkspace is how a workspace is based on the repository.
type RepositoryWorkspace struct {
	// BaseRef is the ref a workspace is based on.
	// +optional
	BaseRef string `json:"baseRef,omitempty"`
	// Setup are the commands run once in a fresh workspace.
	// +optional
	Setup []string `json:"setup,omitempty"`
}

// RepositoryCheck is one named command a repository declares under `spec.checks`, run by the automated gate
// (ADR-0103). `resultFormat`, `rerunFailed` and `scoped` are declared so they are not pruned; the fields with no
// consumer yet are deferred (ADR-0103 §5).
type RepositoryCheck struct {
	// Command is the shell command to run for this check.
	Command string `json:"command"`
	// Description says what the check proves; the planner reads it to choose readiness checks (ADR-0147).
	// +optional
	Description string `json:"description,omitempty"`
	// TimeoutMs bounds the check's wall-clock time in milliseconds; 0 means no timeout.
	// +optional
	TimeoutMs int `json:"timeoutMs,omitempty"`
	// ResultFormat names the check's result format (e.g. node-test-tap, npm-audit-json).
	// +optional
	ResultFormat string `json:"resultFormat,omitempty"`
	// RerunFailed is the command that re-runs only the tests a previous run failed.
	// +optional
	RerunFailed string `json:"rerunFailed,omitempty"`
	// Scoped reports whether the check follows the module scope (ADR-0155): it gets FACTORY_SCOPE, FACTORY_MODULES and
	// FACTORY_MODULE_PATHS, runs ScopedCommand when the scope is narrowed, and is not applicable when nothing it
	// builds changed.
	// +optional
	Scoped bool `json:"scoped,omitempty"`
	// ScopedCommand runs instead of Command when the scope is narrowed to modules (changed/affected); FACTORY_MODULES
	// and FACTORY_MODULE_PATHS are then never empty. Command runs for a full scope.
	// +optional
	ScopedCommand string `json:"scopedCommand,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:resource:scope=Namespaced
// +kubebuilder:printcolumn:name="DefaultBranch",type=string,JSONPath=".spec.git.defaultBranch"

// Repository is a definition CRD: where a repository's code comes from, how a workspace is based on it and the checks
// a gate may ask for (ADR-0115 §1). It is a KRM resource applied from the repository's repositories/*.yaml; the
// control plane resolves it from the API server, never the filesystem (AGENTS.md rule 22).
type Repository struct {
	metav1.TypeMeta `json:",inline"`

	// metadata is a standard object metadata
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// spec defines the desired state of Repository
	// +required
	Spec RepositorySpec `json:"spec"`
}

// +kubebuilder:object:root=true

// RepositoryList contains a list of Repository
type RepositoryList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []Repository `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &Repository{}, &RepositoryList{})
		return nil
	})
}
