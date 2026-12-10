"use client";

// ArtifactPreview shows a long artifact as a short preview with a fade and a "Read full" toggle that expands it inline
// at its natural height (ADR-0209 §1). There is no inner scroll area: the page is the only scroller. A short artifact
// renders in full without the toggle.

import { Button } from "@mantine/core";
import { IconChevronDown, IconChevronUp } from "@tabler/icons-react";
import { type ReactNode, useEffect, useId, useRef, useState } from "react";

/** PREVIEW_REM is the collapsed height (≈10 lines of artifact prose); it matches `.sf-preview` in globals.css. */
const PREVIEW_REM = 16;
// A preview only folds when the rest is worth a click (a few more lines), never for a line or two.
const SLACK = 1.3;

export function ArtifactPreview({ children, label = "artifact" }: { children: ReactNode; label?: string }) {
  const id = useId();
  const clip = useRef<HTMLDivElement>(null);
  const inner = useRef<HTMLDivElement>(null);
  const button = useRef<HTMLButtonElement>(null);
  const [long, setLong] = useState(false);
  const [open, setOpen] = useState(false);

  useEffect(() => {
    const el = inner.current;
    if (!el) return;
    const measure = () => {
      const rem = parseFloat(getComputedStyle(document.documentElement).fontSize) || 16;
      setLong(el.offsetHeight > PREVIEW_REM * rem * SLACK);
    };
    measure();
    const ro = new ResizeObserver(measure);
    ro.observe(el);
    return () => ro.disconnect();
  }, []);

  const collapsed = long && !open;

  // Keyboard focus or find-in-page reaching the clipped part scrolls the clip box; expand instead so nothing hides.
  const reveal = () => {
    if (!collapsed) return;
    if (clip.current) clip.current.scrollTop = 0;
    setOpen(true);
  };

  const toggle = () => {
    const next = !open;
    setOpen(next);
    if (!next) {
      // Collapsing can leave the reader far below the preview: bring the toggle back into view.
      requestAnimationFrame(() => button.current?.scrollIntoView({ block: "nearest" }));
    }
  };

  return (
    <div data-artifact-preview data-expanded={long ? String(open) : undefined}>
      <div
        ref={clip}
        id={id}
        className="sf-preview"
        data-collapsed={collapsed || undefined}
        onFocus={reveal}
        onScroll={reveal}
      >
        <div ref={inner}>{children}</div>
      </div>
      {long ? (
        <Button
          ref={button}
          variant="subtle"
          size="compact-sm"
          mt={4}
          leftSection={open ? <IconChevronUp size={14} /> : <IconChevronDown size={14} />}
          aria-expanded={open}
          aria-controls={id}
          aria-label={`${open ? "Collapse" : "Read full"} ${label}`}
          onClick={toggle}
          data-read-full
        >
          {open ? "Collapse" : "Read full"}
        </Button>
      ) : null}
    </div>
  );
}
