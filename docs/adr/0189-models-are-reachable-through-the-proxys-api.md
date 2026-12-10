# ADR-0189: Models are reachable through the proxy's API

- **Status:** Proposed (§1–§3 implemented as item MM2; §4 implemented as item MM3)
- **Date:** 2026-12-03
- **Amends:** ADR-0181 §2/§5 (the candidate pool), ADR-0188 §6 (the starting configuration)
- **Builds on:** rules 4, 14, 17, 22; ADR-0120 (the HTTP upstream), ADR-0116 §2 (provider resolution)

## Context

MM1 put `gpt-6.2-sol` into the Copilot candidate pool as the second family. The model proxy speaks only
`/chat/completions` (`proxy.HTTPUpstream` posts to `<baseUrl>/chat/completions`). Copilot serves the current GPT
models (5.x, 6.x), Grok and `mai-code-1.1-flash` **only** through `/responses`. Every branch the selector assigned to
that family failed at its first model call with `400 unsupported_api_for_model`. Fan-out branches are best effort
(ADR-0170), so a `pr-review` ran with half its specialists and nothing said so before the run.

Copilot states which APIs a model supports: `GET <baseUrl>/models` lists each model with `supported_endpoints`
(for example `["/chat/completions", "/v1/messages"]` or `["/responses"]`). Other providers do not, or do it
differently. The acceptance tests use a fake upstream, so nothing exercised a real model's API.

The immediate mitigation (commit `fe74062`) replaced `gpt-6.2-sol` with `gemini-4-neon`. This ADR makes the factory
refuse such a candidate by itself, and records how GPT becomes usable later.

## Decision

### 1. A model catalog port, registered per provider type

A new narrow port `modelcatalog.Catalog` answers, for one provider, which APIs each model supports:

```go
type Catalog interface {
    APIs(ctx context.Context, p modelprovider.Provider) (map[string][]API, error) // model → supported APIs
}
type API string // "chat-completions", "responses", "messages"
```

Implementations are registered by provider type and selected by a `catalog` hint (rule 4, no switch in core). The
first one, `github-copilot`, reads `GET <baseUrl>/models` with the provider's secret (resolved at the point of use,
never stored or logged, rule 16) and maps `supported_endpoints` to `API`s. A provider with no registered catalog is
**unknown**: its candidates are kept, as today.

`ModelProvider.spec` gains an optional typed `catalog: <name>` (e.g. `github-copilot`) that selects the
implementation; absent means no catalog. Rule 17 holds: models are still named only on the `ModelProvider`.

### 2. The pool keeps only candidates the proxy can call

`modelselect.Pool` asks the catalog when it builds the pool and drops a candidate whose model does not list an API
the proxy serves (today `chat-completions`). A model the catalog does not list at all is dropped too, since the
provider says it does not offer it. Each drop raises a `ModelUnreachable` Warning event naming the provider, the model
and its supported APIs, on the `AgentRun` whose model is being chosen, so a misconfigured `ModelProvider` is visible at the first run that would have used it.

- The catalog answer is cached per provider (default 10 minutes), so the pool does not call the provider per run.
- A catalog **error** (network, 5xx, auth) keeps the candidates and raises a Warning: failing open here keeps the
  factory running on the previous behaviour, and the proxy still reports a real failure at the model call.
- When dropping leaves a tier with one family, the selector's existing fallback applies: `diversity: unmet` with the
  reason, never a block (ADR-0181 §2).

### 3. Recorded and visible

The dropped candidates and the reason are part of the pool's result. The selector records `reason` on
`status.model` when diversity is unmet because a family was unreachable. `validate.py` cannot reach the provider and
does not check this; the cluster check is the Warning.

### 4. Long term: the proxy speaks the Responses API (MM3)

To use the GPT models (and Grok) as a family, the proxy routes per model to the API the provider serves:

- The run still speaks OpenAI chat completions to the proxy (the data plane and OpenCode stay unchanged).
- The upstream API becomes a **registry** keyed by `API` (`chat-completions` = today's `HTTPUpstream`, `responses` =
  new). The candidate's API comes from the catalog (§1), or from an optional typed `api` on the candidate for a
  provider without a catalog.
- The `responses` upstream translates the chat request into a Responses request (messages → input items, tools,
  tool choice, `max_tokens` → `max_output_tokens`) and the Responses stream back into chat-completion SSE chunks
  (text deltas, tool-call deltas with ids and arguments, finish reasons, usage). The observed transcript records the
  upstream API.
- §2's filter then keeps a candidate whose API has a registered upstream.
- Proven with contract tests against a recorded Responses stream (text, a parallel tool call, an error), a fake
  Copilot `/models`, and one acceptance test where a `pr-review` spread puts a branch on a `responses` model.

This is a separate item because the streaming translation (tool calls in both directions) is the expensive and
risky part. It needs no change to the run job, the data plane or the boundary contract.

## Implementation notes (MM2, 2026-12-03)

Verified against Copilot with the factory's token and the proxy's exact request (no `Copilot-Integration-Id`):
the listing alone is not sufficient, and what is offered depends on the caller's identity.

- **Same identity.** The catalog and the proxy set the provider identity through one helper (`upstreamauth.Apply`:
  the key as Bearer, no integration id). Asked under another identity, Copilot lists models (Gemini) it then refuses
  to the proxy.
- **`supported_endpoints: null`** (legacy `gpt-4.1`, `gpt-4o`) counts as chat-completions only; those calls work.
  `/responses` and `ws:/responses` map to `responses`, `/v1/messages` to `messages`.
- **Probe (amends §1/§2).** A catalog may also register a `modelcatalog.Prober`; `github-copilot` does: each listed
  candidate that passes §2's filter gets a one-token, non-streaming chat completion. A 4xx (other than 401/429) is
  `Unreachable` and drops the candidate with the answer's first line (bounded, key redacted) in the
  `ModelUnreachable` Warning — this catches `mai-code-2`, listed with `/chat/completions` but refused. Only a refusal
  of the model counts: 403/404, or a 400 whose code is `model_not_supported`, `model_not_available_for_integrator`
  or `unsupported_api_for_model`, or the plain text "no model endpoints available". Any other answer (a 400 for an
  unsupported parameter such as `max_tokens`, 401, 429, 5xx, network) keeps the candidate (fail open) with a
  `ModelCatalogUnavailable` Warning. Listings, successes and refusals are cached 10 min per provider (+ model);
  failures 1 min, so an outage does not cost a timeout per reconcile; one call is in flight per key
  (`singleflight`).
- **Unregistered catalog.** A `spec.catalog` naming no registered catalog is a catalog error (Warning, candidates
  kept); `validate.py` refuses an unknown name at authoring time.
- **Where the Warnings go.** On the `AgentRun` being selected for, when its model is chosen (once per run); the event
  recorder aggregates repeats. A drop does not claim its family, so another provider may still offer it.
- **Pool result.** `modelselect.Pool.Candidates` returns `PoolResult {Candidates, Dropped, CatalogErrors}`; when the
  selector reports `unmet` and candidates were dropped, `status.model.reason` names them ("unreachable through the
  proxy: provider/model (family)").
- **Configuration.** Copilot offers the factory's identity only Claude as a usable family on chat completions, so until
  MM3 the `github-copilot` provider is Claude only (ADR-0188 §6 amended) and reviews run `diversity: unmet`.
- **MM3 compatibility.** The catalog's per-model `[]API` answer is what MM3's upstream registry keys on; MM3 only
  widens `ProviderPool.Serves` (today `chat-completions`) to the APIs that have a registered upstream.

## Implementation notes (MM3, 2026-12-03)

Verified against Copilot with the factory's token and identity: `gpt-6.2-sol`, `gpt-6-luna` and `grok-4.7` answer
through the translating upstream — text, two parallel tool calls, a follow-up turn with `function_call_output`, and a
non-streaming call. The contract fixtures (`controlplane/internal/proxy/testdata/responses/`) are real recorded
answers with the item ids redacted.

- **Registry.** `proxy.Upstreams` (keyed by API, the `Upstream` port unchanged) is the proxy's upstream in `cmd/`:
  `chat-completions` → `HTTPUpstream`, `responses` → `ResponsesUpstream`; both share one `post` helper (identity via
  `upstreamauth`, `ProviderError`). An API with no upstream is an error, never a fallback. The preference order is
  an explicit slice in `cmd/` (`ProviderPool.Serves`: chat completions, then responses).
- **The API is chosen once.** The pool sets `Candidate.API` to the first served API the catalog lists for the model
  (chat completions preferred when both); the AgentRun controller records it as `status.model.api`; the proxy routes
  by it and the observed record carries `api`. Without a catalog the API is empty (= chat completions). The
  optional typed `api` on a candidate (§4) is **not built** (rule 13): no provider without a catalog needs it yet.
- **Probe.** `Prober.Probe` takes the API: the Copilot probe calls the API's path (one path map shared with the
  endpoint mapping) with its smallest payload — a Responses call at `max_output_tokens: 16`, the API's minimum; the
  refusal classification is unchanged and cached per API.
- **Request translation.** Leading system/developer messages → `instructions` (verified: Copilot honours it); user
  and later system messages → input messages (text + image parts); assistant text and `tool_calls` →
  `function_call`; tool → `function_call_output`; function tools, `tool_choice`, `parallel_tool_calls`, the capped
  output tokens → `max_output_tokens`, `reasoning_effort` → `reasoning`.
- **Dropped and adjusted parameters are recorded (rule 14).** A `Translator` port (implemented by the responses
  upstream, reached through the registry) reports them before the call; the proxy adds `dropped` (e.g.
  `temperature`, `top_p`, `stop` — Copilot's GPT models answer 400 "Unsupported parameter: 'temperature'") and
  `adjusted` (`max_output_tokens` raised to 16) to the observed record.
- **`response_format` is refused.** A non-text `response_format` answers an OpenAI-shaped 400
  (`invalid_request_error`, `param: response_format`) and never reaches the provider, until it is translated to
  `text.format`; `{type: text}` is dropped (recorded).
- **Stream translation.** `response.created` → role chunk; `output_text.delta` → content; a `function_call` item
  (`output_item.added`) → a tool call at the next index (keyed by `output_index`), then argument deltas, or the
  finished item's arguments when no delta came; `completed`/`incomplete` → finish (`tool_calls`, `length` for
  max_output_tokens, `content_filter`, else `stop`; any incomplete reason is carried as `incomplete_reason` on the
  final chunk), a usage chunk when `stream_options.include_usage`, `[DONE]`; `response.failed`/`error`, a broken
  stream or one ending without a final event → an error chunk and `[DONE]`; everything else is ignored. A pre-stream
  non-2xx stays a `ProviderError`, so the run sees the same OpenAI-shaped error with the provider's status.
- **Fixtures** keep only the fields the translator reads, with placeholder ids (`resp_1`, `item_<n>`, `call_<n>`)
  consistent within each file; no account, billing or safety identifiers.

## Consequences

- A model the proxy cannot call is never selected; the failure moves from a silently missing specialist to a
  Warning on the run when its model is chosen.
- Copilot's catalog is vendor-specific, so it is one registered implementation; other providers keep today's
  behaviour until they get one.
- Until MM3, the only usable Copilot family for the factory's identity is Claude (Gemini is not offered to it,
  `mai-code-2` is refused), so reviews run `diversity: unmet`.
- With MM3, GPT and Grok become families, and a review team can span three or four families.
