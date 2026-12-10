package tools

import (
	"sigs.k8s.io/controller-runtime/pkg/log"

	"context"
	"encoding/json"
	"net/http"

	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1alpha1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/artifact"
	"github.com/ron96g/beltwise/controlplane/internal/mcp"
	"github.com/ron96g/beltwise/controlplane/internal/tokens"
)

// OutputsPath is the route `finish` asks before the run ends (ADR-0176 §2), on the runtime-facing services listener.
const OutputsPath = "/run/outputs"

// OutputStatus is what the factory recorded of a run's declared outputs.
type OutputStatus struct {
	Declared []string `json:"declared"`
	Recorded []string `json:"recorded"`
	Missing  []string `json:"missing"`
}

// OutputQuery answers which of a run's declared outputs are recorded. The factory is the authority (rule 19).
type OutputQuery interface {
	Outputs(ctx context.Context, run string) (OutputStatus, error)
}

// RecordedOutputs is the OutputQuery over the API server: a declared output is recorded when its Artifact exists.
type RecordedOutputs struct {
	Client    client.Reader
	Namespace string
}

// Outputs implements OutputQuery.
func (o *RecordedOutputs) Outputs(ctx context.Context, run string) (OutputStatus, error) {
	var agentRun factoryv1alpha1.AgentRun
	if err := o.Client.Get(ctx, types.NamespacedName{Namespace: o.Namespace, Name: run}, &agentRun); err != nil {
		return OutputStatus{}, err
	}
	missing, err := artifact.Missing(ctx, o.Client, &agentRun)
	if err != nil {
		return OutputStatus{}, err
	}
	gone := map[string]bool{}
	for _, m := range missing {
		gone[m] = true
	}
	st := OutputStatus{Declared: append([]string{}, agentRun.Spec.Outputs...), Recorded: []string{}, Missing: []string{}}
	for _, typ := range agentRun.Spec.Outputs {
		if gone[typ] {
			st.Missing = append(st.Missing, typ)
		} else {
			st.Recorded = append(st.Recorded, typ)
		}
	}
	return st, nil
}

// OutputsHandler serves OutputsPath: a GET authorized by the run-scoped token, answering for the token's run only.
type OutputsHandler struct {
	Verifier mcp.Verifier
	Outputs  OutputQuery
}

func (h *OutputsHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if h.Verifier == nil || h.Outputs == nil {
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
		return
	}
	run, ok := h.Verifier.Verify(tokens.Bearer(r))
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	st, err := h.Outputs.Outputs(r.Context(), run)
	if err != nil {
		// The detail stays on this side of the boundary; the runtime only learns that the ledger is unavailable.
		log.FromContext(r.Context()).Error(err, "Could not read the run's recorded outputs", "run", run)
		http.Error(w, "output ledger unavailable", http.StatusInternalServerError)
		return
	}
	w.Header().Set("content-type", "application/json")
	_ = json.NewEncoder(w).Encode(st)
}
