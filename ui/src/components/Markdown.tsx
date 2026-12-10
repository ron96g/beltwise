"use client";

// MarkdownView renders CommonMark + GFM (tables, task lists, strikethrough, autolinks) with lazy Mermaid diagrams.
// Extracted and reshaped from v1's `web/src/ui/markdown.tsx` (ADR-0112 §1/§4): re-typed for the console and re-styled
// with Mantine, keeping the `.sf-markdown` / `.sf-table-wrap` classes as the console's own. Mermaid is initialized per
// render so diagrams follow the active colour scheme; `securityLevel: "strict"` sanitizes the SVG it produces.

import { ActionIcon, Box, Code, CopyButton, Group, Modal, Tooltip, useComputedColorScheme } from "@mantine/core";
import { IconArrowsMaximize, IconCheck, IconCopy, IconZoomIn, IconZoomOut, IconZoomReset } from "@tabler/icons-react";
import Link from "next/link";
import { type ReactNode, useEffect, useId, useRef, useState } from "react";
import ReactMarkdown, { type Components } from "react-markdown";
import remarkGfm from "remark-gfm";

import { mermaidFence } from "../lib/mermaid";

// The diagram's font comes from the `--sf-mermaid-font` CSS variable (globals.css), the one source for both.
const mermaidFont = () =>
  getComputedStyle(document.documentElement).getPropertyValue("--sf-mermaid-font").trim() || "sans-serif";

const loadMermaid = (scheme: "light" | "dark") =>
  import("mermaid").then((m) => {
    const font = mermaidFont();
    m.default.initialize({
      startOnLoad: false,
      theme: scheme === "dark" ? "dark" : "neutral",
      securityLevel: "strict",
      fontFamily: font,
      themeVariables: { fontFamily: font, fontSize: "16px" },
    });
    return m.default;
  });

/** MermaidCopy copies the diagram's raw Markdown, fences included. */
function MermaidCopy({ code }: { code: string }) {
  return (
    <CopyButton value={mermaidFence(code)} timeout={1500}>
      {({ copied, copy }) => (
        <Tooltip label={copied ? "Copied" : "Copy Mermaid source"} withArrow position="left">
          <ActionIcon
            variant="subtle"
            color={copied ? "teal" : "gray"}
            size="sm"
            onClick={copy}
            aria-label="Copy Mermaid source"
          >
            {copied ? <IconCheck size={14} /> : <IconCopy size={14} />}
          </ActionIcon>
        </Tooltip>
      )}
    </CopyButton>
  );
}

const clampScale = (s: number) => Math.min(8, Math.max(0.2, s));

/** MermaidZoom shows a rendered diagram with wheel/button zoom (towards the cursor) and drag to pan. */
function MermaidZoom({ svg }: { svg: string }) {
  const [view, setView] = useState({ scale: 1, x: 0, y: 0 });
  const [el, setEl] = useState<HTMLDivElement | null>(null);
  const drag = useRef<{ x: number; y: number } | null>(null);

  // A native listener: React's wheel handler is passive and cannot stop the page from scrolling.
  useEffect(() => {
    if (!el) return;
    const onWheel = (e: WheelEvent) => {
      e.preventDefault();
      const r = el.getBoundingClientRect();
      const px = e.clientX - r.left;
      const py = e.clientY - r.top;
      setView((v) => {
        const scale = clampScale(v.scale * Math.exp(-e.deltaY * 0.0015));
        const k = scale / v.scale;
        return { scale, x: px - (px - v.x) * k, y: py - (py - v.y) * k };
      });
    };
    el.addEventListener("wheel", onWheel, { passive: false });
    return () => el.removeEventListener("wheel", onWheel);
  }, [el]);

  const zoomBy = (f: number) =>
    setView((v) => {
      if (!el) return v;
      const cx = el.clientWidth / 2;
      const cy = el.clientHeight / 2;
      const scale = clampScale(v.scale * f);
      const k = scale / v.scale;
      return { scale, x: cx - (cx - v.x) * k, y: cy - (cy - v.y) * k };
    });

  return (
    <Box pos="relative">
      <Group gap={4} style={{ position: "absolute", top: 4, right: 4, zIndex: 1 }}>
        <ActionIcon variant="default" size="sm" onClick={() => zoomBy(1 / 1.25)} aria-label="Zoom out">
          <IconZoomOut size={14} />
        </ActionIcon>
        <ActionIcon variant="default" size="sm" onClick={() => setView({ scale: 1, x: 0, y: 0 })} aria-label="Reset zoom">
          <IconZoomReset size={14} />
        </ActionIcon>
        <ActionIcon variant="default" size="sm" onClick={() => zoomBy(1.25)} aria-label="Zoom in">
          <IconZoomIn size={14} />
        </ActionIcon>
      </Group>
      <Box
        ref={setEl}
        style={{ overflow: "hidden", height: "80vh", cursor: drag.current ? "grabbing" : "grab", touchAction: "none" }}
        onPointerDown={(e) => {
          drag.current = { x: e.clientX, y: e.clientY };
          e.currentTarget.setPointerCapture(e.pointerId);
        }}
        onPointerMove={(e) => {
          const d = drag.current;
          if (!d) return;
          drag.current = { x: e.clientX, y: e.clientY };
          setView((v) => ({ ...v, x: v.x + e.clientX - d.x, y: v.y + e.clientY - d.y }));
        }}
        onPointerUp={() => (drag.current = null)}
        onPointerCancel={() => (drag.current = null)}
        onDoubleClick={() => setView({ scale: 1, x: 0, y: 0 })}
      >
        <Box
          className="sf-mermaid sf-mermaid-enlarged"
          style={{ transform: `translate(${view.x}px, ${view.y}px) scale(${view.scale})`, transformOrigin: "0 0" }}
          dangerouslySetInnerHTML={{ __html: svg }}
        />
      </Box>
    </Box>
  );
}

/** Mermaid renders one diagram client-side, re-rendering when the colour scheme changes. */
function Mermaid({ code }: { code: string }) {
  const id = useId().replace(/[^a-zA-Z0-9]/g, "");
  const [svg, setSvg] = useState<string>("");
  const [err, setErr] = useState<string>("");
  const [enlarged, setEnlarged] = useState(false);
  const scheme = useComputedColorScheme("light");
  const measure = useRef<HTMLDivElement>(null);
  useEffect(() => {
    let alive = true;
    // Mermaid lays the labels out in a hidden `.sf-mermaid` inside this box (the display context) once the fonts are
    // ready, so the size it measures is the size shown.
    const fonts = typeof document !== "undefined" && document.fonts ? document.fonts.ready : Promise.resolve();
    Promise.all([loadMermaid(scheme), fonts])
      .then(([m]) => m.render(`m${id}`, code, measure.current ?? undefined))
      .then((r) => alive && setSvg(r.svg))
      .catch((e) => alive && setErr(String(e?.message ?? e)));
    return () => {
      alive = false;
    };
  }, [code, id, scheme]);
  return (
    <Box my="sm" pos="relative">
      <Group gap={2} style={{ position: "absolute", top: 4, right: 4, zIndex: 1 }}>
        {svg && !err && (
          <Tooltip label="Enlarge diagram" withArrow position="left">
            <ActionIcon variant="subtle" color="gray" size="sm" onClick={() => setEnlarged(true)} aria-label="Enlarge diagram">
              <IconArrowsMaximize size={14} />
            </ActionIcon>
          </Tooltip>
        )}
        <MermaidCopy code={code} />
      </Group>
      <div ref={measure} className="sf-mermaid sf-mermaid-measure" aria-hidden />
      {err ? (
        <Code block>{`Mermaid error: ${err}\n\n${code}`}</Code>
      ) : (
        <Box className="sf-mermaid" style={{ overflowX: "auto" }} dangerouslySetInnerHTML={{ __html: svg }} />
      )}
      <Modal opened={enlarged} onClose={() => setEnlarged(false)} size="100%" title="Diagram" centered>
        <MermaidZoom svg={svg} />
      </Modal>
    </Box>
  );
}

/** MarkdownLink opens a console path client-side (next/link) and anything external in a new tab. */
export function MarkdownLink({ href, children }: { href?: string; children?: ReactNode }) {
  if (href && href.startsWith("/") && !href.startsWith("//")) return <Link href={href}>{children}</Link>;
  const external = !!href && /^https?:/.test(href);
  return (
    <a href={href} {...(external ? { target: "_blank", rel: "noreferrer noopener" } : {})}>
      {children}
    </a>
  );
}

export const components: Components = {
  // A Mermaid fence renders a diagram, not code: unwrap it from the <pre>, whose monospace font and `white-space: pre`
  // would otherwise change the label text Mermaid measured and clip it in its boxes.
  pre({ children, node }) {
    const code = node?.children?.[0];
    const cls = code && code.type === "element" ? code.properties?.className : undefined;
    if (Array.isArray(cls) && cls.includes("language-mermaid")) return <>{children}</>;
    return <pre>{children}</pre>;
  },
  code({ className, children }) {
    const text = String(children ?? "").replace(/\n$/, "");
    if (/language-mermaid/.test(className ?? "")) return <Mermaid code={text} />;
    return <code className={className}>{children}</code>;
  },
  // Wide agent tables scroll instead of breaking the layout.
  table({ children }) {
    return (
      <div className="sf-table-wrap">
        <table>{children}</table>
      </div>
    );
  },
  a: MarkdownLink,
};

/**
 * MarkdownView renders a Markdown string as prose (ADR-0112 §1). It is presentational — a string in — so it renders in
 * tests inside a `MantineProvider`; the Mermaid diagram only renders in the browser.
 */
export function MarkdownView({ children }: { children: string }) {
  return (
    <div className="sf-markdown">
      <ReactMarkdown remarkPlugins={[remarkGfm]} components={components}>
        {children}
      </ReactMarkdown>
    </div>
  );
}
