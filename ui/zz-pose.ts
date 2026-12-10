import * as THREE from "three";
import { frameAt, PLANET_RADIUS } from "./src/lib/login-timeline.ts";
const SUN = new THREE.Vector3(0.25, 0.2, -1).normalize();
function pose(distance: number, sunClearance: number, lift: number, sway: number) {
  const R = PLANET_RADIUS;
  const worldUp = new THREE.Vector3(0, 1, 0);
  const w0 = worldUp.clone().addScaledVector(SUN, -worldUp.dot(SUN)).normalize();
  const w = w0.clone().applyAxisAngle(SUN, sway);
  const alpha = Math.asin(R / distance);
  const delta = alpha + sunClearance;
  const d = SUN.clone().multiplyScalar(Math.cos(delta)).addScaledVector(w, -Math.sin(delta)).normalize();
  const position = d.clone().multiplyScalar(-distance);
  const side = new THREE.Vector3().crossVectors(d, w).normalize();
  const look = d.clone().applyAxisAngle(side, (alpha + 0.18) * lift).applyAxisAngle(w, 0.45 * lift).normalize();
  return { position, target: position.clone().add(look), up: w };
}
for (const t of [1, 4.5, 7, 9, 15]) {
  const f = frameAt(t);
  const p = pose(f.distance, f.sunClearance, f.lift, f.sway);
  const cam = new THREE.PerspectiveCamera(50, 1280 / 720, 0.1, 3000);
  cam.position.copy(p.position); cam.up.copy(p.up); cam.lookAt(p.target); cam.updateMatrixWorld();
  const s = SUN.clone().multiplyScalar(1200).project(cam);
  const c = new THREE.Vector3().project(cam);
  const px = (v: THREE.Vector3) => `(${Math.round((v.x + 1) * 640)},${Math.round((1 - v.y) * 360)}, z=${v.z.toFixed(3)})`;
  console.log(t, "sun", px(s), "planet centre", px(c), "dist", f.distance.toFixed(1));
}
