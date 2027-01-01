// Package runtime is the control plane's side of the data-plane boundary (ADR-0099, ADR-0080).
//
// The control plane pushes lifecycle commands and run starts; it polls for events, the result and the export. The
// data plane has no authority: it never writes status and never holds a long-lived secret.
package runtime

import (
	"context"
	"encoding/json"
	"errors"
)

// Protocol is the boundary protocol version. A party that does not know it refuses the request.
const Protocol = 1

// Seed pins the code state a session works on.
type Seed struct {
	Repository string
	Commit     string
	// Path is the factory-materialized, read-only workspace the sandbox mounts (ADR-0102); empty means no code.
	Path string
}

// SessionSpec describes the per-item session to provision.
type SessionSpec struct {
	Namespace string
	WorkItem  string
	Seeds     []Seed
	// Profile is the resolved SandboxProfile to apply (ADR-0116 §3). The control plane resolves the repository's
	// `sandboxRef` to a resource and delivers it here, so the data plane applies a resource rather than re-reading
	// config. Zero when the repository names no profile.
	Profile SandboxProfile
	// Tools are the toolchain needs of the item's repositories.
	Tools []string
}

// SandboxProfile is the resolved sandbox a session applies (ADR-0116 §3). It is delivered in the run job, so the data
// plane applies a resource (rule 22) rather than reading a definition itself (rule 19). It carries every field of the
// resolved definition, so the boundary value is not lossy (the data plane decides what it can enforce).
type SandboxProfile struct {
	// Name is the SandboxProfile definition's metadata.name.
	Name string `json:"name,omitempty"`
	// Image is the container image the sandbox runs.
	Image string `json:"image,omitempty"`
	// Resources bounds the sandbox's CPU, memory, processes and time.
	Resources SandboxResources `json:"resources,omitempty"`
	// Env are plain values set for every command in the sandbox (never secrets; ADR-0033).
	Env map[string]string `json:"env,omitempty"`
	// Tools are the binaries the profile promises the sandbox provides (ADR-0088).
	Tools []SandboxTool `json:"tools,omitempty"`
	// Network is what the sandbox may reach.
	Network SandboxNetwork `json:"network,omitempty"`
	// Filesystem is how the sandbox's filesystem is laid out.
	Filesystem SandboxFilesystem `json:"filesystem,omitempty"`
	// User is the sandbox's user.
	User string `json:"user,omitempty"`
	// Isolation is the profile's isolation class (ADR-0198); nil means the default (gvisor).
	Isolation *SandboxIsolation `json:"isolation,omitempty"`
	// AcceptWeakerIsolation records that the reviewed profile accepts a runtime that cannot provide its isolation.
	AcceptWeakerIsolation bool `json:"acceptWeakerIsolation,omitempty"`
	// Caches are the profile's persistent, writable caches (ADR-0151).
	Caches []SandboxCache `json:"caches,omitempty"`
}

// SandboxIsolation is a profile's isolation class and optional RuntimeClass override (ADR-0198 §1).
type SandboxIsolation struct {
	Class            string `json:"class"`
	RuntimeClassName string `json:"runtimeClassName,omitempty"`
}

// SandboxResources bounds a sandbox's CPU, memory, processes and time.
type SandboxResources struct {
	CPU     string `json:"cpu,omitempty"`
	Memory  string `json:"memory,omitempty"`
	Pids    int    `json:"pids,omitempty"`
	Timeout string `json:"timeout,omitempty"`
}

// SandboxTool is one binary a profile promises the sandbox provides (ADR-0088).
type SandboxTool struct {
	Name     string `json:"name"`
	Provides string `json:"provides,omitempty"`
	ViaType  string `json:"viaType,omitempty"`
	// With is the provisioner-specific payload, kept verbatim (its shape depends on ViaType). It is carried as raw
	// JSON — the CR's RawExtension bytes — so it marshals to a JSON object, never a base64 string (the boundary
	// contract shows `with` as an object).
	With json.RawMessage `json:"with,omitempty"`
}

// SandboxNetwork is what a sandbox may reach.
type SandboxNetwork struct {
	Mode  string   `json:"mode,omitempty"`
	Allow []string `json:"allow,omitempty"`
}

// SandboxFilesystem is how a sandbox's filesystem is laid out.
type SandboxFilesystem struct {
	Workspace    string   `json:"workspace,omitempty"`
	RootReadOnly bool     `json:"rootReadOnly,omitempty"`
	Tmpfs        []string `json:"tmpfs,omitempty"`
}

// IsEmpty reports whether the profile carries nothing (the repository named no profile).
func (p SandboxProfile) IsEmpty() bool {
	return p.Name == "" && p.Image == "" &&
		p.Resources.CPU == "" && p.Resources.Memory == "" && p.Resources.Pids == 0 && p.Resources.Timeout == "" &&
		len(p.Env) == 0 && len(p.Tools) == 0 &&
		p.Network.Mode == "" && len(p.Network.Allow) == 0 &&
		p.Filesystem.Workspace == "" && !p.Filesystem.RootReadOnly && len(p.Filesystem.Tmpfs) == 0 &&
		p.User == "" && p.Isolation == nil && !p.AcceptWeakerIsolation
}

// SessionStatus is the lifecycle state of a session.
type SessionStatus string

const (
	SessionPreparing SessionStatus = "Preparing"
	SessionReady     SessionStatus = "Ready"
	SessionSuspended SessionStatus = "Suspended"
	SessionFailed    SessionStatus = "Failed"
)

// Task is the prompt the run executes. System is superseded by Agent.System (ADR-0118 §8): the agent's body is the
// system prompt, so the run's prompt carries only the task (and, with inputs, their index).
type Task struct {
	User string `json:"user"`
}

// Agent is the OpenCode agent the run selects (ADR-0118 §8). The data plane materializes it as
// `.opencode/agents/<ID>.md` so OpenCode discovers it natively; the factory sets Mode, Steps and Tools.
type Agent struct {
	// ID is the agent's metadata.name — the OpenCode agent id.
	ID string `json:"id"`
	// System is the agent's system prompt: the Agent CR's body.
	System string `json:"system"`
	// Mode is primary, subagent or all.
	Mode string `json:"mode,omitempty"`
	// Steps is the agent's model-step budget.
	Steps int `json:"steps,omitempty"`
	// Tools are the tool names the agent may use (its declared tools, narrowed by the factory).
	Tools []string `json:"tools,omitempty"`
}

// Skill is a factory skill delivered to the run (ADR-0118 §8). The data plane materializes it as
// `.opencode/skills/<ID>/SKILL.md`; OpenCode advertises only its Description and loads Instructions just in time.
type Skill struct {
	ID           string `json:"id"`
	Description  string `json:"description,omitempty"`
	Instructions string `json:"instructions"`
}

// Input is a stage input artifact delivered to the run (ADR-0118 §8). The data plane writes it as a file and lists it
// in a short index; the run's prompt carries only the index, never the content.
type Input struct {
	Type string `json:"type"`
	// Name distinguishes several inputs of one type (a fan-out judge's branch outputs, ADR-0170 §1); the data plane
	// names the file after it. Empty means the type names the file.
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
	Content     string `json:"content"`
}

// ModelEndpoint is where the run reaches the factory's model proxy.
type ModelEndpoint struct {
	BaseURL string `json:"baseUrl"`
	// Name is the requested model — a tier (`tier:<tier>`), resolved by the proxy (rule 17).
	Name string `json:"name,omitempty"`
}

// ToolEndpoint is where the run reaches the factory's scoped tool surface.
type ToolEndpoint struct {
	BaseURL string `json:"baseUrl"`
}

// Output is an artifact type a run must produce, with its format and JSON Schema, so the agent is told the required
// shape (ADR-0113 §5). Schema is the raw JSON Schema document; empty when the type declares none.
type Output struct {
	Type   string          `json:"type"`
	Format string          `json:"format"`
	Schema json.RawMessage `json:"schema,omitempty"`
	// Requirements are a markdown type's content contract as sentences (ADR-0146: required diagrams and sections).
	Requirements []string `json:"requirements,omitempty"`
}

// RunSpec is the job the data plane executes.
type RunSpec struct {
	Protocol  int    `json:"protocol"`
	Namespace string `json:"namespace"`
	Run       string `json:"run"`
	// RunUID is the AgentRun's UID. It never leaves the control plane (not part of the run job): a backend keys a run's
	// on-disk state by it, so a re-created AgentRun with the same name never inherits a stale run (ADR-0133 §8).
	RunUID     string        `json:"-"`
	Task       Task          `json:"task"`
	MaxSteps   int32         `json:"maxSteps"`
	TTLSeconds int32         `json:"ttlSeconds"`
	Model      ModelEndpoint `json:"model"`
	Tools      ToolEndpoint  `json:"tools"`
	// Agent is the OpenCode agent the run selects (ADR-0118 §8).
	Agent Agent `json:"agent"`
	// Subagents are the agents the run's agent may launch (ADR-0118 §6). Each is materialized as
	// `.opencode/agents/<ID>.md` with `mode: subagent`, so the primary can delegate to a fresh child session.
	Subagents []Agent `json:"subagents,omitempty"`
	// Skills are the factory skills delivered to the run (ADR-0118 §8).
	Skills []Skill `json:"skills,omitempty"`
	// Inputs are the stage's input artifacts, delivered as files (ADR-0118 §8).
	Inputs []Input `json:"inputs,omitempty"`
	// Repositories are the item's Repository CR names (the run's seeds), delivered so the agent can name the right
	// repository in a readiness-check identity (ADR-0114 §3). The data plane materializes them as a file the agent
	// reads (ADR-0121 §2).
	Repositories []string `json:"repositories,omitempty"`
	// Unit is the Unit id the run implements; empty when the run is not a Unit attempt (ADR-0114 §2).
	Unit string `json:"unit,omitempty"`
	// ReadOnly withholds every editing and shell tool from the run's agents (a fan-out branch, ADR-0170 §2).
	ReadOnly bool `json:"readOnly,omitempty"`
	// Seeds pin the code the run works on.
	Seeds []Seed `json:"seeds,omitempty"`
	// Outputs are the artifact types the run must produce, with their schemas (ADR-0113 §5).
	Outputs []Output `json:"outputs,omitempty"`
	// Outcomes are the step's declared outcomes (ADR-0117 §3). When present, the data plane requires the run's `finish`
	// to report one of them, so a step that declares outcomes never completes with an invented verdict.
	Outcomes []string `json:"outcomes,omitempty"`
}

// Secrets are delivered out of band; never serialized into the job (ADR-0080 §4).
type Secrets struct {
	ModelToken string
	ToolToken  string
}

// RunStatus is the terminal state of a run. A provider failure is a failure, not a wait (ADR-0201): a run that hits an
// exhausted provider stops and surfaces, and a transient provider blip is retried inside the run, not here.
type RunStatus string

const (
	RunSucceeded RunStatus = "succeeded"
	RunFailed    RunStatus = "failed"
)

// Artifact is an artifact a run reports in its result. It is an untrusted draft: the control plane validates it and
// records it as an Artifact resource (ADR-0113 §2).
type Artifact struct {
	// Type names the artifact, e.g. plan, spec, units, design, unit-result, test-results.
	Type string
	// Format is markdown or json.
	Format string
	// Content is the artifact body.
	Content string
}

// RunResult is what a run reports. Finish is raw and UNTRUSTED.
type RunResult struct {
	Status  RunStatus
	Finish  []byte
	Message string
	// Outcome is the structured verdict the run reported, e.g. pass, fail.
	Outcome string
	// Questions the run asked, if it needs a human.
	Questions []string
	// Artifacts the run produced, as untrusted drafts the controller records (ADR-0113 §2).
	Artifacts []Artifact
	// FailureClass classifies a failed run when the backend knows it (ADR-0178); empty when unknown.
	FailureClass string
}

// FailureInfrastructure classifies a run that failed because its sandbox, backend or provider did (a runner pod gone or
// ended without a result, a local runner interrupted, a provider 5xx), not because of the agent's work (ADR-0178).
const FailureInfrastructure = "infrastructure"

// FailureAgent classifies a failed run the agent caused (ADR-0178): step budget, no finish, a rejected output.
const FailureAgent = "agent"

// Event is an untrusted, runtime-reported transcript event.
type Event struct {
	Seq     int
	Role    string
	Content string
}

// Export is a git bundle the factory ingests into a bare mirror (ADR-0080 §13).
type Export struct {
	Path string
	Ref  string
}

// Session is the per-item handle: long-lived and suspendable.
type Session interface {
	Status(ctx context.Context) (SessionStatus, error)
	StartRun(ctx context.Context, spec RunSpec, secrets Secrets) (Run, error)
	Suspend(ctx context.Context) error
	Resume(ctx context.Context) error
	Dispose(ctx context.Context) error
}

// Run is the per-run handle: short-lived and isolated.
type Run interface {
	// Poll is non-blocking: it returns the current result and whether the run has finished.
	Poll(ctx context.Context) (RunResult, bool, error)
	Events(ctx context.Context, afterSeq int) ([]Event, error)
	Export(ctx context.Context) (Export, error)
	Cancel(ctx context.Context) error
}

// IsolationReporter is a Run that knows the isolation its sandbox got (ADR-0198 §4): the class and the RuntimeClass.
// Optional (ISP); the controller records it on the AgentRun's status.
type IsolationReporter interface {
	Isolation() (class, runtimeClass string)
}

// ImageReporter is a Run that knows the container image its agent runs in (ADR-0205). Optional (ISP); the controller
// records it on the AgentRun's status.
type ImageReporter interface {
	Image() string
}

// CanaryExemptReporter is a Run whose pod's network canary skipped probes the operator exempted (kind only, ADR-0187
// §5). Optional (ISP); the controller records them in the AgentRun's status.isolation.
type CanaryExemptReporter interface {
	CanaryExempt() []string
}

// RunReclaimer frees a deleted run's backend state (its session directory and in-memory handle). It is optional: a
// backend that keeps no per-run state does not implement it (ISP, rule 2).
type RunReclaimer interface {
	ReclaimRun(ctx context.Context, namespace, workItem, run string) error
}

// Provider provisions a session for an item. Implemented by the bwrap/kubernetes backends; faked in tests.
type Provider interface {
	Create(ctx context.Context, spec SessionSpec) (Session, error)
}

// SandboxCache is one persistent cache of a sandbox profile (ADR-0151).
type SandboxCache struct {
	Name string `json:"name"`
	Env  string `json:"env"`
	// RunAccess is readOnly (default) or scratch (ADR-0205).
	RunAccess string `json:"runAccess,omitempty"`
}

// Cache access of an agent run (ADR-0205).
const (
	CacheRunReadOnly = "readOnly"
	CacheRunScratch  = "scratch"
)

// Errors of the run file exchange a backend without a shared filesystem offers over the runtime surface (ADR-0187
// §4, Resolved question 10). They are the ports' vocabulary; the HTTP layer maps them to status codes.
var (
	// ErrExportConflict: the run already uploaded a different export.
	ErrExportConflict = errors.New("the run already uploaded a different export")
	// ErrTooLarge: an upload exceeds its bound.
	ErrTooLarge = errors.New("the upload exceeds its size bound")
	// ErrResultConflict: the run already reported a different result.
	ErrResultConflict = errors.New("the run already reported a different result")
	// ErrExportPending: the run says it exported code, but its export is not stored yet (export → result).
	ErrExportPending = errors.New("the run's export is not stored yet")
	// ErrRunEnded: the run already reported its result; it takes no more uploads.
	ErrRunEnded = errors.New("the run already reported its result")
	// ErrSessionClosed: the discussion the token names has no open session (closed, failed or not yet reattached).
	ErrSessionClosed = errors.New("the discussion session is closed")
	// ErrInfrastructure marks a refusal of the platform (an isolation class the cluster cannot serve): the run or check
	// fails as an infrastructure failure, never retried as the agent's (ADR-0178, ADR-0198 §4).
	ErrInfrastructure = errors.New("infrastructure failure")
	// ErrTransient marks a backend error that is worth retrying (an API outage, a previous run's pod still going):
	// the controller backs off and records it instead of failing the run.
	ErrTransient = errors.New("transient backend error")
)
