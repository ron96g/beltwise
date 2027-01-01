"use client";

// The login experience (ADR-0192 §2): the planet scene fills the viewport and runs its intro; the sign-in card pops
// up once the camera has zoomed in, and the scene keeps a subtle motion behind it. A click, a key or "Skip intro" jumps
// to the end; reduced motion plays the gentle intro; a missing WebGL shows the card at once. The phase and the motion
// are exposed as `data-phase` / `data-motion` (for the acceptance tests and styling).

import { useCallback, useEffect, useRef, useState } from "react";

import type { LoginPhase, Motion } from "../../lib/login-timeline";
import { LoginCard } from "./LoginCard";
import styles from "./login.module.css";
import { startPlanetScene, supportsWebGL, type SceneHandle } from "./scene";

export function LoginExperience({ authMode = "loopback" }: { authMode?: "oidc" | "loopback" }) {
  const canvasRef = useRef<HTMLCanvasElement>(null);
  const sceneRef = useRef<SceneHandle | null>(null);
  const [phase, setPhase] = useState<LoginPhase>("stars");
  const [webgl, setWebgl] = useState(true);
  const [motion, setMotion] = useState<Motion>("full");

  useEffect(() => {
    const canvas = canvasRef.current;
    if (!canvas) return;
    if (!supportsWebGL()) {
      setWebgl(false);
      setPhase("login");
      return;
    }
    const chosen: Motion = window.matchMedia("(prefers-reduced-motion: reduce)").matches ? "gentle" : "full";
    setMotion(chosen);
    const scene = startPlanetScene(canvas, { motion: chosen, onPhase: setPhase });
    sceneRef.current = scene;
    return () => {
      scene.dispose();
      sceneRef.current = null;
    };
  }, []);

  const intro = phase !== "login";
  const skip = useCallback(() => sceneRef.current?.skip(), []);

  useEffect(() => {
    if (!intro) return;
    window.addEventListener("keydown", skip);
    return () => window.removeEventListener("keydown", skip);
  }, [intro, skip]);

  return (
    <main className={styles.root} data-phase={phase} data-motion={motion} data-webgl={webgl ? "on" : "off"} data-testid="login-scene">
      <canvas ref={canvasRef} className={styles.canvas} aria-hidden onClick={intro ? skip : undefined} />
      {intro ? (
        <button type="button" className={styles.skip} onClick={skip}>
          Skip intro
        </button>
      ) : (
        <div className={styles.center}>
          <LoginCard authMode={authMode} />
        </div>
      )}
    </main>
  );
}
