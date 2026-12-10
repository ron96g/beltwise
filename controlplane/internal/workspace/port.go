// Package workspace materializes the pinned code state of a WorkItem's repositories (ADR-0021, ADR-0102).
//
// The Workspace controller depends on two small ports (ISP, AGENTS.md rule 1): a repository.Resolver that turns a
// Repository definition into its source, and a Preparer that materializes and removes the pinned commit. The concrete
// adapters (repository.K8sResolver, GitPreparer) are wired only in the composition root.
package workspace

import (
	"context"

	"github.com/ron96g/beltwise/controlplane/internal/secret"

	"github.com/ron96g/beltwise/controlplane/internal/repository"
)

// Request is one workspace preparation.
type Request struct {
	// Namespace of the WorkItem.
	Namespace string
	// WorkItem the workspace belongs to.
	WorkItem string
	// Repository to materialize.
	Repository repository.Repository
	// BaseRef overrides the repository's baseRef/defaultBranch when set.
	BaseRef string
}

// Prepared is a materialized workspace at a pinned commit.
type Prepared struct {
	// Path is the factory-materialized, read-only directory the run's sandbox mounts.
	Path string
	// BaseCommit is the pinned commit; every run of the item starts from it.
	BaseCommit string
	// HeadCommit is the commit the materialized checkout is on.
	HeadCommit string
}

// Preparer materializes and removes the pinned code state. Implementations: GitPreparer, FakePreparer.
type Preparer interface {
	Prepare(ctx context.Context, req Request) (Prepared, error)
	// Remove deletes the files at path; it refuses any path outside the preparer's root.
	Remove(ctx context.Context, path string) error
}

// SecretResolver resolves a secretRef to its value (values never enter a resource; rule 16). It is deliberately
// narrow (ISP, rule 1): the preparer needs only to resolve a repository's git token when cloning a private remote.
type SecretResolver interface {
	Secret(ctx context.Context, ref secret.Ref) (string, error)
}
