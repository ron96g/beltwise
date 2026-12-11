package source

import (
	"context"
	"fmt"
	"net/url"
	"sort"
	"strings"

	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/outbox"
	"github.com/ron96g/beltwise/controlplane/internal/repository"
)

// RepositoryHost recognizes a Repository's git remote as hosted by its forge (ADR-0161 §8, ADR-0163 §4) and returns the
// Source-shaped target that forge's connector serves: the remote's project path and the repository's git token
// reference. A host is registered per host type (rule 4), and the host type is the target's connector (source) type.
type RepositoryHost interface {
	Target(repo repository.Repository) (Source, bool)
}

// RepositoryHosts is the repository-host registry: it resolves a Repository to its hosting target through the host
// registered for each host type. A remote no host recognizes has no target; a remote two hosts claim is an error (a
// misconfiguration, never resolved by registration order).
type RepositoryHosts struct {
	Repositories repository.Resolver
	byType       map[string]RepositoryHost
}

// NewRepositoryHosts returns an empty registry resolving repositories through repos.
func NewRepositoryHosts(repos repository.Resolver) *RepositoryHosts {
	return &RepositoryHosts{Repositories: repos, byType: map[string]RepositoryHost{}}
}

// Register adds the host (composition root only, before use; the registry is read-only afterwards) for hostType (e.g. `github`). It panics on an empty type, a nil host or a duplicate type — a
// programming error in the composition root.
func (h *RepositoryHosts) Register(hostType string, host RepositoryHost) {
	if hostType == "" || host == nil {
		panic("source: RepositoryHosts.Register needs a host type and a host")
	}
	if _, ok := h.byType[hostType]; ok {
		panic(fmt.Sprintf("source: duplicate repository host for type %q", hostType))
	}
	h.byType[hostType] = host
}

// Types lists the registered host types, sorted.
func (h *RepositoryHosts) Types() []string {
	return h.typesLocked()
}

// Target resolves the named repository and returns the target of the one host that recognizes its remote; the target's
// Type is that host's type.
func (h *RepositoryHosts) Target(ctx context.Context, name string) (Source, bool, error) {
	if h == nil || h.Repositories == nil || name == "" {
		return Source{}, false, nil
	}
	repo, err := h.Repositories.Resolve(ctx, name)
	if err != nil {
		return Source{}, false, err
	}
	var found Source
	var matched []string
	for _, t := range h.typesLocked() {
		if src, ok := h.byType[t].Target(repo); ok {
			src.Type = t
			found, matched = src, append(matched, t)
		}
	}
	switch len(matched) {
	case 0:
		return Source{}, false, nil
	case 1:
		return found, true, nil
	}
	return Source{}, false, outbox.Permanent(fmt.Errorf("repository %q: remote is claimed by several host types %v", name, matched))
}

func (h *RepositoryHosts) typesLocked() []string {
	out := make([]string, 0, len(h.byType))
	for t := range h.byType {
		out = append(out, t)
	}
	sort.Strings(out)
	return out
}

// GitHubHost recognizes a remote on the GitHub instance whose REST API is APIBase (github.com for api.github.com, else
// the API base's own host — a GitHub Enterprise server), so the `github` connector (configured with the same base) serves
// it. The repository's `git.secretRef` authenticates it (rule 16).
type GitHubHost struct {
	APIBase string
}

// Target maps https://<host>/<owner>/<name>[.git], ssh://git@<host>/<owner>/<name> or git@<host>:<owner>/<name>.
func (g GitHubHost) Target(repo repository.Repository) (Source, bool) {
	host, path, ok := remoteHostPath(repo.GitURL)
	if !ok || host != g.webHost() {
		return Source{}, false
	}
	parts := strings.Split(strings.TrimSuffix(strings.Trim(path, "/"), ".git"), "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return Source{}, false
	}
	return Source{Name: "repository/" + repo.Name,
		Connection: Connection{Repo: parts[0] + "/" + parts[1], Credential: repo.GitCredential}}, true
}

func (g GitHubHost) webHost() string {
	base := g.APIBase
	if base == "" {
		base = DefaultGitHubAPI
	}
	u, err := url.Parse(base)
	if err != nil {
		return ""
	}
	if u.Host == "api.github.com" {
		return "github.com"
	}
	return u.Host
}

func remoteHostPath(remote string) (host, path string, ok bool) {
	if u, err := url.Parse(remote); err == nil && u.Host != "" {
		return u.Host, u.Path, true
	}
	// scp-like: git@host:owner/name.git
	if at := strings.Index(remote, "@"); at >= 0 {
		if hp := remote[at+1:]; strings.Contains(hp, ":") {
			h, p, _ := strings.Cut(hp, ":")
			return h, p, true
		}
	}
	return "", "", false
}

// PRPublishers resolves a source type's pull-request publisher (ISP; *Registry satisfies it).
type PRPublishers interface {
	PullRequestPublisher(sourceType string) (PullRequestPublisher, bool)
}

// PullRequestTarget is the Source an item's pull request lives on (ADR-0161 §8): the item's own source when its type
// can open pull requests (github, github-pr), else the host of the item's repository remote (a manual or internal
// item). No target is a permanent error: retrying cannot create one.
func PullRequestTarget(ctx context.Context, sources Resolver, prs PRPublishers, hosts *RepositoryHosts, sourceName, repo string) (Source, error) {
	if sourceName != "" {
		src, err := sources.Resolve(ctx, sourceName)
		if err != nil {
			return Source{}, err
		}
		if _, ok := prs.PullRequestPublisher(src.Type); ok {
			return src, nil
		}
		if repo == "" {
			return Source{}, outbox.Permanent(fmt.Errorf("source type %q cannot open pull requests and the item names no repository", src.Type))
		}
	}
	target, ok, err := hosts.Target(ctx, repo)
	if err != nil {
		return Source{}, err
	}
	if !ok {
		return Source{}, outbox.Permanent(fmt.Errorf("neither the source %q nor the remote of repository %q can open pull requests", sourceName, repo))
	}
	return target, nil
}

// ItemRepositories names a work item's first repository (for a publish message enqueued before it carried one).
type ItemRepositories interface {
	RepositoryOf(ctx context.Context, namespace, item string) (string, error)
}

// K8sItemRepositories reads it from the WorkItem.
type K8sItemRepositories struct{ Client client.Reader }

// RepositoryOf returns the item's first repositoryRef, or empty.
func (k K8sItemRepositories) RepositoryOf(ctx context.Context, namespace, item string) (string, error) {
	var wi factoryv1.WorkItem
	if err := k.Client.Get(ctx, types.NamespacedName{Namespace: namespace, Name: item}, &wi); err != nil {
		return "", err
	}
	if len(wi.Spec.RepositoryRefs) == 0 {
		return "", nil
	}
	return wi.Spec.RepositoryRefs[0].Name, nil
}
