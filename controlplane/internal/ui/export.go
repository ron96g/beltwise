package ui

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/ron96g/beltwise/controlplane/internal/export"
)

// exportItem returns the item name in `/api/v1/workitems/{name}/export.md`, or "".
func exportItem(path string) string {
	rest, ok := strings.CutPrefix(path, "/api/v1/workitems/")
	if !ok {
		return ""
	}
	name, ok := strings.CutSuffix(rest, "/export.md")
	if !ok || name == "" || strings.Contains(name, "/") {
		return ""
	}
	return name
}

// exportDesign serves the item's design as one Markdown file (ADR-0177). A read: it changes nothing.
func (h *Handler) exportDesign(w http.ResponseWriter, r *http.Request, name string) {
	doc, err := h.design(r, name)
	switch {
	case errors.Is(err, errItemNotFound):
		http.NotFound(w, r)
		return
	case err != nil:
		internalError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`-design.md"`)
	_, _ = w.Write(doc)
}

// ExportDesign implements export.Exporter, the seam the MCP server (X1) reuses.
func (h *Handler) ExportDesign(ctx context.Context, namespace, item string) ([]byte, error) {
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, "/?"+url.Values{"namespace": {namespace}}.Encode(), nil)
	if err != nil {
		return nil, err
	}
	return h.design(r, item)
}

var _ export.Exporter = (*Handler)(nil)

// design builds the export from the same projection the item detail serves: live artifacts of design-marked types,
// the decision ledger and the submitted feedback.
func (h *Handler) design(r *http.Request, name string) ([]byte, error) {
	detail, item, err := h.buildDetail(r, name)
	if err != nil {
		return nil, err
	}
	in := export.Input{ExportedAt: time.Now()}
	if h.Now != nil {
		in.ExportedAt = h.Now()
	}
	it := detail.Item
	in.Item = export.Item{Name: it.Name, Namespace: it.Namespace, Title: it.Title, Phase: string(it.Phase), Stage: it.Stage, Commit: it.Revision}
	if it.SourceRef != nil {
		in.Item.Source = it.SourceRef.Name
	}
	if it.ExternalRef != nil {
		in.Item.SourceID, in.Item.SourceURL = it.ExternalRef.ID, it.ExternalRef.URL
	}
	for _, ref := range it.RepositoryRefs {
		in.Item.Repositories = append(in.Item.Repositories, ref.Name)
	}
	if in.Item.Commit == "" {
		for _, ws := range detail.Workspaces {
			if ws.BaseCommit != "" {
				in.Item.Commit = ws.BaseCommit
				break
			}
		}
	}
	if pr := item.Status.PullRequest; pr != nil {
		in.Item.PullRequestURL, in.Item.PullRequestNumber = pr.URL, int(pr.Number)
	}
	if detail.Workflow != nil {
		in.Item.Workflow = detail.Workflow.Name
		in.StageOrder = detail.Workflow.Stages
	}
	// The design set is read from the types; an export that cannot tell which artifacts belong to it fails instead of
	// looking complete.
	if h.ArtifactTypes == nil {
		return nil, fmt.Errorf("export design: no artifact type resolver")
	}
	{
		for _, a := range detail.Artifacts { // live only: buildDetail omits superseded artifacts
			typ, err := h.ArtifactTypes.Resolve(r.Context(), a.Type)
			if err != nil {
				return nil, fmt.Errorf("export design: resolve artifact type %q: %w", a.Type, err)
			}
			if !typ.ExportDesign {
				continue
			}
			in.Artifacts = append(in.Artifacts, export.Artifact{
				Name: a.Name, Type: a.Type, Stage: a.Stage, Format: typ.Format, Content: a.Content, Schema: typ.RawSchema,
			})
		}
	}
	for _, d := range detail.DecisionLedger {
		in.Decisions = append(in.Decisions, export.Decision{ID: d.ID, Question: d.Question, Choice: d.Choice, Note: d.Note, By: d.By, At: d.At})
	}
	for _, fb := range detail.Feedback {
		if !fb.Submitted {
			continue
		}
		in.Feedback = append(in.Feedback, export.Note{Target: fb.Target, Stage: fb.Stage, Quote: fb.Quote, Comment: fb.Comment, Author: fb.Author, State: fb.State})
	}
	return export.Document(in, export.DefaultRegistry(), h.ExportLimits), nil
}
