package ui

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"time"

	"github.com/ron96g/beltwise/controlplane/internal/tokens"
)

// The chat surface (ADR-0107 §2/§5). The in-site assistant runs its loop in a Next route and reaches the model only
// through the factory's model proxy, with a scoped token this endpoint issues for a chat session. The chat surface can
// create a session and (later) an ask; it can never approve, decide, answer a gate or publish (AGENTS.md rule 8).

// chatTokenTTL is how long a chat session's scoped token lives.
const chatTokenTTL = 30 * time.Minute

// ChatSession is what a chat session needs to reach the model: a scoped token, the model to request and the proxy's
// base URL. It never carries a provider key (rule 17).
type ChatSession struct {
	Token        string `json:"token"`
	Model        string `json:"model"`
	ProxyBaseURL string `json:"proxyBaseUrl"`
	// Agent, Prompt and Tier are the assistant's persona, resolved from the `Agent/rivet` definition CR (ADR-0142 §1):
	// the chat route uses Prompt as the system prompt. Empty Agent means the CR is not applied (the route falls back).
	Agent  string `json:"agent,omitempty"`
	Prompt string `json:"prompt,omitempty"`
	Tier   string `json:"tier,omitempty"`
}

// AssistantAgent is the Agent definition the in-site assistant runs as (ADR-0142 §1).
const AssistantAgent = "rivet"

// defaultChatTier is the assistant's tier when its Agent declares none (ADR-0142: `fast`, snappy browsing).
const defaultChatTier = "fast"

// chatSessionRequest is the (optional) body of a chat-session request.
type chatSessionRequest struct {
	Name string `json:"name"`
}

// assistant resolves the assistant's persona and tier from `Agent/rivet` (ADR-0142 §1). The model a chat session
// requests is a tier, never a vendor or model name; the proxy resolves it through the ModelProviders (rule 17).
func (h *Handler) assistant(r *http.Request) (name, prompt, tier string) {
	tier = defaultChatTier
	if h.Agents == nil {
		return "", "", tier
	}
	a, err := h.Agents.Resolve(r.Context(), AssistantAgent)
	if err != nil {
		return "", "", tier
	}
	if a.ModelTier != "" {
		tier = a.ModelTier
	}
	return a.Name, a.Prompt, tier
}

// proxyBaseURL is where the proxy is reachable from the chat route.
func (h *Handler) proxyBaseURL() string {
	if h.ProxyBaseURL != "" {
		return h.ProxyBaseURL
	}
	return "http://127.0.0.1:8082"
}

// createChatSession issues a scoped token for a chat session and returns the model and proxy URL. The token is scoped
// to the chat name and a model allowlist, so the proxy's budgets and observed record stay authoritative (rule 14).
func (h *Handler) createChatSession(w http.ResponseWriter, r *http.Request) {
	var req chatSessionRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&req); err != nil && err != io.EOF {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if h.Tokens == nil {
		http.Error(w, "chat is not configured", http.StatusServiceUnavailable)
		return
	}
	name := req.Name
	if name == "" {
		name = chatName()
	}
	if len(name) > 64 {
		name = name[:64]
	}
	// Ensure reuses the session's existing token across turns (a chat issues many requests), so tokens do not
	// accumulate; the token is still bound to the session name and TTL-bounded (rule 14).
	agentName, prompt, tier := h.assistant(r)
	model := "tier:" + tier
	token, err := h.Tokens.Ensure(name, tokens.Grant{Models: []string{model}, TTL: chatTokenTTL, Audience: tokens.AudienceChat})
	if err != nil {
		internalError(w, r, err)
		return
	}
	writeJSON(w, ChatSession{Token: token, Model: model, ProxyBaseURL: h.proxyBaseURL(), Agent: agentName, Prompt: prompt, Tier: tier})
}

// chatName is a random name a chat session's token is bound to (so the observed record attributes the calls to a
// chat, not to a run).
func chatName() string {
	raw := make([]byte, 8)
	if _, err := rand.Read(raw); err != nil {
		return "chat"
	}
	return "chat-" + hex.EncodeToString(raw)
}
