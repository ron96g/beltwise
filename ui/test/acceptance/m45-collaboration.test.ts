// Acceptance tests for the M45 console (ADR-0220 §2/§4, amended by ADR-0221): the signed-in user with logout and the
// owner header with claim/assign/transfer where permitted. Registry: acceptance/criteria.yaml (AC-M45-8).
import assert from "node:assert/strict";
import test from "node:test";
import { createElement as h } from "react";

import { ownerLabel } from "../../src/lib/collab.ts";
import { UserMenu } from "../../src/components/AppShell.tsx";
import { OwnerHeader } from "../../src/components/OwnerHeader.tsx";
import { renderInProvider } from "./support.ts";

const alice = { issuer: "https://idp", subject: "alice", email: "alice@example.com" };
const bob = { issuer: "https://idp", subject: "bob", email: "bob@example.com" };

// AC-M45-8: the header shows the signed-in user and a logout action.
test("AC-M45-8: the console shows the signed-in user with logout (and nothing in loopback mode)", () => {
  const html = renderInProvider(h(UserMenu, { user: { subject: "alice", email: "alice@example.com" } }));
  assert.match(html, /alice@example\.com/);
  assert.match(html, /action="\/api\/auth\/logout"/);
  assert.match(html, /Log out/);
  assert.doesNotMatch(renderInProvider(h(UserMenu, { user: undefined })), /data-user-menu/);
});

// AC-M45-8: the item header shows the owner and offers claim/assign/transfer only where permitted; collaboration
// disabled renders no owner controls. (The API exposes `canWrite`; ownership is read from the item's owner snapshot.)
test("AC-M45-8: the owner header shows the owner and claim/assign/transfer only where permitted", () => {
  // Unassigned + operator: Claim and Assign.
  const unassigned = renderInProvider(
    h(OwnerHeader, { itemName: "item-1", collaboration: true, canWrite: true }),
  );
  assert.match(unassigned, /Unassigned/);
  assert.match(unassigned, /Claim/);
  assert.match(unassigned, /Assign/);
  assert.doesNotMatch(unassigned, /Transfer/);
  // Owned + operator: Transfer with the owner's name and the audited history count.
  const owned = renderInProvider(
    h(OwnerHeader, {
      itemName: "item-1",
      owner: alice,
      history: [{ action: "claim", to: alice, actor: "alice@example.com" }, { action: "transfer", to: bob, actor: "alice@example.com" }],
      collaboration: true,
      canWrite: true,
    }),
  );
  assert.match(owned, /data-owner-name/);
  assert.match(owned, /alice@example\.com/);
  assert.match(owned, /Transfer/);
  assert.match(owned, /2 changes/);
  // A viewer (cannot write) sees the owner but no controls.
  const viewer = renderInProvider(h(OwnerHeader, { itemName: "item-1", owner: alice, collaboration: true, canWrite: false }));
  assert.match(viewer, /alice@example\.com/);
  assert.doesNotMatch(viewer, /Transfer/);
  assert.doesNotMatch(viewer, /Claim/);
  // Loopback unauthenticated mode: collaboration disabled, nothing rendered.
  assert.doesNotMatch(renderInProvider(h(OwnerHeader, { itemName: "item-1", owner: alice, collaboration: false, canWrite: true })), /data-owner-header/);
});

// AC-M45-8: the owner label is explicit about an absent owner.
test("AC-M45-8: ownerLabel names an owner snapshot or Unassigned", () => {
  assert.equal(ownerLabel(undefined), "Unassigned");
  assert.equal(ownerLabel(alice), "alice@example.com");
  assert.equal(ownerLabel({ issuer: "https://idp", subject: "bob" }), "bob");
});
