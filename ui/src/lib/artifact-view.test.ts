import assert from "node:assert/strict";
import test from "node:test";

import { buildView, humanize, parseJSON, type SchemaNode } from "./artifact-view.ts";

const schema: SchemaNode = {
  type: "object",
  properties: {
    title: { type: "string", title: "Plan title" },
    risk: { enum: ["low", "high"], description: "How risky" },
    steps: { type: "array", items: { type: "object", properties: { id: { type: "string" }, done: { type: "boolean" } } } },
    owner: { $ref: "#/$defs/person" },
    tags: { type: "array", items: { type: "string" } },
  },
  $defs: { person: { type: "object", title: "Owner", properties: { name: { type: "string" }, contact: { type: "object", properties: { mail: { type: "string" } } } } } },
};

test("AC-M26-2: objects follow the schema's property order and labels; enums are badges", () => {
  const v = buildView({ tags: ["a"], risk: "high", title: "Do it", extra: 1 }, schema);
  assert.equal(v.kind, "object");
  if (v.kind !== "object") return;
  assert.deepEqual(v.fields.map((f) => f.label), ["Plan title", "Risk", "Tags", "Extra"]);
  assert.deepEqual(v.fields[1], { kind: "enum", label: "Risk", description: "How risky", value: "high" });
  assert.equal(v.fields[2]?.kind, "list");
  assert.deepEqual(v.fields[3], { kind: "value", label: "Extra", description: undefined, value: "1" });
});

test("AC-M26-2: arrays of flat objects become a table; nested objects become cards; refs resolve", () => {
  const v = buildView({ steps: [{ done: true, id: "u1" }], owner: { name: "Ann", contact: { mail: "a@x" } } }, schema);
  if (v.kind !== "object") throw new Error("object expected");
  const steps = v.fields[0]!;
  assert.equal(steps.kind, "table");
  if (steps.kind === "table") {
    assert.deepEqual(steps.columns.map((c) => c.key), ["id", "done"]);
    assert.deepEqual(steps.rows, [{ id: "u1", done: "true" }]);
  }
  const owner = v.fields[1]!;
  assert.equal(owner.kind, "object");
  assert.equal(owner.label, "Owner");
  if (owner.kind === "object") assert.equal(owner.fields[1]?.kind, "object");
  const cards = buildView([{ a: { b: 1 } }]);
  assert.equal(cards.kind, "cards");
});

test("AC-M26-2: without a schema the content still renders with humanized labels; empty values are explicit", () => {
  const v = buildView({ requiredChanges: [], unit_id: "u" });
  if (v.kind !== "object") throw new Error("object expected");
  assert.deepEqual(v.fields.map((f) => [f.kind, f.label]), [["empty", "Required changes"], ["text", "Unit id"]]);
  assert.equal(humanize("startLine"), "Start line");
  assert.equal(parseJSON("not json"), null);
});
