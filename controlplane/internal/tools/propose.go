package tools

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/discussion"
	"github.com/ron96g/beltwise/controlplane/internal/findings"
	"github.com/ron96g/beltwise/controlplane/internal/mcp"
)

// ProposeReviewFindingTool is the tool's MCP name; the console reads accepted proposals from its observed answers.
const ProposeReviewFindingTool = "propose_review_finding"

// ProposeReviewFindingDescriptor is the MCP descriptor of `propose_review_finding` (ADR-0191 §4).
func ProposeReviewFindingDescriptor() mcp.Tool {
	return mcp.Tool{
		Name: ProposeReviewFindingTool,
		Description: "Propose a finding for the item's review report. Only in a discussion. The human sees it as a card " +
			"and decides whether it is added; nothing is posted by this call. path is repository-relative without a line " +
			"suffix; the line goes in line (startLine for the first line of a range). A problem is returned so you can repair and call again.",
		InputSchema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"path": {"type": "string", "description": "Repository-relative file path, e.g. internal/x/y.go (omit for a general finding)."},
				"line": {"type": "integer", "minimum": 1, "description": "The line (head version unless side is old)."},
				"startLine": {"type": "integer", "minimum": 1, "description": "First line of a multi-line range; needs line."},
				"side": {"type": "string", "enum": ["new", "old"]},
				"severity": {"type": "string", "enum": ["blocking", "non-blocking"]},
				"message": {"type": "string", "description": "What is wrong and why (5 to 2000 characters)."},
				"suggestion": {"type": "string", "description": "Replacement code for exactly the commented lines (needs line)."}
			},
			"required": ["severity", "message"]
		}`),
	}
}

// FindingProposer validates a proposed finding against the item's live review report type. It records no resource:
// the accepted answer, observed by the surface, is the proposal (ADR-0191 §4).
type FindingProposer struct {
	Client   client.Reader
	Registry findings.Registry
}

// Tool returns the `propose_review_finding` tool.
func (p *FindingProposer) Tool() Tool {
	return func(ctx context.Context, caller string, args json.RawMessage) (any, error) {
		// The caller is the verified token's subject; a discussion's names its namespace and name (rule 9).
		key, ok := discussion.ParseSubject(caller)
		if !ok {
			return map[string]any{"accepted": false, "reason": "propose_review_finding is only available in a discussion"}, nil
		}
		var d factoryv1.Discussion
		if err := p.Client.Get(ctx, client.ObjectKey{Namespace: key.Namespace, Name: key.Name}, &d); err != nil {
			if apierrors.IsNotFound(err) {
				return map[string]any{"accepted": false, "reason": "propose_review_finding is only available in a discussion"}, nil
			}
			return nil, err
		}
		var f findings.Finding
		if err := json.Unmarshal(args, &f); err != nil {
			return nil, fmt.Errorf("invalid arguments: %w", err)
		}
		report, app, err := p.Registry.LiveReport(ctx, p.Client, d.Namespace, d.Spec.WorkItemRef.Name)
		if errors.Is(err, findings.ErrNoReport) {
			return map[string]any{"accepted": false, "reason": err.Error()}, nil
		}
		if err != nil {
			return nil, err
		}
		if v := app.Check(f); len(v) > 0 {
			return map[string]any{"accepted": false, "violations": v,
				"repair": "fix the named fields and call propose_review_finding again"}, nil
		}
		if decided, err := findings.Decided(ctx, p.Client, report); err != nil {
			return nil, err
		} else if decided {
			return map[string]any{"accepted": false, "reason": findings.ErrDecided.Error()}, nil
		}
		b := make([]byte, 4)
		_, _ = rand.Read(b)
		return map[string]any{
			"accepted": true,
			"proposal": map[string]any{
				"id": "p-" + hex.EncodeToString(b), "artifactType": report.Spec.ArtifactTypeRef.Name, "artifact": report.Name, "finding": f,
			},
			"note": "The human sees the proposal as a card and decides; do not repeat it in your answer.",
		}, nil
	}
}
