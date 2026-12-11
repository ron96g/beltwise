package credential

import (
	"strings"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/secret"
)

// FromCR builds the Ref a resource's `secretRef` or `auth` stands for (namespace = the referencing resource's). Neither
// set is a zero Ref (unauthenticated). The CRD refuses both; should both appear anyway, auth wins.
func FromCR(namespace string, ref *factoryv1.SecretKeySelector, auth *factoryv1.ForgeAuth) Ref {
	if auth != nil && auth.Type != "" {
		out := Ref{Namespace: namespace, Type: auth.Type}
		if a := auth.GitHubApp; a != nil {
			out.GitHubApp = &GitHubAppRef{ClientID: a.ClientID, AppID: a.AppID, InstallationID: a.InstallationID,
				PrivateKey: secret.Ref{Namespace: namespace, Name: a.PrivateKeySecretRef.Name, Key: a.PrivateKeySecretRef.Key}}
		}
		return out
	}
	if ref != nil {
		return FromSecret(secret.Ref{Namespace: namespace, Name: ref.Name, Key: ref.Key})
	}
	return Ref{}
}

// RepoFromURL is the `owner/name` of an https, ssh:// or scp-style git remote; "" when it has no two-part path.
func RepoFromURL(raw string) string {
	s := strings.TrimSpace(raw)
	if i := strings.Index(s, "://"); i >= 0 {
		s = s[i+3:]
		if j := strings.Index(s, "/"); j >= 0 {
			s = s[j+1:]
		} else {
			return ""
		}
	} else if i := strings.Index(s, ":"); i >= 0 {
		s = s[i+1:]
	} else {
		return ""
	}
	parts := strings.Split(strings.TrimSuffix(strings.Trim(s, "/"), ".git"), "/")
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		return ""
	}
	return parts[len(parts)-2] + "/" + parts[len(parts)-1]
}

// APIBaseFromURL is the GitHub REST base for a git remote's host: github.com → https://api.github.com, any other host
// → https://<host>/api/v3 (GitHub Enterprise Server); "" when the url has no host (a local path or file://).
func APIBaseFromURL(raw string) string {
	s := strings.TrimSpace(raw)
	var host string
	if i := strings.Index(s, "://"); i >= 0 {
		host, _, _ = strings.Cut(s[i+3:], "/")
	} else if h, _, ok := strings.Cut(s, ":"); ok && !strings.Contains(h, "/") {
		host = h
	}
	if at := strings.LastIndex(host, "@"); at >= 0 {
		host = host[at+1:]
	}
	if host == "" {
		return ""
	}
	if hn, _, _ := strings.Cut(host, ":"); hn == "github.com" || hn == "www.github.com" {
		return "https://api.github.com"
	}
	if strings.HasPrefix(s, "ssh://") || !strings.Contains(s, "://") {
		host, _, _ = strings.Cut(host, ":") // an ssh port is not the web port
	}
	return "https://" + host + "/api/v3"
}
