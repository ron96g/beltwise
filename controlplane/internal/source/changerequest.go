package source

import (
	"context"
	"strings"

	"github.com/ron96g/beltwise/controlplane/internal/forge"
)

// RegisterChangeRequestSource marks a source type whose items are change requests (a pull or merge request, ADR-0221):
// its item's external id is a change request number. Issue sources are never marked, even though their numbers are
// numeric too. The type must already be registered.
func (r *Registry) RegisterChangeRequestSource(sourceType string) {
	r.update(sourceType, "change-request marker", false, func(c *connector) bool {
		if c.changeRequests {
			return false
		}
		c.changeRequests = true
		return true
	})
}

// IsChangeRequestSource reports whether a source type's items are change requests.
func (r *Registry) IsChangeRequestSource(sourceType string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.byType[sourceType].changeRequests
}

// ChangeRequestOrigins decides whether an item reviewed a change request and on which of its repositories (ADR-0221
// amendment): the item's Source must be of a change-request type, and exactly one of the item's repositories must be
// hosted at that Source's project. It satisfies the console's narrow follow-up port.
type ChangeRequestOrigins struct {
	Sources Resolver
	Types   interface{ IsChangeRequestSource(string) bool }
	Hosts   *RepositoryHosts
}

// ChangeRequestRepository returns the repository of repos the source's change requests live in. A source that is not a
// change-request type, or no or several matching repositories, is a *forge.BaseRefusal.
func (o ChangeRequestOrigins) ChangeRequestRepository(ctx context.Context, sourceName string, repos []string) (string, error) {
	src, err := o.Sources.Resolve(ctx, sourceName)
	if err != nil {
		return "", forge.RefuseBase("the item's source %q cannot be resolved: %v", sourceName, err)
	}
	if !o.Types.IsChangeRequestSource(src.Type) {
		return "", forge.RefuseBase("the item's source %q (type %s) does not deliver change requests, so it has nothing to follow up", sourceName, src.Type)
	}
	var matched []string
	for _, name := range repos {
		target, ok, err := o.Hosts.Target(ctx, name)
		if err != nil {
			return "", err
		}
		if ok && strings.EqualFold(strings.Trim(target.Connection.Repo, "/"), strings.Trim(src.Connection.Repo, "/")) {
			matched = append(matched, name)
		}
	}
	switch len(matched) {
	case 1:
		return matched[0], nil
	case 0:
		return "", forge.RefuseBase("none of the item's repositories %v is hosted at %s, the project of its change request", repos, src.Connection.Repo)
	}
	return "", forge.RefuseBase("several of the item's repositories %v are hosted at %s; the follow-up's repository is ambiguous", matched, src.Connection.Repo)
}
