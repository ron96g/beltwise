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

package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/cache"

	// Import all Kubernetes client auth plugins (e.g. Azure, GCP, OIDC, etc.)
	// to ensure that exec-entrypoint and run can make use of them.
	_ "k8s.io/client-go/plugin/pkg/client/auth"

	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	"sigs.k8s.io/controller-runtime/pkg/metrics/filters"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/controller-runtime/pkg/webhook"

	"github.com/go-logr/logr"

	factoryv1alpha1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/agent"
	"github.com/ron96g/beltwise/controlplane/internal/approvalpolicy"
	"github.com/ron96g/beltwise/controlplane/internal/artifacttype"
	"github.com/ron96g/beltwise/controlplane/internal/auth"
	"github.com/ron96g/beltwise/controlplane/internal/backend"
	"github.com/ron96g/beltwise/controlplane/internal/backendreg"
	"github.com/ron96g/beltwise/controlplane/internal/changefeed"
	"github.com/ron96g/beltwise/controlplane/internal/checks"
	"github.com/ron96g/beltwise/controlplane/internal/collab"
	"github.com/ron96g/beltwise/controlplane/internal/controller"
	"github.com/ron96g/beltwise/controlplane/internal/dataplane"
	"github.com/ron96g/beltwise/controlplane/internal/dataroot"
	"github.com/ron96g/beltwise/controlplane/internal/decide"
	"github.com/ron96g/beltwise/controlplane/internal/diagram"
	"github.com/ron96g/beltwise/controlplane/internal/discussion"
	"github.com/ron96g/beltwise/controlplane/internal/egress"
	"github.com/ron96g/beltwise/controlplane/internal/fanout"
	"github.com/ron96g/beltwise/controlplane/internal/feedback"
	"github.com/ron96g/beltwise/controlplane/internal/findings"
	"github.com/ron96g/beltwise/controlplane/internal/gate"
	"github.com/ron96g/beltwise/controlplane/internal/ingest"
	"github.com/ron96g/beltwise/controlplane/internal/isolation"
	"github.com/ron96g/beltwise/controlplane/internal/mcp"
	"github.com/ron96g/beltwise/controlplane/internal/modelcatalog"
	"github.com/ron96g/beltwise/controlplane/internal/modelprovider"
	"github.com/ron96g/beltwise/controlplane/internal/modelselect"
	"github.com/ron96g/beltwise/controlplane/internal/outbox"
	"github.com/ron96g/beltwise/controlplane/internal/ownership"
	"github.com/ron96g/beltwise/controlplane/internal/planvalidate"
	"github.com/ron96g/beltwise/controlplane/internal/prfeedback"
	"github.com/ron96g/beltwise/controlplane/internal/proxy"
	"github.com/ron96g/beltwise/controlplane/internal/publish"
	"github.com/ron96g/beltwise/controlplane/internal/repository"
	"github.com/ron96g/beltwise/controlplane/internal/restart"
	"github.com/ron96g/beltwise/controlplane/internal/retry"
	"github.com/ron96g/beltwise/controlplane/internal/reviewfollowup"
	runtimepkg "github.com/ron96g/beltwise/controlplane/internal/runtime"
	"github.com/ron96g/beltwise/controlplane/internal/sandboxprofile"
	"github.com/ron96g/beltwise/controlplane/internal/scope"
	"github.com/ron96g/beltwise/controlplane/internal/secret"
	"github.com/ron96g/beltwise/controlplane/internal/services"
	"github.com/ron96g/beltwise/controlplane/internal/skill"
	"github.com/ron96g/beltwise/controlplane/internal/source"
	"github.com/ron96g/beltwise/controlplane/internal/tokens"
	"github.com/ron96g/beltwise/controlplane/internal/tools"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
	"github.com/ron96g/beltwise/controlplane/internal/ui"
	"github.com/ron96g/beltwise/controlplane/internal/watch"
	"github.com/ron96g/beltwise/controlplane/internal/workspace"
	corev1 "k8s.io/api/core/v1"
	nodev1 "k8s.io/api/node/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	k8sruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	// +kubebuilder:scaffold:imports
)

var (
	scheme   = runtime.NewScheme()
	setupLog = ctrl.Log.WithName("setup")
)

func init() {
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))

	utilruntime.Must(factoryv1alpha1.AddToScheme(scheme))
	// +kubebuilder:scaffold:scheme
}

// nolint:gocyclo
func main() {
	var metricsAddr string
	var metricsCertPath, metricsCertName, metricsCertKey string
	var webhookCertPath, webhookCertName, webhookCertKey string
	var webhookPort int
	var enableLeaderElection bool
	var probeAddr string
	var servicesAddr string
	var runtimeListener services.RuntimeListener
	var kube kubeRunConfig
	var maxExportBytes int64
	var servicesSocket string
	var uiAddr string
	var chatProxyBaseURL string
	var ingestRoot, dataRoot string
	var backendName string
	var sessionsRoot string
	var runnerPath string
	var nodePath string
	var workspacesRoot string
	var githubAPI string
	var gitlabAPI string
	var envFile string
	var syncInterval time.Duration
	var namespace string
	var watchNamespace string
	var transcriptStore, transcriptDB string
	var cacheRoot string
	var staleAfter time.Duration
	var maxConcurrentBranches int
	var secureMetrics bool
	var enableHTTP2 bool
	var maxOutputTokens int
	var mermaidCheck string
	var mermaidTimeout time.Duration
	var discussionIdle time.Duration
	var maxDiscussions int
	var oidcIssuer, oidcClientID string
	var uiUnauthenticated bool
	var tlsOpts []func(*tls.Config)
	flag.StringVar(&metricsAddr, "metrics-bind-address", "0", "The address the metrics endpoint binds to. "+
		"Use :8443 for HTTPS or :8080 for HTTP, or leave as 0 to disable the metrics service.")
	flag.StringVar(&probeAddr, "health-probe-bind-address", ":8081", "The address the probe endpoint binds to.")
	flag.StringVar(&servicesAddr, "services-bind-address", ":8082",
		"The address the model proxy and the tool surface bind to (the data plane calls these).")
	flag.StringVar(&uiAddr, "ui-bind-address", "127.0.0.1:8083",
		"The address the read-only UI API binds to (ADR-0105); loopback by default because it is unauthenticated in the MVP (SEC-15/16). Separate from the runtime-facing services listener.")
	flag.StringVar(&chatProxyBaseURL, "chat-proxy-base-url", envOr("FACTORY_CHAT_PROXY_BASE_URL", "http://127.0.0.1:8082"),
		"The model proxy's base URL as the in-site chat route reaches it (ADR-0107 §2).")
	flag.StringVar(&oidcIssuer, "oidc-issuer", envOr("FACTORY_OIDC_ISSUER", ""),
		"OIDC issuer URL the UI listener verifies tokens from (ADR-0220 §1). When set, every UI route is authenticated and scoped by SubjectAccessReview.")
	flag.StringVar(&oidcClientID, "oidc-client-id", envOr("FACTORY_OIDC_CLIENT_ID", ""),
		"OIDC client id (the token audience) the UI listener requires (ADR-0220 §1).")
	flag.BoolVar(&uiUnauthenticated, "ui-unauthenticated", os.Getenv("FACTORY_UI_UNAUTHENTICATED") == "true",
		"Explicit loopback-only unauthenticated UI mode (single user): keeps the console working without identity but disables collaboration (ADR-0220 §1). Refused when --ui-bind-address is not loopback.")
	flag.StringVar(&dataRoot, "data-root", envOr("FACTORY_DATA_ROOT", dataroot.DefaultRoot),
		"The factory's data root (ADR-0174): mirrors/, workspaces/, sessions/, cache/, transcripts.db and the services socket live under it; the per-path flags override.")
	flag.StringVar(&ingestRoot, "ingest-root", "",
		"Directory for the factory-owned bare mirrors that ingested exports land in (default <data-root>/mirrors).")
	flag.StringVar(&backendName, "runtime-backend", envOr("FACTORY_RUNTIME_BACKEND", "fake"),
		"The data-plane backend: fake (in-memory) or bwrap (bubblewrap sandbox).")
	flag.StringVar(&runtimeListener.Addr, "runtime-listen", os.Getenv("FACTORY_RUNTIME_LISTEN"),
		"TCP address of the runtime-facing listener pods reach (ADR-0187 §1): the services socket's routes only; off when empty.")
	flag.StringVar(&runtimeListener.CertFile, "runtime-tls-cert", os.Getenv("FACTORY_RUNTIME_TLS_CERT"),
		"Server certificate file for --runtime-listen (mounted from a Secret).")
	flag.StringVar(&runtimeListener.KeyFile, "runtime-tls-key", os.Getenv("FACTORY_RUNTIME_TLS_KEY"),
		"Server key file for --runtime-listen (mounted from a Secret).")
	flag.StringVar(&runtimeListener.ClientCA, "runtime-client-ca", os.Getenv("FACTORY_RUNTIME_CLIENT_CA"),
		"Optional CA file: when set, --runtime-listen requires a client certificate signed by it (mTLS).")
	flag.BoolVar(&runtimeListener.Insecure, "runtime-insecure", os.Getenv("FACTORY_RUNTIME_INSECURE") == "true",
		"Serve --runtime-listen as plain TCP (kind/dev only); TLS otherwise.")
	flag.StringVar(&kube.namespace, "run-namespace", envOr("FACTORY_RUN_NAMESPACE", "factory-runs"),
		"Namespace the kubernetes backend creates runner pods in (ADR-0187).")
	flag.StringVar(&kube.image, "runner-image", os.Getenv("FACTORY_RUNNER_IMAGE"),
		"Data-plane image for runner pods, pinned by digest or tag (kubernetes backend).")
	flag.StringVar(&kube.runtimeURL, "runtime-url", os.Getenv("FACTORY_RUNTIME_URL"),
		"The runtime listener's URL as runner pods reach it, e.g. https://factory-runtime.factory-system.svc:8443 (kubernetes backend).")
	flag.StringVar(&kube.caSecret, "runtime-ca-secret", os.Getenv("FACTORY_RUNTIME_CA_SECRET"),
		"Secret in the run namespace holding the runtime listener's CA as ca.crt, mounted into runner pods; empty only for a plain-HTTP dev listener.")
	flag.BoolVar(&kube.networkPolicyEnforced, "assert-networkpolicy-enforced", os.Getenv("FACTORY_ASSERT_NETWORKPOLICY_ENFORCED") == "true",
		"Assert that the cluster's CNI enforces NetworkPolicy; the kubernetes backend refuses to start without it (ADR-0187 §5).")
	flag.StringVar(&kube.runtimeService, "runtime-service", os.Getenv("FACTORY_RUNTIME_SERVICE"),
		"namespace/name of the runtime listener's Service: pods reach it by its ClusterIP under --runtime-url's host (no DNS egress, ADR-0187 §5).")
	flag.StringVar(&kube.egressURL, "egress-proxy-url", os.Getenv("FACTORY_EGRESS_PROXY_URL"),
		"The egress allowlist proxy as pods reach it, e.g. http://factory-egress:3128; unset refuses network allowlist on the kubernetes backend (ADR-0202).")
	flag.StringVar(&kube.egressService, "egress-proxy-service", os.Getenv("FACTORY_EGRESS_PROXY_SERVICE"),
		"namespace/name of the egress proxy's Service: pods reach it by its ClusterIP under --egress-proxy-url's host (ADR-0202).")
	flag.StringVar(&kube.egressBlocked, "egress-blocked-cidrs", os.Getenv("FACTORY_EGRESS_BLOCKED_CIDRS"),
		"Extra ranges (the cluster's pod and service CIDRs) no allowlisted host may resolve to, beside the private and link-local ranges (ADR-0202).")
	flag.StringVar(&kube.cacheMode, "cache-mode", envOr("FACTORY_CACHE_MODE", "emptyDir"),
		"Check caches on the kubernetes backend: pvc (one shared claim per sandbox profile) or emptyDir (per pod, cold) (ADR-0203).")
	flag.StringVar(&kube.cacheStorageClass, "cache-storage-class", os.Getenv("FACTORY_CACHE_STORAGE_CLASS"),
		"Storage class of the per-profile cache claims; empty uses the cluster's default (ADR-0203).")
	flag.StringVar(&kube.cacheAccessMode, "cache-access-mode", envOr("FACTORY_CACHE_ACCESS_MODE", "ReadWriteMany"),
		"Access mode of the per-profile cache claims: ReadWriteMany (shared across nodes) or ReadWriteOnce (single-node clusters) (ADR-0203).")
	flag.StringVar(&kube.cacheSize, "cache-size", envOr("FACTORY_CACHE_SIZE", "20Gi"),
		"Requested size of each per-profile cache claim (ADR-0203).")
	flag.StringVar(&kube.runtimeClasses, "runtime-class", os.Getenv("FACTORY_RUNTIME_CLASS"),
		"Isolation class → cluster RuntimeClass, e.g. gvisor=gvisor,kata=kata-clh; unmapped classes use their default name (ADR-0198).")
	flag.StringVar(&kube.canaryExempt, "network-canary-exempt", os.Getenv("FACTORY_NETWORK_CANARY_EXEMPT"),
		"Canary probes to skip on this cluster (apiserver, ipv6): only for a documented gap of its CNI (ADR-0187 §5).")
	flag.DurationVar(&kube.canaryBound, "network-canary-bound", 3*time.Second,
		"How long a pod's network canary waits for a CNI that programs NetworkPolicy late before it fails the pod (ADR-0187 §5).")
	flag.StringVar(&kube.serviceAccount, "runner-service-account", envOr("FACTORY_RUNNER_SERVICE_ACCOUNT", "factory-runner"),
		"Dedicated ServiceAccount (bound to no RBAC) runner pods run as; its token is never mounted.")
	flag.Int64Var(&maxExportBytes, "max-export-bytes", int64(envOrInt("FACTORY_MAX_EXPORT_BYTES", 256<<20)),
		"Upper bound of a run's export upload on the runtime listener (ADR-0187 §4).")
	flag.StringVar(&servicesSocket, "services-socket", os.Getenv("FACTORY_SERVICES_SOCKET"),
		"Unix socket for the model proxy and tool surface; opened only for the bwrap backend or when set (default <data-root>/factory-services.sock).")
	flag.StringVar(&sessionsRoot, "sessions-root", "",
		"Session directory root for the bwrap backend (default <data-root>/sessions).")
	flag.StringVar(&workspacesRoot, "workspaces-root", "",
		"Directory the workspace preparer materializes pinned code states under (default <data-root>/workspaces).")
	flag.StringVar(&envFile, "env-file", "",
		"A dotenv file whose FACTORY_SECRET_<NAME>_<KEY> entries back the local-dev secret fallback (e.g. --env-file=.env); "+
			"empty (the default) reads none, so a stray file in an image never supplies a secret. It never overrides the "+
			"real process environment (ADR-0132 §3).")
	flag.StringVar(&githubAPI, "github-api", envOr("FACTORY_GITHUB_API", source.DefaultGitHubAPI),
		"Base URL of the GitHub REST API the github connector calls.")
	flag.StringVar(&gitlabAPI, "gitlab-api", envOr("FACTORY_GITLAB_API", source.DefaultGitLabAPI),
		"Base URL of the GitLab REST API (…/api/v4) the gitlab connectors call and whose remotes the gitlab-mr repository "+
			"host recognizes; a Source's connection.url overrides it per source (a self-managed instance).")
	var reapSucceededAfter, reapFailedAfter, reapInterval time.Duration
	flag.DurationVar(&reapSucceededAfter, "reap-succeeded-after", backend.DefaultReapSucceededAfter,
		"kubernetes backend: delete a terminal AgentRun/CheckRun's succeeded pod (with its Secret and ConfigMap) this long after it ended (ADR-0214)")
	flag.DurationVar(&reapFailedAfter, "reap-failed-after", backend.DefaultReapFailedAfter,
		"kubernetes backend: delete a terminal AgentRun/CheckRun's failed, unknown or stuck pod this long after it ended (ADR-0214)")
	flag.DurationVar(&reapInterval, "reap-interval", backend.DefaultReapInterval, "kubernetes backend: how often the run namespace is swept")
	flag.DurationVar(&syncInterval, "sync-interval", 0,
		"How often every source is synced; 0 disables the poller (off by default so dev and tests make no network calls).")
	flag.IntVar(&maxConcurrentBranches, "max-concurrent-branches", envOrInt("FACTORY_MAX_CONCURRENT_BRANCHES", 8),
		"The most fan-out branch runs running at once (ADR-0170 §2); 0 is no cap. A step's maxParallel bounds it per step.")
	flag.DurationVar(&staleAfter, "stale-after", ui.DefaultStaleAfter,
		"How long a running run or check may produce no output before the console warns (ADR-0152).")
	flag.StringVar(&cacheRoot, "cache-root", os.Getenv("FACTORY_CACHE_ROOT"),
		"Root of the sandbox profiles' persistent caches (ADR-0151: Go module/build cache, npm cache), shared by checks and runs of a profile.")
	flag.StringVar(&transcriptStore, "transcript-store", envOr("FACTORY_TRANSCRIPT_STORE", "sqlite"),
		"The transcript store adapter (ADR-0145): sqlite (durable, on a volume) or memory (lost on restart).")
	flag.StringVar(&transcriptDB, "transcript-db", os.Getenv("FACTORY_TRANSCRIPT_DB"),
		"The sqlite transcript database file (on the data volume; single leader-elected writer).")
	flag.StringVar(&watchNamespace, "watch-namespace", "",
		"Only watch and reconcile resources in this namespace (empty: all namespaces).")
	flag.StringVar(&namespace, "namespace", "default",
		"Namespace the read-only code tools resolve runs and workspaces in (MVP: a single namespace).")
	flag.IntVar(&maxOutputTokens, "max-output-tokens", envOrInt("FACTORY_MAX_OUTPUT_TOKENS", proxy.DefaultMaxOutputTokens),
		"The output-token cap the model proxy applies to every forwarded request (ADR-0125); a client cannot raise it above this.")
	flag.StringVar(&mermaidCheck, "mermaid-check", envOr("FACTORY_MERMAID_CHECK", "/mermaid-check/check.mjs"),
		"Path to the mermaid-check helper (check.mjs) publish_artifact parses Mermaid diagrams with (ADR-0160); run with --node or node on PATH.")
	flag.DurationVar(&mermaidTimeout, "mermaid-timeout", 30*time.Second,
		"Per-publish timeout of the mermaid-check helper, including its cold start (ADR-0160).")
	flag.StringVar(&runnerPath, "runner", os.Getenv("FACTORY_RUNNER"),
		"Path to the data-plane runner (bwrap backend).")
	flag.StringVar(&nodePath, "node", os.Getenv("FACTORY_NODE"),
		"Path to the node binary (the bwrap backend and the mermaid-check helper); defaults to node on PATH.")
	flag.DurationVar(&discussionIdle, "discussion-idle", discussion.DefaultIdleTimeout,
		"How long a discussion's warm session may go without a turn before it is closed (ADR-0191).")
	flag.IntVar(&maxDiscussions, "max-discussions", envOrInt("FACTORY_MAX_DISCUSSIONS", discussion.DefaultMaxSessions),
		"The most discussion sessions running at once; an open beyond it is refused (ADR-0191).")
	flag.BoolVar(&enableLeaderElection, "leader-elect", false,
		"Enable leader election for controller manager. "+
			"Enabling this will ensure there is only one active controller manager.")
	flag.BoolVar(&secureMetrics, "metrics-secure", true,
		"If set, the metrics endpoint is served securely via HTTPS. Use --metrics-secure=false to use HTTP instead.")
	flag.StringVar(&webhookCertPath, "webhook-cert-path", "", "The directory that contains the webhook certificate.")
	flag.StringVar(&webhookCertName, "webhook-cert-name", "tls.crt", "The name of the webhook certificate file.")
	flag.StringVar(&webhookCertKey, "webhook-cert-key", "tls.key", "The name of the webhook key file.")
	flag.IntVar(&webhookPort, "webhook-port", 9443, "Port the webhook server listens on. "+
		"Defaults to 9443. Set -1 to disable the webhook server.")
	flag.StringVar(&metricsCertPath, "metrics-cert-path", "",
		"The directory that contains the metrics server certificate.")
	flag.StringVar(&metricsCertName, "metrics-cert-name", "tls.crt", "The name of the metrics server certificate file.")
	flag.StringVar(&metricsCertKey, "metrics-cert-key", "tls.key", "The name of the metrics server key file.")
	flag.BoolVar(&enableHTTP2, "enable-http2", false,
		"If set, HTTP/2 will be enabled for the metrics and webhook servers")
	opts := zap.Options{
		Development: true,
	}
	opts.BindFlags(flag.CommandLine)
	flag.Parse()

	ctrl.SetLogger(zap.New(zap.UseFlagOptions(&opts)))

	// The UI listener's identity mode (ADR-0220 §1): OIDC when an issuer is configured, else the explicit
	// loopback-only unauthenticated mode. There is no silent anonymous mode on a non-loopback listener.
	authOIDC := oidcIssuer != ""
	switch {
	case authOIDC && oidcClientID == "":
		setupLog.Error(errors.New("--oidc-issuer needs --oidc-client-id (the token audience)"), "Invalid OIDC configuration")
		os.Exit(1)
	case authOIDC:
	case uiUnauthenticated:
		if !loopbackAddress(uiAddr) {
			setupLog.Error(errors.New("--ui-unauthenticated is loopback-only; bind the UI to 127.0.0.1/::1 or configure OIDC"), "Refusing unauthenticated UI API", "address", uiAddr)
			os.Exit(1)
		}
		setupLog.Info("UI API runs in the explicit loopback-only unauthenticated mode; collaboration is disabled (ADR-0220 §1)")
	default:
		setupLog.Error(errors.New("the UI API needs OIDC (--oidc-issuer/--oidc-client-id) or the explicit loopback-only --ui-unauthenticated mode"), "No UI authentication configured")
		os.Exit(1)
	}

	state := dataroot.Resolve(dataRoot, dataroot.Overrides{Mirrors: ingestRoot, Workspaces: workspacesRoot,
		Sessions: sessionsRoot, Cache: cacheRoot, TranscriptDB: transcriptDB, Socket: servicesSocket})
	// Only the bwrap sandbox reaches the services over the socket (ADR-0174 refinement); an explicit flag always opens it.
	state, err := state.WithServicesSocket(servicesSocket != "", backendName == "bwrap")
	if err != nil {
		setupLog.Error(err, "The services socket is unusable")
		os.Exit(1)
	}
	if err := dataroot.Ensure(state); err != nil {
		setupLog.Error(err, "The factory data root is unusable")
		os.Exit(1)
	}
	setupLog.Info("Using factory data root", "root", state.Root, "mirrors", state.Mirrors, "workspaces", state.Workspaces,
		"sessions", state.Sessions, "cache", state.Cache, "transcriptDB", state.TranscriptDB, "socket", state.Socket)
	ingestRoot, workspacesRoot, sessionsRoot = state.Mirrors, state.Workspaces, state.Sessions
	cacheRoot, transcriptDB, servicesSocket = state.Cache, state.TranscriptDB, state.Socket
	// Pin the local data plane into the data root at startup (ADR-0178 §5): editing the working tree afterwards never
	// changes the code a run executes. The kubernetes backend already runs the pinned runner image.
	if backendName == "bwrap" && runnerPath != "" {
		pinned, err := dataplane.Pin(runnerPath, state.Root)
		if err != nil {
			setupLog.Error(err, "The data plane could not be pinned")
			os.Exit(1)
		}
		setupLog.Info("Pinned the data plane", "source", runnerPath, "pinned", pinned)
		runnerPath = pinned
	}

	// if the enable-http2 flag is false (the default), http/2 should be disabled
	// due to its vulnerabilities. More specifically, disabling http/2 will
	// prevent from being vulnerable to the HTTP/2 Stream Cancellation and
	// Rapid Reset CVEs. For more information see:
	// - https://github.com/advisories/GHSA-qppj-fm5r-hxr3
	// - https://github.com/advisories/GHSA-4374-p667-p6c8
	disableHTTP2 := func(c *tls.Config) {
		setupLog.Info("Disabling HTTP/2")
		c.NextProtos = []string{"http/1.1"}
	}

	if !enableHTTP2 {
		tlsOpts = append(tlsOpts, disableHTTP2)
	}

	// Initial webhook TLS options
	webhookTLSOpts := tlsOpts
	webhookServerOptions := webhook.Options{
		TLSOpts: webhookTLSOpts,
		Port:    webhookPort,
	}

	if len(webhookCertPath) > 0 {
		setupLog.Info("Initializing webhook certificate watcher using provided certificates",
			"webhook-cert-path", webhookCertPath, "webhook-cert-name", webhookCertName, "webhook-cert-key", webhookCertKey)

		webhookServerOptions.CertDir = webhookCertPath
		webhookServerOptions.CertName = webhookCertName
		webhookServerOptions.KeyName = webhookCertKey
	}

	webhookServer := webhook.NewServer(webhookServerOptions)

	// Metrics endpoint is enabled in 'config/default/kustomization.yaml'. The Metrics options configure the server.
	// More info:
	// - https://pkg.go.dev/sigs.k8s.io/controller-runtime@v0.25.0/pkg/metrics/server
	// - https://book.kubebuilder.io/reference/metrics.html
	metricsServerOptions := metricsserver.Options{
		BindAddress:   metricsAddr,
		SecureServing: secureMetrics,
		TLSOpts:       tlsOpts,
	}

	if secureMetrics {
		// FilterProvider is used to protect the metrics endpoint with authn/authz.
		// These configurations ensure that only authorized users and service accounts
		// can access the metrics endpoint. The RBAC are configured in 'config/rbac/kustomization.yaml'. More info:
		// https://pkg.go.dev/sigs.k8s.io/controller-runtime@v0.25.0/pkg/metrics/filters#WithAuthenticationAndAuthorization
		metricsServerOptions.FilterProvider = filters.WithAuthenticationAndAuthorization
	}

	// If the certificate is not specified, controller-runtime will automatically
	// generate self-signed certificates for the metrics server. While convenient for development and testing,
	// this setup is not recommended for production.
	//
	// TODO(user): If you enable certManager, uncomment the following lines:
	// - [METRICS-WITH-CERTS] at config/default/kustomization.yaml to generate and use certificates
	// managed by cert-manager for the metrics server.
	// - [PROMETHEUS-WITH-CERTS] at config/prometheus/kustomization.yaml for TLS certification.
	if len(metricsCertPath) > 0 {
		setupLog.Info("Initializing metrics certificate watcher using provided certificates",
			"metrics-cert-path", metricsCertPath, "metrics-cert-name", metricsCertName, "metrics-cert-key", metricsCertKey)

		metricsServerOptions.CertDir = metricsCertPath
		metricsServerOptions.CertName = metricsCertName
		metricsServerOptions.KeyName = metricsCertKey
	}

	var cacheOpts cache.Options
	if watchNamespace != "" {
		// Confines every controller and cached read to one namespace, e.g. a test namespace beside live items. Temporary
		// until multi-tenant namespaces (users/teams) replace it.
		cacheOpts.DefaultNamespaces = map[string]cache.Config{watchNamespace: {}}
	}
	mgr, err := ctrl.NewManager(ctrl.GetConfigOrDie(), ctrl.Options{
		Scheme:                 scheme,
		Cache:                  cacheOpts,
		Metrics:                metricsServerOptions,
		WebhookServer:          webhookServer,
		HealthProbeBindAddress: probeAddr,
		LeaderElection:         enableLeaderElection,
		LeaderElectionID:       "9b4cc5cb.ai-dlc.io",
		// LeaderElectionReleaseOnCancel defines if the leader should step down voluntarily
		// when the Manager ends. This requires the binary to immediately end when the
		// Manager is stopped, otherwise, this setting is unsafe. Setting this significantly
		// speeds up voluntary leader transitions as the new leader don't have to wait
		// LeaseDuration time first.
		//
		// In the default scaffold provided, the program ends immediately after
		// the manager stops, so would be fine to enable this option. However,
		// if you are doing or is intended to do any operation such as perform cleanups
		// after the manager stops then its usage might be unsafe.
		// LeaderElectionReleaseOnCancel: true,
	})
	if err != nil {
		setupLog.Error(err, "Failed to start manager")
		os.Exit(1)
	}

	// Secrets (ADR-0132): a secretRef `{name, key}` is read from a Kubernetes Secret in the referencing resource's
	// namespace through the uncached API reader (only `get` on secrets), falling back to env/.env only when the Secret
	// does not exist (local development).
	envSecrets, err := secret.NewEnvResolver(envFile)
	if err != nil {
		setupLog.Error(err, "Failed to load the env file", "path", envFile)
		os.Exit(1)
	}
	secrets := secret.Chain{Primary: &secret.K8sResolver{Reader: mgr.GetAPIReader()}, Fallback: envSecrets}

	// The durable record of every observed and reported interaction (rule 14, ADR-0145), chosen from the store registry.
	recorder, err := transcript.Open(transcriptStore, transcript.Config{Namespace: namespace, Path: transcriptDB})
	if err != nil {
		setupLog.Error(err, "Failed to open the transcript store", "store", transcriptStore, "path", transcriptDB)
		os.Exit(1)
	}
	defer func() { _ = recorder.Close() }()
	issuer := tokens.NewIssuer()

	// The model provider definitions (ADR-0116 §1): the proxy resolves a request's tier (or agent) to a concrete model
	// through them (rule 17), so the tier→model mapping is a resource, not a flag.
	modelProviders := &modelprovider.K8sResolver{Client: mgr.GetClient(), Namespace: namespace}
	providerResolver := &proxy.ProviderResolver{Providers: modelProviders, Secrets: secrets}
	// A run's model is chosen once by the AgentRun controller from the tier's candidate pool (ADR-0181 §2); the proxy
	// routes the run's token to it.
	// The model catalogs (ADR-0189 §1), selected by a provider's spec.catalog, keep a model the proxy cannot call
	// (e.g. one served only through /responses) out of the pool; each answer is cached per provider.
	// Copilot lists models it then refuses to this caller, so its candidates are also probed (one token, cached).
	copilotCatalog := &modelcatalog.Copilot{Secrets: secrets, Client: &http.Client{Timeout: 15 * time.Second}}
	modelCatalogs := &modelcatalog.Registry{
		Catalogs: map[string]modelcatalog.Catalog{"github-copilot": copilotCatalog},
		Probers:  map[string]modelcatalog.Prober{"github-copilot": copilotCatalog},
	}
	// The upstream registry keyed by API (ADR-0189 §4): a run speaks chat completions to the proxy, and a model served
	// only through /responses is reached by translating. The pool keeps a model only when one of these APIs serves it.
	upstream := proxy.Upstreams{
		proxy.APIChatCompletions: &proxy.HTTPUpstream{Secrets: secrets},
		proxy.APIResponses:       &proxy.ResponsesUpstream{Secrets: secrets},
	}
	// The APIs the proxy serves, in preference order: chat completions when a model supports both (no translation).
	serves := []modelcatalog.API{modelcatalog.API(proxy.APIChatCompletions), modelcatalog.API(proxy.APIResponses)}
	modelPool := &modelselect.ProviderPool{Providers: modelProviders, Secrets: secrets, Catalog: modelCatalogs, Probe: modelCatalogs, Serves: serves}
	runModels := &proxy.AgentRunModels{Runs: mgr.GetClient(), Providers: modelProviders, Namespace: namespace}

	// The control-plane services the data plane calls (ADR-0080 §4/§5). They bind to their own listener; the decide
	// routes never live here (SEC-15/16). The bwrap sandbox has no network, so it reaches them over a unix socket.
	// The proxy forwards to the real provider: the resolved provider's baseUrl + secretRef (ADR-0116 §2). The provider
	// key is resolved inside the upstream from its secretRef, never stored (rule 16); the fake stays for tests.
	modelProxy := &proxy.ModelProxy{Tokens: issuer, Upstream: upstream, Recorder: recorder, Resolver: providerResolver, Runs: runModels, MaxOutputTokens: maxOutputTokens}
	// The scoped tool surface (ADR-0080 §5) is served as MCP (ADR-0119 §1). It carries only the authoritative tools:
	// `publish_artifact`, which authorizes the type against the run's declared outputs, validates the content against
	// its ArtifactType's JSON Schema and records the Artifact (ADR-0113 §3). The run-end report contract (`finish`) is
	// the data plane's local contract, not an MCP tool, and the read-only code tools are gone — OpenCode's native file
	// tools replace them (ADR-0119 §3).
	artifactTypes := &artifacttype.K8sResolver{Client: mgr.GetClient(), Namespace: namespace}
	toolSurface := tools.NewSurface(recorder)
	// Mermaid diagrams are parsed by a long-lived Node helper with the console's Mermaid (ADR-0160). When it cannot run,
	// a publish with a diagram fails closed with an infrastructure error rather than recording an unparsed diagram.
	diagrams := &diagram.Node{Script: mermaidCheck, Timeout: mermaidTimeout}
	if n, err := resolveNode(nodePath); err != nil {
		setupLog.Error(err, "mermaid-check has no node; publishing a markdown artifact with a diagram will fail closed")
	} else {
		diagrams.Node = n
	}
	defer diagrams.Close()
	toolSurface.Register(tools.PublishArtifactDescriptor(),
		(&tools.ArtifactPublisher{Client: mgr.GetClient(), Types: artifactTypes, Namespace: namespace, Diagrams: diagrams,
			Validators: planValidators(mgr.GetClient(), &repository.K8sResolver{Client: mgr.GetClient(), Namespace: namespace}),
			Enrichers:  artifactEnrichers(mgr.GetClient())}).Tool())
	// A discussion's agent proposes review findings; only a Discussion's token is authorized (ADR-0191 §4).
	toolSurface.Register(tools.ProposeReviewFindingDescriptor(),
		(&tools.FindingProposer{Client: mgr.GetClient(), Registry: findings.Default()}).Tool())
	// One mux builder for every runtime-facing transport, so the route allowlist is one list (ADR-0187 §1). The
	// unversioned chat alias lets a client configured with the proxy's host:port (the in-site chat, ADR-0107 §2) reach
	// the same endpoint; finish asks which declared outputs are recorded before the run ends (ADR-0176 §2).
	// The per-run file exchange of a backend without a shared filesystem: the workspace bundle a runner pod clones and
	// the export it uploads (ADR-0187 §3/§4), under the data root. Other backends leave it empty (the routes then 404).
	runFiles := &backend.RunFiles{Root: filepath.Join(state.Root, "runs")}
	// Check pods fetch their candidate's bundle the same way, from a separate root (ADR-0187 §6).
	checkFiles := &backend.RunFiles{Root: filepath.Join(state.Root, "checks")}
	// Discussion pods fetch their code the same way and pull their turns through relays (ADR-0187 Q7).
	discussionFiles := &backend.RunFiles{Root: filepath.Join(state.Root, "discussions")}
	relays := &discussion.Relays{}
	audiences, ok := issuer.(tokens.AudienceVerifier)
	if !ok {
		setupLog.Error(errors.New("the token issuer does not report audiences"), "Cannot guard the runtime routes")
		os.Exit(1)
	}
	// The egress allowlist proxy asks here whether a check may open a connection (ADR-0202).
	egressGrants := &egress.Grants{}
	egressBlocked, err := egress.ParseCIDRs(kube.egressBlocked)
	if err != nil {
		setupLog.Error(err, "Invalid --egress-blocked-cidrs")
		os.Exit(1)
	}
	egressHandler := &egress.Handler{Subjects: issuer, Grants: egressGrants, Recorder: recorder, Blocked: egressBlocked}
	egressGrants.OnRevoke = egressHandler.Forget
	mux := services.NewMux(services.Handlers{
		ModelProxy: modelProxy,
		MCP:        &mcp.Server{Name: "software-factory", Version: "v2", Verifier: issuer, Surface: toolSurface},
		Outputs: &tools.OutputsHandler{Verifier: issuer,
			Outputs: &tools.RecordedOutputs{Client: mgr.GetAPIReader(), Namespace: namespace}},
		Workspace: &services.WorkspaceHandler{Verifier: issuer, Bundles: services.BundleChain{runFiles, checkFiles, discussionFiles},
			Audiences: audiences},
		Export:           &services.ExportHandler{Verifier: issuer, Sink: runFiles, MaxBytes: maxExportBytes},
		Events:           &services.EventsHandler{Verifier: issuer, Sink: runFiles, MaxBatchBytes: 1 << 20},
		Result:           &services.ResultHandler{Verifier: issuer, Sink: runFiles, MaxBytes: 8 << 20},
		DiscussionTurns:  &services.DiscussionTurnsHandler{Verifier: issuer, Turns: relays},
		DiscussionEvents: &services.DiscussionEventsHandler{Verifier: issuer, Turns: relays},
		EgressAuthorize:  egressHandler,
		// The route matrix (ADR-0187 Resolved question 14): each audience reaches only its routes.
		Audiences: audiences,
	})
	go serveServices(setupLog, servicesAddr, servicesSocket, mux)
	// The runtime TCP listener (ADR-0187 §1): pods reach the same routes over the network, TLS by default.
	if runtimeListener.Addr != "" {
		go serveRuntime(setupLog, runtimeListener, mux)
	}

	// Sources and connectors (ADR-0104): definitions are CRDs resolved from the API server (ADR-0115), connectors are
	// registered per type. The syncer maps a source's items to WorkItems (the anti-corruption layer). They are built here
	// so the UI's on-demand sync route (ADR-0131) and the outbox handlers below share one resolver and registry.
	sourceResolver := &source.K8sResolver{Client: mgr.GetClient(), Namespace: namespace}
	connectors := newConnectorRegistry(githubAPI, gitlabAPI, secrets)

	// The UI API binds to its own listener (ADR-0105 §1), separate from the runtime-facing services. Its console routes
	// are read-only and its chat surface can only create a chat session/ask — never approve, decide or publish (rule 8,
	// SEC-15/16). The source-sync route (ADR-0131) is the console's third write route: it only triggers a configured
	// source's sync through the narrow SyncTrigger port, and never moves an item.
	// Live updates (ADR-0133 §4): a change feed on the manager's shared informer cache (a watch, no extra polling), and
	// the restart route's adapter (the console's fourth write route; it writes spec.restart only).
	changes := changefeed.NewBroadcaster(namespace)
	if err := mgr.Add(&changefeed.Runnable{Broadcaster: changes, Cache: mgr.GetCache(), Scheme: mgr.GetScheme()}); err != nil {
		setupLog.Error(err, "Failed to add the change feed")
		os.Exit(1)
	}
	syncer := &source.Syncer{Client: mgr.GetClient(), Sources: sourceResolver, Connectors: connectors, Namespace: namespace}
	// Collaboration (ADR-0220 §2, amended by ADR-0221): one process-wide lock serializes owner transfers and gate
	// decisions; the ownership store additionally takes a per-item Lease to serialize owner transfers across processes
	// (gate decisions use the mutex and optimistic locking).
	collabLock := &collab.Mutex{}
	leases := &collab.LeaseLocker{Client: mgr.GetClient()}
	ownerStore := &ownership.Store{Client: mgr.GetClient(), Reader: mgr.GetAPIReader(), Events: mgr.GetEventRecorderFor("ownership"), Lock: collabLock, Leases: leases}
	restarter := &restart.Requester{Client: mgr.GetClient(), Lock: collabLock}
	// The decide/answer routes' adapter (ADR-0135): writes only the human-written Approval/Clarification spec fields.
	gates := &decide.Gates{Client: mgr.GetClient(), Lock: collabLock}
	// The UI listener's identity: OIDC verification + RoleMapping group→internal-role mapping + SubjectAccessReview
	// scoping (ADR-0220 §1, ADR-0223). The mapper reads RoleMapping CRs uncached from the API server so grants and
	// revocations take effect on the next request without a restart.
	var uiAuthenticator auth.Authenticator
	var uiAuthorizer auth.Authorizer
	if authOIDC {
		oidc := auth.NewOIDC(oidcIssuer, oidcClientID)
		roleMapper := &auth.K8sRoleMapper{Client: mgr.GetAPIReader(), Namespace: namespace}
		uiAuthenticator = &auth.MappingAuthenticator{Inner: oidc, Mapper: roleMapper}
		cs, err := kubernetes.NewForConfig(mgr.GetConfig())
		if err != nil {
			setupLog.Error(err, "Failed to build the authorization client")
			os.Exit(1)
		}
		uiAuthorizer = &auth.K8sAuthorizer{Reviews: cs.AuthorizationV1().SubjectAccessReviews()}
	}
	provider, err := providerRegistry(bwrapRunConfig{sessionsRoot: sessionsRoot, runner: runnerPath, node: nodePath,
		socket: servicesSocket, cacheRoot: cacheRoot}, kube.with(mgr.GetConfig(), mgr.GetScheme(), runFiles, issuer)).Build(dataPlaneName(backendName))
	if err != nil {
		setupLog.Error(err, "Failed to select the data-plane backend")
		os.Exit(1)
	}

	// The factory-owned mirrors: the run's export is ingested into one, and a later run's checkout is seeded from the
	// one holding the item's candidate (ADR-0127).
	mirrors := &ingest.GitBundleIngest{Root: ingestRoot}
	// A discussion's warm session (ADR-0191 §1): the same backend switch as the runs, an in-process manager bounding
	// idle time and concurrency, and the service the UI routes open and send through.
	discussions := &discussion.Manager{Launcher: discussionLauncher(provider, discussionFiles, relays), Tokens: issuer, Recorder: recorder,
		Events: mgr.GetEventRecorderFor("discussion"), Diagrams: diagrams,
		IdleTimeout: discussionIdle, MaxSessions: maxDiscussions}
	// The kubernetes backend's objects in the run namespace that nothing owns any more are swept (ADR-0187 Q9).
	if p, ok := provider.(*backend.KubernetesProvider); ok {
		if err := mgr.Add(&backend.Reaper{Site: &p.PodSite, Owners: mgr.GetAPIReader(), Interval: reapInterval,
			SucceededAfter: reapSucceededAfter, FailedAfter: reapFailedAfter}); err != nil {
			setupLog.Error(err, "Failed to add the run namespace reaper")
			os.Exit(1)
		}
	}
	if err := mgr.Add(discussions); err != nil {
		setupLog.Error(err, "Failed to add the discussion manager")
		os.Exit(1)
	}
	discussionService := &discussion.Service{Sessions: discussions, Client: mgr.GetClient(),
		Agents: &agent.K8sResolver{Client: mgr.GetClient(), Namespace: namespace},
		Skills: &skill.K8sResolver{Client: mgr.GetClient(), Namespace: namespace}, Mirror: mirrors}
	if err := (&controller.DiscussionReconciler{Client: mgr.GetClient(), Scheme: mgr.GetScheme(), Sessions: discussions,
		Changes: discussions.Changes()}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Failed to create controller", "controller", "discussion")
		os.Exit(1)
	}
	rebaser := &restart.Rebaser{Client: mgr.GetClient(), Refresher: source.RebaseRefresher{Syncer: syncer}, Lock: collabLock}
	go serveUI(setupLog, uiAddr, &ui.Handler{
		StaleAfter: staleAfter,
		Restart:    restarter,
		Retry:      &retry.Requester{Client: mgr.GetClient()},
		Feedback: &feedback.Submitter{Client: mgr.GetClient(), Decider: gates, Restarter: restarter,
			Events: mgr.GetEventRecorderFor("feedback")},
		Decider:          gates,
		Answerer:         gates,
		DecisionAnswerer: gates,
		Events:           changes,
		DataPlane:        dataPlaneName(backendName),
		Client:           mgr.GetClient(),
		Recorder:         recorder,
		Namespace:        namespace,
		Tokens:           issuer,
		ProxyBaseURL:     chatProxyBaseURL,
		ArtifactTypes:    artifactTypes,
		Sync:             syncer,
		Agents:           &agent.K8sResolver{Client: mgr.GetClient(), Namespace: namespace},
		Refresher:        source.UIRefresher{Syncer: syncer},
		Rebaser:          rebaser,
		Discussions:      discussionService,
		Findings:         &findings.Amender{Client: mgr.GetClient(), Types: artifactTypes, Registry: findings.Default()},
		Authenticated:    authOIDC,
		Authenticator:    uiAuthenticator,
		Authorizer:       uiAuthorizer,
		Owners:           ownerStore,
	})

	// Checks run from the factory-owned mirror through the same backend switch as the data plane (rule 18: checks run
	// in a sandbox, never on the host).
	checkExecutor, err := checkExecutorRegistry(bwrapCheckConfig{ingestRoot: ingestRoot, node: nodePath, cacheRoot: cacheRoot},
		kubeCheckConfig{kube: kube.with(mgr.GetConfig(), mgr.GetScheme(), runFiles, issuer), files: checkFiles, mirrorRoot: ingestRoot, egress: egressGrants, owners: mgr.GetAPIReader()}).Build(dataPlaneName(backendName))
	if err != nil {
		setupLog.Error(err, "Failed to select the check executor")
		os.Exit(1)
	}
	// A restarted manager rebuilds the live checks' egress grants before any check is polled (ADR-0202 §6).
	if r, ok := checkExecutor.(manager.Runnable); ok {
		if err := mgr.Add(r); err != nil {
			setupLog.Error(err, "Failed to add the egress grant restore")
			os.Exit(1)
		}
	}

	// A manual item's pull request opens on its repository's own remote (ADR-0161 §8): one host per hosting type.
	repoHosts := source.NewRepositoryHosts(&repository.K8sResolver{Client: mgr.GetClient(), Namespace: namespace})
	repoHosts.Register("github", source.GitHubHost{APIBase: githubAPI})
	repoHosts.Register("gitlab-mr", source.GitLabHost{APIBase: gitlabAPI})
	if err := (&controller.AgentRunReconciler{
		Client:          mgr.GetClient(),
		Scheme:          mgr.GetScheme(),
		Provider:        provider,
		Ingestor:        mirrors,
		Changes:         mirrors,
		Mirror:          mirrors,
		Recorder:        recorder,
		Tokens:          issuer,
		ArtifactTypes:   artifactTypes,
		Repositories:    &repository.K8sResolver{Client: mgr.GetClient(), Namespace: namespace},
		SandboxProfiles: &sandboxprofile.K8sResolver{Client: mgr.GetClient(), Namespace: namespace},
		Agents:          &agent.K8sResolver{Client: mgr.GetClient(), Namespace: namespace},
		Skills:          &skill.K8sResolver{Client: mgr.GetClient(), Namespace: namespace},
		Outputs:         mgr.GetAPIReader(),
		ModelPool:       modelPool,
		ModelSelector:   modelselect.FirstFit{},
		Events:          mgr.GetEventRecorderFor("agentrun-controller"),
		Produced:        controller.ProducedInputs{Transcripts: recorder, Sources: sourceResolver, PRContexts: connectors, Hosts: repoHosts, Comparers: connectors},
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Failed to create controller", "controller", "agentrun")
		os.Exit(1)
	}
	// The outbox (ADR-0104): every outbound effect is an OutboxMessage delivered through the handler registry. The
	// source resolver and connectors were built above, shared with the UI's on-demand sync route (ADR-0131).
	outboxStore := &outbox.StoreOutbox{Client: mgr.GetClient()}
	handlers := outbox.NewRegistry()
	handlers.Register(&source.CommentHandler{Sources: sourceResolver, Connectors: connectors})
	// A publish pushes the item's candidate to its pull request branch and opens the pull request once (ADR-0161).
	handlers.Register(&source.PullRequestHandler{Sources: sourceResolver, Connectors: connectors, Hosts: repoHosts,
		Items:    source.K8sItemRepositories{Client: mgr.GetClient()},
		Branches: &workspace.BranchPusher{MirrorRoot: ingestRoot, Repositories: &repository.K8sResolver{Client: mgr.GetClient(), Namespace: namespace}, Secrets: secrets}})
	handlers.Register(&source.PRReplyHandler{Sources: sourceResolver, Connectors: connectors, Hosts: repoHosts})
	handlers.Register(&source.IssueHandler{Sources: sourceResolver, Connectors: connectors})
	handlers.Register(&source.ReviewHandler{Sources: sourceResolver, Connectors: connectors})
	// A review's follow-up round: one thread verdict per message — a reaction or a follow-up reply (ADR-0172 §6).
	handlers.Register(&source.ReviewThreadHandler{Sources: sourceResolver, Connectors: connectors})
	// The service desk's reply (ADR-0070, ADR-0129 §1). No connector registers a ReplyPublisher yet: a reply carries a
	// visibility, which the GitHub connector's comments cannot express and the Jira connector does not implement. The
	// handler is wired so the `reply` effect has a registered action; delivery fails visibly until a connector supports
	// it (the item still completes — the outbox message is a separate resource, ADR-0129 §5).
	handlers.Register(&source.ReplyHandler{Sources: sourceResolver, Connectors: connectors})

	// The watch gates' watchers (ADR-0161): the item's pull request is watched for feedback, a merge or a close.
	watchers := watch.NewRegistry()
	watchers.Register(gate.TypePullRequestFeedback, &prfeedback.Watcher{Client: mgr.GetClient(), Sources: sourceResolver, Connectors: connectors, Hosts: repoHosts,
		Repositories: &repository.K8sResolver{Client: mgr.GetClient(), Namespace: namespace}})
	// A posted review is followed up on the author's replies and new commits, bounded (ADR-0172).
	watchers.Register(gate.TypeReviewFollowUp, &reviewfollowup.Watcher{Client: mgr.GetClient(), Sources: sourceResolver, Connectors: connectors})
	if err := (&controller.WorkItemReconciler{
		Client:       mgr.GetClient(),
		Scheme:       mgr.GetScheme(),
		Outbox:       outboxStore,
		Sources:      sourceResolver,
		Gates:        gate.Default(),
		Publish:      publish.Default(),
		Repositories: &repository.K8sResolver{Client: mgr.GetClient(), Namespace: namespace},
		Events:       mgr.GetEventRecorderFor("workitem"),
		CheckLogs:    recorder,
		APIReader:    mgr.GetAPIReader(),
		Watchers:     watchers,
		// Fan-out steps (ADR-0170): the branch-source registry and the global cap on running branches.
		BranchSources:         fanout.Default(),
		MaxConcurrentBranches: maxConcurrentBranches,
		// each-family fan-outs expand over the same pool the AgentRun controller selects from (ADR-0207).
		ModelPool: modelPool,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Failed to create controller", "controller", "workitem")
		os.Exit(1)
	}
	// Automatic re-review at a pull request's new head (ADR-0211): the console's Rebaser, driven by a reconciler.
	if err := (&controller.AutoRebaseReconciler{
		Client:       mgr.GetClient(),
		Repositories: &repository.K8sResolver{Client: mgr.GetClient(), Namespace: namespace},
		Rebaser:      rebaser,
		Events:       mgr.GetEventRecorderFor("workitem-autorebase"),
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Failed to create controller", "controller", "workitem-autorebase")
		os.Exit(1)
	}
	// Approval policies (ADR-0180): evaluated in the control plane from its own records, wired only here.
	if err := (&controller.ApprovalReconciler{
		Client: mgr.GetClient(),
		Scheme: mgr.GetScheme(),
		Policies: &approvalpolicy.Engine{
			Policies: &approvalpolicy.K8sResolver{Client: mgr.GetClient()},
			Signals:  approvalpolicy.DefaultRegistry(),
			Facts:    &controller.ApprovalFacts{Client: mgr.GetClient(), Changes: mirrors},
		},
		Events: mgr.GetEventRecorderFor("approval"),
		Lock:   collabLock,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Failed to create controller", "controller", "approval")
		os.Exit(1)
	}
	if err := (&controller.ClarificationReconciler{
		Client: mgr.GetClient(),
		Scheme: mgr.GetScheme(),
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Failed to create controller", "controller", "clarification")
		os.Exit(1)
	}
	if err := (&controller.WorkspaceReconciler{
		Client:   mgr.GetClient(),
		Scheme:   mgr.GetScheme(),
		Resolver: &repository.K8sResolver{Client: mgr.GetClient(), Namespace: namespace},
		// The preparer forks from a local path or clones a remote (ADR-0120); a private remote's token is resolved from
		// its git.secretRef at clone time, never stored (rule 16).
		Preparer: &workspace.GitPreparer{Root: workspacesRoot, Secrets: secrets},
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Failed to create controller", "controller", "workspace")
		os.Exit(1)
	}
	if err := (&controller.CheckRunReconciler{
		Client:          mgr.GetClient(),
		Scheme:          mgr.GetScheme(),
		Resolver:        &repository.K8sResolver{Client: mgr.GetClient(), Namespace: namespace},
		SandboxProfiles: &sandboxprofile.K8sResolver{Client: mgr.GetClient(), Namespace: namespace},
		Executor:        checkExecutor,
		Logs:            recorder,
		Events:          mgr.GetEventRecorderFor("checkrun"),
		// ADR-0155: scoped checks run on the modules their change affects, resolved in the candidate's mirror.
		Scope: scope.MirrorResolver{Locate: func(ctx context.Context, commit string) (string, error) {
			return ingest.Locate(ctx, ingestRoot, commit)
		}},
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Failed to create controller", "controller", "checkrun")
		os.Exit(1)
	}
	if err := (&controller.OutboxMessageReconciler{
		Client:   mgr.GetClient(),
		Scheme:   mgr.GetScheme(),
		Handlers: handlers,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Failed to create controller", "controller", "outboxmessage")
		os.Exit(1)
	}
	if err := (&controller.ArtifactReconciler{
		Client: mgr.GetClient(),
		Scheme: mgr.GetScheme(),
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Failed to create controller", "controller", "artifact")
		os.Exit(1)
	}
	// Feedback notes (ADR-0123): the console writes them, this controller confirms they are recorded.
	if err := (&controller.FeedbackReconciler{
		Client: mgr.GetClient(),
		Scheme: mgr.GetScheme(),
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Failed to create controller", "controller", "feedback")
		os.Exit(1)
	}
	// No controller-runtime webhook server is registered, so the manager starts without webhook certificates or
	// manifests; the guarded human-written fields are enforced by shipped ValidatingAdmissionPolicies instead.
	// +kubebuilder:scaffold:builder

	// The source poller is off by default (--sync-interval 0), so dev and tests never make network calls (ADR-0104 §6).
	if syncInterval > 0 {
		if err := mgr.Add(&sourcePoller{
			log:      setupLog,
			interval: syncInterval,
			sources:  sourceResolver,
			syncer:   &source.Syncer{Client: mgr.GetClient(), Sources: sourceResolver, Connectors: connectors, Namespace: namespace},
		}); err != nil {
			setupLog.Error(err, "Failed to add the source poller")
			os.Exit(1)
		}
	}

	if err := mgr.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		setupLog.Error(err, "Failed to set up health check")
		os.Exit(1)
	}
	if err := mgr.AddReadyzCheck("readyz", healthz.Ping); err != nil {
		setupLog.Error(err, "Failed to set up ready check")
		os.Exit(1)
	}

	setupLog.Info("Starting manager")
	if err := mgr.Start(ctrl.SetupSignalHandler()); err != nil {
		setupLog.Error(err, "Failed to run manager")
		os.Exit(1)
	}
}

// serveServices runs the model proxy and the tool surface on the unix socket (the bwrap sandbox has no network) and on
// the TCP address (the UI's chat route reaches the proxy there). Either may be empty to disable it.
func serveServices(log logr.Logger, addr, socket string, mux *http.ServeMux) {
	if socket != "" {
		_ = os.Remove(socket)
		listener, err := net.Listen("unix", socket)
		if err != nil {
			log.Error(err, "control-plane services failed to listen", "socket", socket)
		} else {
			log.Info("Starting control-plane services", "socket", socket)
			go func() {
				if err := http.Serve(listener, mux); err != nil {
					log.Error(err, "control-plane services stopped", "socket", socket)
				}
			}()
		}
	}
	if addr == "" {
		return
	}
	log.Info("Starting control-plane services", "address", addr)
	if err := http.ListenAndServe(addr, mux); err != nil {
		log.Error(err, "control-plane services stopped", "address", addr)
	}
}

// serveRuntime runs the runtime-facing routes on the TCP listener pods reach (ADR-0187 §1). It is never the UI
// listener; the run-scoped token check stays in each handler.
func serveRuntime(log logr.Logger, cfg services.RuntimeListener, mux *http.ServeMux) {
	listener, err := cfg.Listen()
	if err != nil {
		log.Error(err, "runtime listener failed to listen", "address", cfg.Addr)
		return
	}
	log.Info("Starting runtime listener", "address", cfg.Addr, "tls", !cfg.Insecure, "mtls", cfg.ClientCA != "")
	// Header and idle timeouts bound slow clients on a network listener; no write timeout, the proxy streams SSE.
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
	if err := srv.Serve(listener); err != nil {
		log.Error(err, "runtime listener stopped", "address", cfg.Addr)
	}
}

// loopbackAddress reports whether a bind address is loopback-only (127.0.0.1, ::1 or localhost): the explicit
// unauthenticated UI mode is allowed only there (ADR-0220 §1).
func loopbackAddress(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// serveUI runs the read-only UI API on its own listener (ADR-0105 §1).
func serveUI(log logr.Logger, addr string, handler http.Handler) {
	log.Info("Starting control-plane UI API", "address", addr)
	if err := http.ListenAndServe(addr, handler); err != nil {
		log.Error(err, "control-plane UI API stopped")
	}
}

// dataPlaneName is the backend name the console shows (ADR-0133 §7): the empty default is the fake backend.
func dataPlaneName(backend string) string {
	if backend == "" {
		return "fake"
	}
	return backend
}

// providerRegistry is the composition root's data-plane backends (AGENTS.md rule 3/4), chosen by --runtime-backend.
// bwrapRunConfig is what the bwrap run backend needs; each backend's factory captures its own config.
type bwrapRunConfig struct{ sessionsRoot, runner, node, socket, cacheRoot string }

// bwrapCheckConfig is what the bwrap check executor needs.
type bwrapCheckConfig struct{ ingestRoot, node, cacheRoot string }

// kubeRunConfig is what the kubernetes run backend needs (ADR-0187 §2).
type kubeRunConfig struct {
	namespace, image, runtimeURL, caSecret, serviceAccount string
	networkPolicyEnforced                                  bool
	runtimeService                                         string
	egressURL, egressService, egressBlocked                string
	canaryBound                                            time.Duration
	runtimeClasses                                         string
	canaryExempt                                           string
	cacheMode, cacheStorageClass, cacheAccessMode          string
	cacheSize                                              string
	// client overrides the uncached client built from restConfig (tests of the composition root).
	client     client.Client
	restConfig *rest.Config
	scheme     *k8sruntime.Scheme
	files      *backend.RunFiles
	tokens     tokens.Issuer
}

// cacheClaims is the per-profile shared check caches (ADR-0203), or nil for per-pod emptyDirs.
func (k kubeRunConfig) cacheClaims(site *backend.PodSite) (*checks.CacheClaims, error) {
	switch k.cacheMode {
	case "", "emptyDir":
		return nil, nil
	case "pvc":
	default:
		return nil, fmt.Errorf("--cache-mode %q: want pvc or emptyDir", k.cacheMode)
	}
	mode := corev1.PersistentVolumeAccessMode(k.cacheAccessMode)
	if mode != corev1.ReadWriteMany && mode != corev1.ReadWriteOnce {
		return nil, fmt.Errorf("--cache-access-mode %q: want ReadWriteMany or ReadWriteOnce", k.cacheAccessMode)
	}
	size, err := resource.ParseQuantity(k.cacheSize)
	if err != nil || size.Sign() <= 0 {
		return nil, fmt.Errorf("--cache-size %q: want a positive quantity", k.cacheSize)
	}
	return &checks.CacheClaims{Client: site.Client, Namespace: site.Namespace, StorageClass: k.cacheStorageClass, AccessMode: mode, Size: size}, nil
}

// site is the shared pod site of the kubernetes backend (runner and check pods), validated.
func (k kubeRunConfig) site() (*backend.PodSite, backend.ClientsetLogs, error) {
	if k.image == "" || k.runtimeURL == "" || k.namespace == "" {
		return nil, backend.ClientsetLogs{}, errors.New("the kubernetes backend needs --runner-image, --runtime-url and --run-namespace")
	}
	// The pods' isolation rests on NetworkPolicy (default deny, egress only to the runtime listener): the operator
	// asserts the cluster's CNI enforces it — a declared, recorded assumption, not a probe (ADR-0187 §5, Q3).
	if !k.networkPolicyEnforced {
		return nil, backend.ClientsetLogs{}, errors.New("the kubernetes backend needs --assert-networkpolicy-enforced: runner pods are isolated only by NetworkPolicy, so the cluster's CNI must enforce it")
	}
	if k.restConfig == nil {
		return nil, backend.ClientsetLogs{}, errors.New("the kubernetes backend needs a cluster connection")
	}
	// Uncached: the manager's cache watches the factory's namespace, the pods live in the run namespace.
	c := k.client
	if c == nil {
		var err error
		if c, err = client.New(k.restConfig, client.Options{Scheme: k.scheme}); err != nil {
			return nil, backend.ClientsetLogs{}, err
		}
	}
	cs, err := kubernetes.NewForConfig(k.restConfig)
	if err != nil {
		return nil, backend.ClientsetLogs{}, err
	}
	site := &backend.PodSite{Client: c, Namespace: k.namespace, Image: k.image, RuntimeURL: k.runtimeURL,
		CASecret: k.caSecret, ServiceAccount: k.serviceAccount, CanaryBound: k.canaryBound}
	for _, e := range strings.Split(k.canaryExempt, ",") {
		if e = strings.TrimSpace(e); e != "" {
			site.CanaryExempt = append(site.CanaryExempt, e)
		}
	}
	if len(site.CanaryExempt) > 0 {
		// A weakened check of the pods' isolation: kind only, never on EKS (ADR-0187 §5, ADR-0198 Deferred).
		setupLog.Info("WARNING: network canary probes are exempted on this cluster; pods are not checked against them — kind only, never set this on EKS",
			"exempt", site.CanaryExempt)
	}
	resolver, err := isolationResolver(c, k.runtimeClasses)
	if err != nil {
		return nil, backend.ClientsetLogs{}, err
	}
	site.Isolation = resolver
	if k.runtimeService != "" {
		aliases, err := runtimeHostAliases(c, k.runtimeService, k.runtimeURL)
		if err != nil {
			return nil, backend.ClientsetLogs{}, err
		}
		site.HostAliases = aliases
	}
	if k.egressService != "" && k.egressURL != "" {
		// The egress proxy is reached like the runtime listener: by its ClusterIP, no DNS (ADR-0202).
		aliases, err := runtimeHostAliases(c, k.egressService, k.egressURL)
		if err != nil {
			return nil, backend.ClientsetLogs{}, fmt.Errorf("the egress proxy: %w", err)
		}
		site.HostAliases = append(site.HostAliases, aliases...)
	}
	if a, ok := k.tokens.(tokens.Adopter); ok {
		site.Tokens = a
	}
	return site, backend.ClientsetLogs{Clientset: cs}, nil
}

// isolationResolver maps the isolation classes to RuntimeClasses (--runtime-class) and lists the RuntimeClasses the
// cluster has, so a class it cannot serve is refused at the first run, never downgraded (ADR-0198 §1/§4). It logs the
// classes this deployment can serve.
func isolationResolver(c client.Client, flagValue string) (*isolation.Resolver, error) {
	mapping, err := isolation.ParseMapping(flagValue)
	if err != nil {
		return nil, err
	}
	var classes nodev1.RuntimeClassList
	if err := c.List(context.Background(), &classes); err != nil {
		return nil, fmt.Errorf("list the cluster's RuntimeClasses: %w", err)
	}
	available := map[string]bool{}
	for _, rc := range classes.Items {
		available[rc.Name] = true
	}
	r := &isolation.Resolver{Mapping: mapping, Available: available}
	setupLog.Info("Isolation classes this deployment can serve", "classes", r.Servable(), "default", isolation.DefaultClass)
	return r, nil
}

// runtimeHostAliases resolves the runtime listener's Service to its ClusterIP, named as the runtime URL's host in the
// pods' /etc/hosts: the pods reach the listener without DNS, and the listener's certificate names that host.
func runtimeHostAliases(c client.Client, service, runtimeURL string) ([]corev1.HostAlias, error) {
	ns, name, ok := strings.Cut(service, "/")
	if !ok || ns == "" || name == "" {
		return nil, fmt.Errorf("--runtime-service %q: want namespace/name", service)
	}
	u, err := url.Parse(runtimeURL)
	if err != nil || u.Hostname() == "" {
		return nil, fmt.Errorf("--runtime-url %q has no host", runtimeURL)
	}
	if net.ParseIP(u.Hostname()) != nil {
		return nil, nil
	}
	var svc corev1.Service
	if err := c.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: name}, &svc); err != nil {
		return nil, fmt.Errorf("resolve the runtime listener's Service %s: %w", service, err)
	}
	if svc.Spec.ClusterIP == "" || svc.Spec.ClusterIP == corev1.ClusterIPNone {
		return nil, fmt.Errorf("the runtime listener's Service %s has no ClusterIP", service)
	}
	return []corev1.HostAlias{{IP: svc.Spec.ClusterIP, Hostnames: []string{u.Hostname()}}}, nil
}

// kubeCheckConfig is what the kubernetes check executor needs beyond the shared pod site (ADR-0187 §6).
type kubeCheckConfig struct {
	kube kubeRunConfig
	// egress is the grant table the egress authorize route reads (ADR-0202).
	egress     egress.Granter
	files      *backend.RunFiles
	mirrorRoot string
	// owners reads CheckRuns uncached, so only live checks' egress grants are restored (ADR-0214).
	owners client.Reader
}

func (k kubeRunConfig) with(cfg *rest.Config, scheme *k8sruntime.Scheme, files *backend.RunFiles, issuer tokens.Issuer) kubeRunConfig {
	k.restConfig, k.scheme, k.files, k.tokens = cfg, scheme, files, issuer
	return k
}

func providerRegistry(bw bwrapRunConfig, kube kubeRunConfig) *backendreg.Registry[runtimepkg.Provider] {
	reg := backendreg.New[runtimepkg.Provider]()
	reg.Register("kubernetes", func() (runtimepkg.Provider, error) {
		site, logs, err := kube.site()
		if err != nil {
			return nil, err
		}
		p := &backend.KubernetesProvider{PodSite: *site, Logs: logs, Files: kube.files}
		// Runs mount the same per-profile cache claim the checks fill, read-only (ADR-0205).
		claims, err := kube.cacheClaims(site)
		if err != nil {
			return nil, err
		}
		if claims != nil {
			p.Caches = claims
		}
		return p, nil
	})
	reg.Register("fake", func() (runtimepkg.Provider, error) { return runtimepkg.NewFake(), nil })
	reg.Register("bwrap", func() (runtimepkg.Provider, error) {
		if bw.socket == "" {
			return nil, errors.New("the bwrap backend needs --services-socket (the sandbox has no network)")
		}
		if bw.runner == "" {
			return nil, errors.New("the bwrap backend needs --runner (the data-plane runner path)")
		}
		node, err := resolveNode(bw.node)
		if err != nil {
			return nil, err
		}
		binds := []string{filepath.Dir(node), filepath.Dir(filepath.Dir(node))}
		p := backend.NewBwrapProvider(bw.sessionsRoot, bw.runner, node, bw.socket, binds)
		p.CacheRoot = bw.cacheRoot
		return p, nil
	})
	return reg
}

// discussionLauncher starts discussion hosts on the selected data-plane backend (ADR-0191 §1): bwrap runs the real
// runner in its serve-turns mode; the fake answers in process so the console works without a sandbox.
func discussionLauncher(provider runtimepkg.Provider, files *backend.RunFiles, relays *discussion.Relays) discussion.Launcher {
	if p, ok := provider.(*backend.BwrapProvider); ok {
		return &backend.BwrapDiscussions{Provider: p}
	}
	// A warm pod per Discussion that pulls its turns over the runtime listener (ADR-0187 Q7).
	if p, ok := provider.(*backend.KubernetesProvider); ok {
		return &backend.KubernetesDiscussions{Site: &p.PodSite, Files: files, Relays: relays}
	}
	return &discussion.FakeLauncher{Reply: func(_ discussion.Spec, _, text string) ([]discussion.Event, string) {
		return nil, "(fake data plane) I would look into: " + text
	}}
}

// resolveNode returns the absolute node binary path: --node when set, else node on PATH. The bwrap backend needs it to
// bind the toolchain and to put its directory on PATH.
func resolveNode(node string) (string, error) {
	if node == "" {
		resolved, err := exec.LookPath("node")
		if err != nil {
			return "", errors.New("the bwrap backend needs node on PATH or --node")
		}
		node = resolved
	}
	abs, err := filepath.Abs(node)
	if err != nil {
		return "", err
	}
	return abs, nil
}

// checkExecutorRegistry is the checks executors, chosen by the same --runtime-backend as the data plane (AGENTS.md
// rule 18: checks run inside a sandbox, never on the host). The bwrap executor gets the same toolchain the run sandbox
// gets — the node binary and its binds — so a check that needs the repository's language runtime finds it (ADR-0126).
func checkExecutorRegistry(bw bwrapCheckConfig, kc kubeCheckConfig) *backendreg.Registry[checks.Executor] {
	reg := backendreg.New[checks.Executor]()
	// One pod per CheckRun in the run namespace (ADR-0187 §6).
	reg.Register("kubernetes", func() (checks.Executor, error) {
		site, logs, err := kc.kube.site()
		if err != nil {
			return nil, err
		}
		exec := &checks.KubernetesExecutor{Site: site, Files: kc.files, MirrorRoot: kc.mirrorRoot, Tokens: kc.kube.tokens, Logs: logs,
			Owners: kc.owners}
		claims, err := kc.kube.cacheClaims(site)
		if err != nil {
			return nil, err
		}
		exec.Caches = claims
		if kc.kube.egressURL != "" && kc.egress != nil {
			exec.Egress = &checks.EgressSite{ProxyURL: kc.kube.egressURL, Grants: kc.egress}
		}
		return exec, nil
	})
	reg.Register("fake", func() (checks.Executor, error) { return &checks.FakeExecutor{}, nil })
	reg.Register("bwrap", func() (checks.Executor, error) {
		resolved, err := resolveNode(bw.node)
		if err != nil {
			return nil, err
		}
		binds := []string{filepath.Dir(resolved), filepath.Dir(filepath.Dir(resolved))}
		return &checks.BwrapExecutor{Root: bw.ingestRoot, Node: resolved, Binds: binds, CacheRoot: bw.cacheRoot}, nil
	})
	return reg
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// envOrInt reads an integer environment variable, falling back to fallback when unset or unparseable.
func envOrInt(key string, fallback int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return fallback
}

// sourcePoller periodically syncs every known source (ADR-0104 §6). It is off by default: the composition root only
// adds it when --sync-interval is positive, so dev and tests never make network calls.
type sourcePoller struct {
	log      logr.Logger
	interval time.Duration
	sources  source.Catalog
	syncer   *source.Syncer
}

// Start syncs every source on each tick until the context is cancelled.
func (p *sourcePoller) Start(ctx context.Context) error {
	ticker := time.NewTicker(p.interval)
	defer ticker.Stop()
	p.log.Info("Starting the source poller", "interval", p.interval.String())
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			names, err := p.sources.Names(ctx)
			if err != nil {
				p.log.Error(err, "Could not list sources")
				continue
			}
			for _, name := range names {
				// Webhook reception is deferred (ADR-0104 §6): a `mode: webhook` source is not polled here.
				src, err := p.sources.Resolve(ctx, name)
				if err != nil {
					p.log.Error(err, "Could not resolve source", "source", name)
					continue
				}
				if src.Sync.Mode == "webhook" {
					continue
				}
				created, updated, err := p.syncer.Sync(ctx, name)
				if err != nil {
					p.log.Error(err, "Source sync failed", "source", name)
					continue
				}
				p.log.Info("Synced source", "source", name, "created", created, "updated", updated)
			}
		}
	}
}

// artifactEnrichers rewrite accepted content with facts only the control plane observes: a judge's raisedBy families
// (ADR-0188 §2) and a retrospective's baselines (ADR-0196 §2).
func artifactEnrichers(c client.Client) map[string]tools.ArtifactEnricher {
	stamp := &fanout.FamilyStamper{Client: c}
	return map[string]tools.ArtifactEnricher{planvalidate.CodeReviewReport: stamp, reviewfollowup.ReportType: stamp,
		// A retrospective's action items carry the factory's baseline, never the agent's (ADR-0196 §2).
		planvalidate.RetrospectiveReport: &planvalidate.RetroBaselines{Client: c}}
}

// planValidators registers the plan artifacts' publish-time validation (ADR-0147): the units-of-work manifest and the
// validation plan are checked against the item's declared readiness checks with the engine's own rules.
func planValidators(c client.Client, repos repository.Resolver) map[string]tools.ArtifactValidator {
	v := &planvalidate.Validator{Client: c, Repositories: repos}
	// A judge of a fan-out step attributes every finding to the branches that raised it (ADR-0170 §4).
	judge := &fanout.Validator{Client: c}
	return map[string]tools.ArtifactValidator{planvalidate.UnitsOfWork: v, planvalidate.ValidationPlan: v, planvalidate.ImplementationPlan: v, planvalidate.RetrospectiveReport: v,
		planvalidate.CodeReviewReport: tools.ValidatorChain{v, judge},
		// A review's follow-up round is bounded at publish: thread verdicts, the budget and new code only (ADR-0172 §3/§4).
		reviewfollowup.ReportType: tools.ValidatorChain{&reviewfollowup.Validator{Client: c}, judge}}
}
