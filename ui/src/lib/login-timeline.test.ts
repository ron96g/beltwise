import assert from "node:assert/strict";
import test from "node:test";

import { CAMERA_FAR, CAMERA_NEAR, frameAt, introSeconds, phaseAt, TIMELINES, type Motion } from "./login-timeline.ts";

const MOTIONS: Motion[] = ["full", "gentle"];

test("the intro runs stars → sunrise → zoom → login, in that order, in both motions", () => {
  for (const motion of MOTIONS) {
    const seen: string[] = [];
    for (let t = 0; t <= introSeconds(motion) + 1; t += 0.05) {
      const p = phaseAt(t, motion);
      if (seen.at(-1) !== p) seen.push(p);
    }
    assert.deepEqual(seen, ["stars", "sunrise", "zoom", "login"], motion);
  }
});

test("the sun rises over the limb before the camera descends, and the camera has arrived when the login pops up", () => {
  const tl = TIMELINES.full;
  const start = frameAt(0);
  const risen = frameAt(tl.zoom);
  const end = frameAt(tl.login);
  assert.equal(start.distance, CAMERA_FAR);
  assert.equal(risen.distance, CAMERA_FAR, "no descent during the sunrise");
  assert.ok(start.sunClearance < 0, "the planet hides the sun at first");
  assert.ok(risen.sunClearance > 0, "the sun has cleared the limb");
  assert.ok(Math.abs(end.distance - CAMERA_NEAR) < 0.01, "the camera has descended");
  assert.equal(end.lift, 1);
  let peak = 0;
  for (let t = tl.sunrise; t < tl.login; t += 0.02) peak = Math.max(peak, frameAt(t).glare);
  assert.ok(peak > 0.5, "the sun flares as it clears the limb");
});

// AC-M42-3: reduced motion plays a gentle intro: no bright flash, and a slower zoom.
test("AC-M42-3: the gentle motion has no bright glare and a slower zoom", () => {
  let peak = 0;
  for (let t = 0; t < introSeconds("gentle"); t += 0.02) peak = Math.max(peak, frameAt(t, "gentle").glare);
  assert.ok(peak > 0 && peak <= 0.15, `gentle glare peak ${peak}`);
  const zoom = (m: Motion) => TIMELINES[m].login - TIMELINES[m].zoom;
  assert.ok(zoom("gentle") > zoom("full"));
});

// AC-M42-5: the intro is long enough to watch, and the background keeps moving subtly after the login appears.
test("AC-M42-5: the full intro lasts at least 8 s and the ambient motion is subtle and keeps moving", () => {
  assert.ok(introSeconds("full") >= 8);
  const login = introSeconds("full");
  const a = frameAt(login + 10);
  const b = frameAt(login + 20);
  assert.equal(a.ambient, 1);
  assert.notEqual(a.sway, b.sway, "the camera keeps swaying");
  assert.notEqual(a.spin, b.spin, "the planet keeps spinning");
  for (let t = login; t < login + 300; t += 0.5) {
    const f = frameAt(t);
    assert.ok(Math.abs(f.distance - CAMERA_NEAR) < 0.01, `camera stays in low orbit at ${t}`);
    assert.ok(Math.abs(f.sway) <= 0.12 + 1e-9);
    assert.ok(f.glare < 0.05, `no glare burst after the intro at ${t}`);
  }
});
