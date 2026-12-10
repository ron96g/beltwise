// The login page's scene (ADR-0192 §2): an orbital sunrise over an Earth-like planet, aiming for a photographic look
// (NASA/ESA orbital imagery: natural colours, restrained glow). The planet uses NASA-derived textures (day, city lights,
// clouds, ocean mask) lit by a single sun; a thin atmosphere is ray-marched analytically (path length × density, blue
// on the day side, warm at the terminator, bright when backlit). A seeded star field sits behind. The scene renders what
// `frameAt` says; it owns no timing decisions of its own.

import * as THREE from "three";
import { EffectComposer } from "three/addons/postprocessing/EffectComposer.js";
import { OutputPass } from "three/addons/postprocessing/OutputPass.js";
import { RenderPass } from "three/addons/postprocessing/RenderPass.js";
import { UnrealBloomPass } from "three/addons/postprocessing/UnrealBloomPass.js";

import { frameAt, PLANET_RADIUS, type LoginPhase, type Motion, introSeconds } from "../../lib/login-timeline";

export interface SceneHandle {
  /** Jumps to the end of the intro (the login shows). */
  skip(): void;
  dispose(): void;
}

export interface SceneOptions {
  /** `gentle` under reduced motion: no glare burst, a softer descent, a calmer background. */
  motion: Motion;
  onPhase: (phase: LoginPhase) => void;
}

const TEXTURES = {
  day: "/login/earth/earth_atmos_2048.jpg",
  night: "/login/earth/earth_lights_2048.png",
  clouds: "/login/earth/earth_clouds_1024.png",
  ocean: "/login/earth/earth_specular_2048.jpg",
};

/** supportsWebGL probes a throwaway canvas, so a missing WebGL never reaches three.js (which logs an error). */
export function supportsWebGL(): boolean {
  try {
    const probe = document.createElement("canvas");
    return !!(probe.getContext("webgl2") ?? probe.getContext("webgl"));
  } catch {
    return false;
  }
}

// A seeded PRNG so the sky is the same on every visit.
function mulberry32(seed: number) {
  let a = seed >>> 0;
  return () => {
    a = (a + 0x6d2b79f5) >>> 0;
    let t = a;
    t = Math.imul(t ^ (t >>> 15), t | 1);
    t ^= t + Math.imul(t ^ (t >>> 7), t | 61);
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
}

// Stellar classes by apparent-sky frequency, with their blackbody tint.
const STELLAR_CLASSES: { weight: number; color: string }[] = [
  { weight: 0.16, color: "#aabfff" },
  { weight: 0.2, color: "#cad7ff" },
  { weight: 0.22, color: "#f8f7ff" },
  { weight: 0.2, color: "#fff4ea" },
  { weight: 0.14, color: "#ffd2a1" },
  { weight: 0.08, color: "#ffb56c" },
];

function stellarColor(rand: () => number): THREE.Color {
  let r = rand();
  for (const c of STELLAR_CLASSES) {
    if ((r -= c.weight) <= 0) return new THREE.Color(c.color);
  }
  return new THREE.Color("#f8f7ff");
}

function gaussian(rand: () => number) {
  const u = Math.max(rand(), 1e-9);
  return Math.sqrt(-2 * Math.log(u)) * Math.cos(2 * Math.PI * rand());
}

const STAR_VERTEX = /* glsl */ `
attribute float size;
attribute float twinkle;
attribute vec3 tint;
uniform float uTime;
uniform float uPixelRatio;
uniform float uOpacity;
varying vec3 vColor;
varying float vAlpha;
void main() {
  gl_Position = projectionMatrix * modelViewMatrix * vec4(position, 1.0);
  float tw = 0.85 + 0.15 * sin(uTime * (0.6 + twinkle * 1.8) + twinkle * 61.0);
  gl_PointSize = max(size * uPixelRatio, 1.0);
  vColor = tint;
  vAlpha = uOpacity * tw;
}
`;

const STAR_FRAGMENT = /* glsl */ `
varying vec3 vColor;
varying float vAlpha;
void main() {
  vec2 p = gl_PointCoord - 0.5;
  float r = length(p) * 2.0;
  float a = exp(-r * r * 16.0) * vAlpha;
  if (a < 0.004) discard;
  gl_FragColor = vec4(vColor * a, a);
}
`;

// The planet: day albedo lit by the sun, city lights on the night side, clouds, an ocean glint, and the atmosphere's
// in-scattering over the surface near the limb.
const PLANET_VERTEX = /* glsl */ `
varying vec2 vUv;
varying vec3 vNormalW;
varying vec3 vPosW;
void main() {
  vUv = uv;
  vNormalW = normalize(mat3(modelMatrix) * normal);
  vec4 w = modelMatrix * vec4(position, 1.0);
  vPosW = w.xyz;
  gl_Position = projectionMatrix * viewMatrix * w;
}
`;

const PLANET_FRAGMENT = /* glsl */ `
uniform sampler2D uDay;
uniform sampler2D uNight;
uniform sampler2D uClouds;
uniform sampler2D uOcean;
uniform vec3 uSun;
uniform float uCloudShift;
varying vec2 vUv;
varying vec3 vNormalW;
varying vec3 vPosW;
void main() {
  vec3 N = normalize(vNormalW);
  vec3 V = normalize(cameraPosition - vPosW);
  float ndl = dot(N, uSun);
  float day = smoothstep(-0.12, 0.18, ndl);
  float lambert = max(ndl, 0.0);

  vec3 albedo = texture2D(uDay, vUv).rgb;
  float clouds = texture2D(uClouds, vUv + vec2(uCloudShift, 0.0)).r;
  clouds = smoothstep(0.08, 0.9, clouds);
  float ocean = texture2D(uOcean, vUv).r;
  vec3 lights = texture2D(uNight, vUv).rgb;

  // The terminator reddens: sunlight reaching it has crossed more air.
  vec3 sunlight = mix(vec3(1.0, 0.55, 0.3), vec3(1.0, 0.97, 0.92), smoothstep(0.0, 0.35, ndl)) * 2.2;
  vec3 surface = albedo * lambert * sunlight;
  vec3 H = normalize(uSun + V);
  surface += vec3(1.0, 0.92, 0.8) * pow(max(dot(N, H), 0.0), 90.0) * ocean * 1.6 * day;
  vec3 cloudCol = vec3(0.95) * lambert * sunlight;
  vec3 col = mix(surface, cloudCol, clouds);
  col += lights * vec3(1.0, 0.78, 0.5) * (1.0 - day) * (1.0 - 0.85 * clouds) * 1.4;

  // Atmospheric haze toward the limb, blue on the lit side.
  float fres = pow(1.0 - max(dot(N, V), 0.0), 2.5);
  col += vec3(0.25, 0.5, 1.0) * fres * smoothstep(-0.15, 0.4, ndl) * 0.9;
  gl_FragColor = vec4(col, 1.0);
}
`;

// The atmosphere shell: the length of the view ray through a thin, exponentially dense layer, lit by the sun (blue by
// day, warm at the terminator) and strongly forward-scattering when the sun is behind the planet.
const ATMOSPHERE_VERTEX = /* glsl */ `
varying vec3 vPosW;
void main() {
  vec4 w = modelMatrix * vec4(position, 1.0);
  vPosW = w.xyz;
  gl_Position = projectionMatrix * viewMatrix * w;
}
`;

const ATMOSPHERE_FRAGMENT = /* glsl */ `
uniform vec3 uSun;
uniform float uR;
uniform float uRa;
uniform float uH;
varying vec3 vPosW;
void main() {
  vec3 ray = normalize(vPosW - cameraPosition);
  float tc = dot(-cameraPosition, ray);
  vec3 closest = cameraPosition + ray * tc;
  float h = length(closest);
  if (h > uRa) discard;
  float outer = sqrt(max(uRa * uRa - h * h, 0.0));
  float path;
  vec3 hit;
  if (h < uR) {
    path = outer - sqrt(max(uR * uR - h * h, 0.0));
    hit = normalize(cameraPosition + ray * (tc - outer));
  } else {
    path = 2.0 * outer;
    hit = normalize(closest);
  }
  float density = exp(-(max(h, uR) - uR) / uH);
  float optical = path / (2.0 * sqrt(uRa * uRa - uR * uR));
  float mu = dot(hit, uSun);
  float lit = smoothstep(-0.25, 0.3, mu);
  float forward = pow(max(dot(ray, uSun), 0.0), 10.0) * 5.0 * smoothstep(-0.45, 0.05, mu);
  vec3 blue = vec3(0.28, 0.52, 1.0);
  vec3 warm = vec3(1.0, 0.48, 0.22);
  vec3 col = mix(warm, blue, smoothstep(-0.05, 0.35, mu)) * (lit * 1.3 + forward);
  float a = density * optical;
  gl_FragColor = vec4(col * a, a);
}
`;

const SUN_FRAGMENT = /* glsl */ `
uniform float uIntensity;
varying vec2 vUv;
void main() {
  vec2 p = vUv - 0.5;
  float r = length(p) * 2.0;
  float disc = smoothstep(0.075, 0.06, r);
  float glow = exp(-r * 14.0) * 0.9 + exp(-r * 4.5) * 0.12;
  vec3 col = vec3(1.0, 0.98, 0.95) * (disc * 6.0 + glow) * uIntensity;
  gl_FragColor = vec4(col * smoothstep(1.0, 0.7, r), 1.0);
}
`;

const BILLBOARD_VERTEX = /* glsl */ `
varying vec2 vUv;
void main() {
  vUv = uv;
  gl_Position = projectionMatrix * modelViewMatrix * vec4(position, 1.0);
}
`;

const additive = {
  transparent: true,
  depthWrite: false,
  blending: THREE.AdditiveBlending,
} as const;

function makeStars(count: number, rand: () => number, place: (rand: () => number) => THREE.Vector3, sizes: [number, number], gain: number) {
  const positions = new Float32Array(count * 3);
  const tints = new Float32Array(count * 3);
  const size = new Float32Array(count);
  const twinkles = new Float32Array(count);
  for (let i = 0; i < count; i++) {
    const p = place(rand);
    positions.set([p.x, p.y, p.z], i * 3);
    const mag = Math.pow(rand(), 8);
    const c = stellarColor(rand).multiplyScalar((0.35 + 0.65 * Math.pow(rand(), 0.8) + mag * 1.6) * gain);
    tints.set([c.r, c.g, c.b], i * 3);
    size[i] = sizes[0] + (sizes[1] - sizes[0]) * mag;
    twinkles[i] = rand();
  }
  const geometry = new THREE.BufferGeometry();
  geometry.setAttribute("position", new THREE.BufferAttribute(positions, 3));
  geometry.setAttribute("tint", new THREE.BufferAttribute(tints, 3));
  geometry.setAttribute("size", new THREE.BufferAttribute(size, 1));
  geometry.setAttribute("twinkle", new THREE.BufferAttribute(twinkles, 1));
  const uniforms = { uTime: { value: 0 }, uPixelRatio: { value: 1 }, uOpacity: { value: 0 } };
  const material = new THREE.ShaderMaterial({ vertexShader: STAR_VERTEX, fragmentShader: STAR_FRAGMENT, uniforms, ...additive });
  return { points: new THREE.Points(geometry, material), uniforms };
}

function onSphere(rand: () => number, radius: number) {
  const u = rand() * 2 - 1;
  const theta = rand() * Math.PI * 2;
  const s = Math.sqrt(1 - u * u);
  return new THREE.Vector3(s * Math.cos(theta), u, s * Math.sin(theta)).multiplyScalar(radius);
}

const GALACTIC = new THREE.Quaternion().setFromEuler(new THREE.Euler(0.4, 0.3, -0.9));

function inBand(rand: () => number, radius: number) {
  const lon = rand() * Math.PI * 2;
  const lat = gaussian(rand) * 0.1;
  const v = new THREE.Vector3(Math.cos(lat) * Math.cos(lon), Math.sin(lat), Math.cos(lat) * Math.sin(lon));
  return v.applyQuaternion(GALACTIC).multiplyScalar(radius);
}

/** The sun's direction from the planet: behind it, as seen from the camera's starting point. */
const SUN = new THREE.Vector3(0.25, 0.2, -1).normalize();

/**
 * pose places the camera for a frame: it looks at the planet from `distance`, with the sun `sunClearance` radians past
 * the limb ("above" the planet on screen), then — as `lift` grows — tilts up past the horizon and a little to the side,
 * so the planet's limb sits low in the frame and the sun stays clear of the login card.
 */
function pose(distance: number, sunClearance: number, lift: number, sway: number) {
  const R = PLANET_RADIUS;
  const worldUp = new THREE.Vector3(0, 1, 0);
  const w0 = worldUp.clone().addScaledVector(SUN, -worldUp.dot(SUN)).normalize();
  const w = w0.clone().applyAxisAngle(SUN, sway);
  const alpha = Math.asin(R / distance);
  const delta = alpha + sunClearance;
  // d: the direction from the camera to the planet's centre, `delta` away from the sun.
  const d = SUN.clone().multiplyScalar(Math.cos(delta)).addScaledVector(w, -Math.sin(delta)).normalize();
  const position = d.clone().multiplyScalar(-distance);
  // Look up past the limb (toward the sun) and slightly sideways, as lift grows.
  const side = new THREE.Vector3().crossVectors(d, w).normalize();
  const look = d
    .clone()
    .applyAxisAngle(side, (alpha + 0.18) * lift)
    .applyAxisAngle(w, 0.45 * lift)
    .normalize();
  return { position, target: position.clone().add(look), up: w };
}

async function loadTextures(renderer: THREE.WebGLRenderer) {
  const loader = new THREE.TextureLoader();
  const [day, night, clouds, ocean] = await Promise.all([
    loader.loadAsync(TEXTURES.day),
    loader.loadAsync(TEXTURES.night),
    loader.loadAsync(TEXTURES.clouds),
    loader.loadAsync(TEXTURES.ocean),
  ]);
  day.colorSpace = THREE.SRGBColorSpace;
  night.colorSpace = THREE.SRGBColorSpace;
  const aniso = renderer.capabilities.getMaxAnisotropy();
  for (const t of [day, night, clouds, ocean]) {
    t.anisotropy = aniso;
    t.wrapS = THREE.RepeatWrapping;
  }
  return { day, night, clouds, ocean };
}

export function startPlanetScene(canvas: HTMLCanvasElement, options: SceneOptions): SceneHandle {
  const rand = mulberry32(0x5f3759df);
  const renderer = new THREE.WebGLRenderer({ canvas, antialias: true, powerPreference: "high-performance" });
  const pixelRatio = Math.min(window.devicePixelRatio || 1, 1.75);
  renderer.setPixelRatio(pixelRatio);
  renderer.toneMapping = THREE.ACESFilmicToneMapping;
  renderer.setClearColor(0x000000, 1);

  const scene = new THREE.Scene();
  const camera = new THREE.PerspectiveCamera(50, 1, 0.1, 3000);

  // Stars: sparse and restrained, as a camera exposed for a sunlit planet records them.
  const farStars = makeStars(4500, rand, (r) => onSphere(r, 1500 + r() * 300), [1.1, 4.5], 0.8);
  const bandStars = makeStars(9000, rand, (r) => inBand(r, 1500 + r() * 300), [0.9, 2.4], 0.45);
  const starLayers = [farStars.uniforms, bandStars.uniforms];
  for (const u of starLayers) u.uPixelRatio.value = pixelRatio;
  scene.add(farStars.points, bandStars.points);

  const sunUniforms = { uIntensity: { value: 1 } };
  const sun = new THREE.Mesh(
    new THREE.PlaneGeometry(1, 1),
    new THREE.ShaderMaterial({ vertexShader: BILLBOARD_VERTEX, fragmentShader: SUN_FRAGMENT, uniforms: sunUniforms, ...additive }),
  );
  sun.position.copy(SUN).multiplyScalar(1200);
  sun.scale.setScalar(260);
  scene.add(sun);

  const planetUniforms = {
    uDay: { value: null as THREE.Texture | null },
    uNight: { value: null as THREE.Texture | null },
    uClouds: { value: null as THREE.Texture | null },
    uOcean: { value: null as THREE.Texture | null },
    uSun: { value: SUN.clone() },
    uCloudShift: { value: 0 },
  };
  const planet = new THREE.Mesh(
    new THREE.SphereGeometry(PLANET_RADIUS, 160, 120),
    new THREE.ShaderMaterial({ vertexShader: PLANET_VERTEX, fragmentShader: PLANET_FRAGMENT, uniforms: planetUniforms }),
  );
  planet.rotation.z = 0.41; // axial tilt
  scene.add(planet);

  const atmosphere = new THREE.Mesh(
    new THREE.SphereGeometry(PLANET_RADIUS * 1.035, 128, 96),
    new THREE.ShaderMaterial({
      vertexShader: ATMOSPHERE_VERTEX,
      fragmentShader: ATMOSPHERE_FRAGMENT,
      uniforms: {
        uSun: { value: SUN.clone() },
        uR: { value: PLANET_RADIUS },
        uRa: { value: PLANET_RADIUS * 1.035 },
        uH: { value: PLANET_RADIUS * 0.009 },
      },
      side: THREE.FrontSide,
      ...additive,
    }),
  );
  scene.add(atmosphere);

  const composer = new EffectComposer(renderer);
  composer.addPass(new RenderPass(scene, camera));
  const bloom = new UnrealBloomPass(new THREE.Vector2(1, 1), 0.45, 0.4, 0.85);
  composer.addPass(bloom);
  composer.addPass(new OutputPass());

  const resize = () => {
    const w = canvas.clientWidth || window.innerWidth;
    const h = canvas.clientHeight || window.innerHeight;
    renderer.setSize(w, h, false);
    composer.setSize(w, h);
    camera.aspect = w / h;
    camera.updateProjectionMatrix();
  };
  resize();

  const motion = options.motion;
  const login = introSeconds(motion);
  let clock = 0;
  let lastNow: number | undefined;
  let lastPhase: LoginPhase | undefined;

  const render = (t: number) => {
    const f = frameAt(t, motion);
    if (f.phase !== lastPhase) {
      lastPhase = f.phase;
      options.onPhase(f.phase);
    }

    for (const u of starLayers) {
      u.uTime.value = t;
      u.uOpacity.value = f.stars;
    }

    planet.rotation.y = f.spin;
    planetUniforms.uCloudShift.value = t * 0.0012;

    const p = pose(f.distance, f.sunClearance, f.lift, f.sway);
    camera.position.copy(p.position);
    camera.up.copy(p.up);
    camera.lookAt(p.target);
    sun.quaternion.copy(camera.quaternion);

    // A photographic auto-exposure: the frame darkens a little once the sun is in it.
    const sunUp = THREE.MathUtils.smoothstep(f.sunClearance, -0.01, 0.04);
    renderer.toneMappingExposure = 1.15 - 0.25 * sunUp + 0.5 * f.glare;
    bloom.strength = 0.4 + 0.9 * f.glare;
    sunUniforms.uIntensity.value = 1 + f.glare;

    composer.render();
  };

  let frame = 0;
  let disposed = false;
  const loop = (now: number) => {
    // Scene time advances by at most a 10th of a second per frame, so a stall never skips part of the intro.
    clock += lastNow === undefined ? 0 : Math.min((now - lastNow) / 1000, 1 / 10);
    lastNow = now;
    render(clock);
    frame = requestAnimationFrame(loop);
  };
  const onResize = () => resize();
  window.addEventListener("resize", onResize);

  // Load the textures and compile every shader before the clock starts, so the intro is not spent waiting.
  let textures: Awaited<ReturnType<typeof loadTextures>> | undefined;
  loadTextures(renderer)
    .then((tx) => {
      textures = tx;
      planetUniforms.uDay.value = tx.day;
      planetUniforms.uNight.value = tx.night;
      planetUniforms.uClouds.value = tx.clouds;
      planetUniforms.uOcean.value = tx.ocean;
      return renderer.compileAsync(scene, camera);
    })
    .catch(() => undefined)
    .then(() => {
      if (!disposed) frame = requestAnimationFrame(loop);
    });

  return {
    skip() {
      clock = Math.max(clock, login);
    },
    dispose() {
      disposed = true;
      cancelAnimationFrame(frame);
      window.removeEventListener("resize", onResize);
      scene.traverse((o) => {
        if (o instanceof THREE.Mesh || o instanceof THREE.Points) {
          o.geometry.dispose();
          (o.material as THREE.Material).dispose();
        }
      });
      if (textures) for (const t of Object.values(textures)) t.dispose();
      bloom.dispose();
      composer.dispose();
      renderer.dispose();
    },
  };
}
