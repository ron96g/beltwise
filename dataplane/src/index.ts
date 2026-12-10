/**
 * Composition root (AGENTS.md rule 3): the one place that knows concrete data-plane implementations.
 *
 * The OpenCode host (`runner/opencode/host.ts`) is wired with the real `@opencode/sdk` adapter
 * (`runner/opencode/sdk.ts`); tests wire it with the fake runtime (`testing/fake-opencode.ts`). The sandbox integration
 * (bwrap, ADR-0079/0080) is a later slice.
 */
export * from "./session/port.ts";
export * from "./runner/port.ts";
export * from "./runner/opencode/materialize.ts";
export * from "./runner/opencode/runtime.ts";
export * from "./runner/opencode/host.ts";
export { createOpenCodeRuntime } from "./runner/opencode/sdk.ts";
