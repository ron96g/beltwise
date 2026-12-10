// The login intro's timeline (ADR-0192 §2): a pure function of elapsed seconds, so the three.js scene only renders what
// it is told and the phase order is testable without a browser. The scene is an orbital sunrise over an Earth-like
// planet: the planet starts as a backlit silhouette hiding the sun, the sun rises over its limb, and the camera descends
// to a low orbit with the horizon below the login. Two motions: `full`, and `gentle` for `prefers-reduced-motion` (no
// glare burst, a slower and softer descent, a calmer background). After the intro the scene keeps a subtle motion.

export type LoginPhase = "stars" | "sunrise" | "zoom" | "login";
export type Motion = "full" | "gentle";

/** When each phase starts, in seconds of scene time, per motion. */
export const TIMELINES: Record<Motion, Record<LoginPhase, number>> = {
  full: { stars: 0, sunrise: 2.5, zoom: 5.5, login: 9 },
  gentle: { stars: 0, sunrise: 2.5, zoom: 5, login: 11 },
};

export const introSeconds = (motion: Motion = "full") => TIMELINES[motion].login;

const ORDER: LoginPhase[] = ["stars", "sunrise", "zoom", "login"];

export function phaseAt(t: number, motion: Motion = "full"): LoginPhase {
  let phase: LoginPhase = "stars";
  for (const p of ORDER) {
    if (t >= TIMELINES[motion][p]) phase = p;
  }
  return phase;
}

/** The planet's radius, in scene units. */
export const PLANET_RADIUS = 10;
export const CAMERA_FAR = 60;
export const CAMERA_NEAR = 13.5;

/** IntroFrame is everything the scene needs for one frame. */
export interface IntroFrame {
  phase: LoginPhase;
  /** Star field opacity, in [0, 1]. */
  stars: number;
  /** The camera's distance from the planet's centre, in scene units. */
  distance: number;
  /**
   * The sun's angular clearance above the planet's limb as seen from the camera, in radians: negative while the planet
   * hides the sun, positive once it has risen.
   */
  sunClearance: number;
  /** How far the view has tilted from the planet's centre up to its horizon, in [0, 1]. */
  lift: number;
  /** The extra glare when the sun clears the limb, in [0, 1] (capped low in the gentle motion). */
  glare: number;
  /** The planet's spin, in radians. */
  spin: number;
  /** How far the ambient motion has faded in after the intro, in [0, 1]. */
  ambient: number;
  /** A slow sideways sway of the camera around the planet, in radians. */
  sway: number;
}

const clamp01 = (x: number) => Math.min(1, Math.max(0, x));
const smooth = (x: number) => {
  const c = clamp01(x);
  return c * c * (3 - 2 * c);
};
const easeInOutCubic = (x: number) => {
  const c = clamp01(x);
  return c < 0.5 ? 4 * c * c * c : 1 - Math.pow(-2 * c + 2, 3) / 2;
};
const easeInOutSine = (x: number) => -(Math.cos(Math.PI * clamp01(x)) - 1) / 2;

export function frameAt(t: number, motion: Motion = "full"): IntroFrame {
  const tl = TIMELINES[motion];
  const gentle = motion === "gentle";
  const ease = gentle ? easeInOutSine : easeInOutCubic;

  const rise = ease((t - tl.sunrise) / (tl.zoom - tl.sunrise));
  const zoom = ease((t - tl.zoom) / (tl.login - tl.zoom));
  const ambientT = Math.max(0, t - tl.login);
  const ambient = smooth(ambientT / 4);

  const sunClearance = -0.07 + 0.12 * rise + 0.13 * zoom + 0.015 * Math.sin(ambientT * 0.15) * ambient;
  // The glare peaks as the sun clears the limb, then settles.
  const sinceClear = t - (tl.sunrise + (tl.zoom - tl.sunrise) * 0.6);
  const burst = sinceClear < 0 ? 0 : Math.min(1, sinceClear / 0.25) * Math.exp(-Math.max(0, sinceClear - 0.25) * 1.2);

  return {
    phase: phaseAt(t, motion),
    stars: smooth(t / 2) * (1 - 0.55 * rise),
    distance: CAMERA_FAR + (CAMERA_NEAR - CAMERA_FAR) * zoom,
    sunClearance,
    lift: zoom,
    glare: burst * (gentle ? 0.15 : 1),
    spin: 2.1 + t * (gentle ? 0.006 : 0.01),
    ambient,
    sway: Math.sin(ambientT * (gentle ? 0.03 : 0.05)) * 0.12 * ambient,
  };
}
