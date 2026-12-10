import type { NextConfig } from "next";

// The dashboard reads the control-plane UI API (ADR-0105). It has no server-side data of its own and no write routes.
const nextConfig: NextConfig = {
  reactStrictMode: true,
  // The container image (ui/Dockerfile) ships the self-contained server.
  output: "standalone",
  // Do not write a generated AGENTS.md into the app on `next dev` (it would dirty the tree).
  agentRules: false,
  // The docs open the console on 127.0.0.1; next dev otherwise blocks its dev assets/HMR for that origin, and the page
  // never hydrates (no client effects: Mermaid, live updates, the assistant).
  allowedDevOrigins: ["127.0.0.1"],
};

export default nextConfig;
