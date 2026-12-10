"use client";

// A running check's live log (ADR-0152): the output so far, appended as it arrives (incremental `?after=`), with a
// follow mode that keeps the view at the end. The final evidence stays on the check row as before.

import { Code, Drawer, Group, Switch, Text } from "@mantine/core";
import { useEffect, useRef, useState } from "react";

import { fetchCheckLog } from "../lib/api";

export function CheckLogDrawer({ name, onClose }: { name: string | null; onClose: () => void }) {
  const [text, setText] = useState("");
  const [phase, setPhase] = useState("");
  const [done, setDone] = useState(false);
  const [follow, setFollow] = useState(true);
  const end = useRef<HTMLDivElement>(null);
  useEffect(() => {
    setText("");
    setDone(false);
    if (!name) return;
    let after = 0;
    let alive = true;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const poll = async () => {
      try {
        const page = await fetchCheckLog(name, after);
        if (!alive) return;
        after = page.next;
        if (page.entries.length) setText((t) => t + page.entries.map((e) => e.content).join(""));
        setPhase(page.phase);
        if (page.done) {
          setDone(true);
          return;
        }
      } catch {
        /* keep polling */
      }
      if (alive) timer = setTimeout(poll, 1500);
    };
    void poll();
    return () => {
      alive = false;
      if (timer) clearTimeout(timer);
    };
  }, [name]);
  useEffect(() => {
    if (follow) end.current?.scrollIntoView({ block: "end" });
  }, [text, follow]);
  return (
    <Drawer opened={!!name} onClose={onClose} position="right" size="xl" title={name ? `Check ${name}` : undefined}>
      <Group justify="space-between" mb="xs">
        <Text size="sm" c="dimmed" data-check-log-phase>
          {done ? `finished (${phase})` : `${phase || "starting"} · live`}
        </Text>
        <Switch size="xs" label="Follow" checked={follow} onChange={(e) => setFollow(e.currentTarget.checked)} data-follow-toggle />
      </Group>
      <Code block data-check-log style={{ whiteSpace: "pre-wrap", maxHeight: "75vh", overflow: "auto" }}>
        {text || "No output yet."}
        <div ref={end} />
      </Code>
    </Drawer>
  );
}
