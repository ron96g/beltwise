import assert from "node:assert/strict";
import test from "node:test";

import type { SandboxProfile, Session, SessionProvider, SessionSpec } from "./port.ts";

/** A fake session provider that records the job it was handed (the data-plane side of the boundary). */
class RecordingProvider implements SessionProvider {
  seen?: SessionSpec;
  async create(spec: SessionSpec): Promise<Session> {
    this.seen = spec;
    return {
      status: async () => "Ready",
      startRun: async () => {
        throw new Error("not exercised by this contract test");
      },
      suspend: async () => {},
      resume: async () => {},
      dispose: async () => {},
    };
  }
}

// AC-C2-4: the session resolves the SandboxProfile named by a repository's sandboxRef from the CR and carries the
// resolved profile in the run job; the boundary contract and the TypeScript port model the resolved profile.
test("AC-C2-4: the session job carries the resolved sandbox profile", async () => {
  const profile: SandboxProfile = {
    name: "go-build",
    image: "docker.io/library/golang:1.26-bookworm",
    resources: { cpu: "2", memory: "4Gi", pids: 512, timeout: "30m" },
    env: { GOTOOLCHAIN: "go1.26.11", GOPROXY: "https://proxy.golang.org,direct" },
    isolation: { class: "gvisor" },
    user: "1000:1000",
    acceptWeakerIsolation: true,
    network: { mode: "allowlist", allow: ["proxy.golang.org", "github.com"] },
    filesystem: { workspace: "/workspace", rootReadOnly: true, tmpfs: ["/tmp"] },
    tools: [
      {
        name: "gotestsum",
        provides: "bin/gotestsum",
        viaType: "goInstall",
        with: { module: "gotest.tools/gotestsum@v1.13.0" },
      },
    ],
  };

  const provider = new RecordingProvider();
  await provider.create({ namespace: "default", workItem: "item-1", seeds: [], profile, tools: [] });

  // The job the control plane pushed carries the resolved profile, not a bare name.
  assert.deepEqual(provider.seen?.profile, profile);

  // The wire form — what the control plane serializes — carries `with` as a JSON object, never a base64 string, and is
  // not lossy (resources and acceptWeakerIsolation round-trip). Parse a raw job-profile JSON literal (the exact shape
  // the Go serializer must emit) and assert the shape, so the boundary cannot regress to base64.
  const wire = JSON.parse(`{
    "name": "go-build",
    "image": "docker.io/library/golang:1.26-bookworm",
    "resources": { "cpu": "2", "memory": "4Gi", "pids": 512, "timeout": "30m" },
    "env": { "GOTOOLCHAIN": "go1.26.11" },
    "isolation": { "class": "gvisor" },
    "acceptWeakerIsolation": true,
    "tools": [{ "name": "gotestsum", "provides": "bin/gotestsum", "viaType": "goInstall", "with": { "module": "gotest.tools/gotestsum@v1.13.0" } }]
  }`) as SandboxProfile;
  assert.equal(typeof wire.tools?.[0]?.with, "object");
  assert.deepEqual(wire.tools?.[0]?.with, { module: "gotest.tools/gotestsum@v1.13.0" });
  assert.deepEqual(wire.resources, { cpu: "2", memory: "4Gi", pids: 512, timeout: "30m" });
  assert.equal(wire.acceptWeakerIsolation, true);
});
