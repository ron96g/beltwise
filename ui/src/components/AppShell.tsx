"use client";

// The console's app shell (ADR-0108 §2): a Mantine `AppShell` with a side `Navbar` of sectioned links and a `Header`
// whose brand sits on the left and the console's status (a live indicator) plus the light/dark toggle sit in the upper
// right. It frames every page; the in-site assistant is a slot so it stays mounted on every page (ADR-0107 §1). Its
// internal links use Next's client-side router (ADR-0111 §1), so navigating never remounts the shell or the assistant.
//
// `AppShell` is presentational — it takes `pathname` and `online` as props (no Next hooks), so it renders in tests
// inside a `MantineProvider` without a browser or a running control plane. `ConnectedAppShell` is the thin client
// wrapper that reads the live pathname and the UI API's reachability.

import {
  ActionIcon,
  AppShell as MantineAppShell,
  Badge,
  Box,
  Button,
  Group,
  NavLink,
  ScrollArea,
  Stack,
  Text,
  Tooltip,
  UnstyledButton,
  useComputedColorScheme,
  useMantineColorScheme,
} from "@mantine/core";
import {
  IconBolt,
  IconBook,
  IconBox,
  IconBrain,
  IconChecklist,
  IconCircleCheck,
  IconCloudDownload,
  IconFileDescription,
  IconFolderCode,
  IconGitBranch,
  IconLayoutKanban,
  IconLayoutList,
  IconMessage,
  IconMoon,
  IconRobot,
  IconRoute,
  IconSend,
  IconSun,
  IconTemplate,
  IconShieldCheck,
  IconTopologyStar3,
  IconUsers,
  type Icon,
} from "@tabler/icons-react";
import Link from "next/link";
import { usePathname } from "next/navigation";
import { useEffect, useState, type ReactNode } from "react";

import { useConsoleOnline } from "../lib/use-console-online";
import { HEADER_LABELS, headerState, type HeaderLiveState, type LiveState } from "../lib/live";
import { useLiveUpdates } from "../lib/use-live-updates";
import { useActionCount } from "../lib/use-action-count";
import { useDataPlane } from "../lib/use-data-plane";
import { DataPlaneBadge } from "./DataPlaneBadge";
import { useResourceKinds } from "../lib/use-resource-kinds";
import { nextScheme } from "../lib/color-scheme";

interface NavEntry {
  label: string;
  href: string;
  icon: Icon;
  /** The CRD kind whose count badges this entry (ADR-0130 §2); absent for a page with no kind. */
  kind?: string;
}

// The console's navigation (ADR-0130 §2): a sectioned entry per CRD, mirroring v1's navbar — Work (runtime kinds),
// Definitions (authored config) and Integrations (external systems). It is a window, not a control surface (ADR-0105).
const NAV: { title: string; entries: NavEntry[] }[] = [
  {
    title: "Work",
    entries: [
      { label: "Work items", href: "/", icon: IconLayoutList, kind: "WorkItem" },
      { label: "Board", href: "/board", icon: IconLayoutKanban },
      { label: "Agent runs", href: "/resources/agentruns", icon: IconBolt, kind: "AgentRun" },
      { label: "Workspaces", href: "/resources/workspaces", icon: IconGitBranch, kind: "Workspace" },
      { label: "Checks", href: "/resources/checkruns", icon: IconChecklist, kind: "CheckRun" },
      { label: "Artifacts", href: "/resources/artifacts", icon: IconFileDescription, kind: "Artifact" },
      { label: "Approvals", href: "/resources/approvals", icon: IconCircleCheck, kind: "Approval" },
      { label: "Clarifications", href: "/resources/clarifications", icon: IconMessage, kind: "Clarification" },
      { label: "Feedback", href: "/resources/feedback", icon: IconMessage, kind: "Feedback" },
      { label: "Outbox", href: "/resources/outboxmessages", icon: IconSend, kind: "OutboxMessage" },
    ],
  },
  {
    title: "Definitions",
    entries: [
      { label: "Workflows", href: "/resources/workflows", icon: IconRoute, kind: "Workflow" },
      { label: "Agents", href: "/resources/agents", icon: IconRobot, kind: "Agent" },
      { label: "Skills", href: "/resources/skills", icon: IconBook, kind: "Skill" },
      { label: "Artifact types", href: "/resources/artifacttypes", icon: IconTemplate, kind: "ArtifactType" },
      { label: "Approval policies", href: "/resources/approvalpolicies", icon: IconShieldCheck, kind: "ApprovalPolicy" },
      { label: "Role mappings", href: "/resources/rolemappings", icon: IconUsers, kind: "RoleMapping" },
    ],
  },
  {
    title: "Integrations",
    entries: [
      { label: "Repositories", href: "/resources/repositories", icon: IconFolderCode, kind: "Repository" },
      { label: "Sources", href: "/resources/sources", icon: IconCloudDownload, kind: "Source" },
      { label: "Model providers", href: "/resources/modelproviders", icon: IconBrain, kind: "ModelProvider" },
      { label: "Sandbox profiles", href: "/resources/sandboxprofiles", icon: IconBox, kind: "SandboxProfile" },
    ],
  },
];

export interface AppShellProps {
  children: ReactNode;
  /**
   * The in-site assistant, mounted in the shell so its launcher is on every page (ADR-0107 §1). It is a slot so
   * AppShell stays presentational and renders in tests without the client chat runtime.
   */
  assistant?: ReactNode;
  /** The current path, used only to mark the active nav link. Absent in tests. */
  pathname?: string;
  /** How many items wait for a human (ADR-0135 §1). */
  actionCount?: number;
  /** The data-plane backend (`fake`/`bwrap`) shown in the header (ADR-0133 §7). */
  dataPlane?: string;
  /** Whether the console can reach the UI API; drives the header status indicator. */
  online?: boolean;
  /** The live connection's state and its pause/resume action (ADR-0194 §6). */
  live?: LiveState;
  onToggleLive?: () => void;
  /** The browsable kinds' counts, so each nav entry shows a live badge (ADR-0130 §2). */
  counts?: Record<string, number>;
  /** The signed-in user (ADR-0220 §4); absent in the loopback unauthenticated mode. groups are the raw IdP groups for
   * display/audit; roles are the mapped internal roles that carry authority (ADR-0223). */
  user?: { subject: string; email?: string; displayName?: string; groups?: string[]; roles?: string[] };
}

/** UserMenu is the header's signed-in user and logout (ADR-0220 §4). Presentational; the logout posts to the console
 * server's logout route, which clears the server-side session. */
export function UserMenu({ user }: { user?: { subject: string; email?: string; displayName?: string } }) {
  if (!user) return null;
  const label = user.email || user.displayName || user.subject;
  return (
    <Group gap={6} wrap="nowrap" data-user-menu>
      <Text size="xs" c="dimmed" title={user.subject} data-signed-in-user>
        {label}
      </Text>
      <form action="/api/auth/logout" method="post">
        <Button type="submit" size="compact-xs" variant="subtle" color="gray" data-logout>
          Log out
        </Button>
      </form>
    </Group>
  );
}

/** Brand is the shell's header brand: the factory mark and the product name, linking home. */
export function Brand() {
  return (
    <UnstyledButton component={Link} href="/">
      <Group gap={8} className="sf-brand">
        <IconTopologyStar3 size={20} stroke={1.7} color="var(--mantine-primary-color-filled)" />
        <Text fw={700} size="sm">
          Software Factory
        </Text>
      </Group>
    </UnstyledButton>
  );
}

const DOT: Record<HeaderLiveState, string> = {
  live: "var(--mantine-color-teal-6)",
  connecting: "var(--mantine-color-yellow-6)",
  paused: "var(--mantine-color-gray-5)",
  offline: "var(--mantine-color-red-6)",
};

/**
 * HeaderStatus is the console's one live indicator (ADR-0194 §6), in the header's upper right: Live, Connecting…,
 * Paused, or Offline when the UI API is unreachable (offline wins). It is a button that pauses or resumes live updates.
 * It is pure (props in), so it renders in tests without a network.
 */
export function HeaderStatus({ online, live = "live", onToggle }: { online: boolean; live?: LiveState; onToggle?: () => void }) {
  const state = headerState(online, live);
  const paused = live === "paused";
  const hint = !online ? "The UI API is unreachable" : paused ? "Resume live updates" : "Pause live updates";
  return (
    <Tooltip label={hint} withArrow>
      <UnstyledButton
        onClick={onToggle}
        aria-pressed={!paused}
        aria-label={HEADER_LABELS[state]}
        title={hint}
        data-live-state={state}
      >
        <Group gap={6} wrap="nowrap">
          <Box aria-hidden style={{ width: 8, height: 8, borderRadius: 4, background: DOT[state] }} />
          <Text size="xs" c="dimmed">
            {HEADER_LABELS[state]}
          </Text>
        </Group>
      </UnstyledButton>
    </Tooltip>
  );
}

/**
 * ColorSchemeToggle is the pure light/dark switch: a labelled action icon that flips the scheme. The connected control
 * wires it to Mantine's colour-scheme context.
 */
export function ColorSchemeToggle({ scheme, onToggle }: { scheme: "light" | "dark"; onToggle: () => void }) {
  const dark = scheme === "dark";
  const label = dark ? "Switch to light" : "Switch to dark";
  return (
    <Tooltip label={label} withArrow>
      <ActionIcon variant="subtle" color="gray" aria-label={label} onClick={onToggle}>
        {dark ? <IconSun size={16} /> : <IconMoon size={16} />}
      </ActionIcon>
    </Tooltip>
  );
}

/** ColorSchemeControl wires the toggle to Mantine's colour-scheme context (cookie-persisted, ADR-0108 §3). */
function ColorSchemeControl() {
  const { setColorScheme } = useMantineColorScheme();
  const scheme = useComputedColorScheme("dark");
  return <ColorSchemeToggle scheme={scheme} onToggle={() => setColorScheme(nextScheme(scheme))} />;
}

/** NavLinks is the side navigation: the console's sections and their links, each with a live count badge (ADR-0130 §2). */
export function NavLinks({ pathname = "", counts = {} }: { pathname?: string; counts?: Record<string, number> }) {
  const active = (href: string) =>
    href === "/" ? pathname === "/" || pathname.startsWith("/items") : pathname.startsWith(href);
  return (
    <ScrollArea h="100%" px="xs" py="md">
      <Stack gap="md">
        {NAV.map((section) => (
          <Box key={section.title}>
            <Text size="xs" fw={600} c="dimmed" tt="uppercase" px="sm" mb={4}>
              {section.title}
            </Text>
            {section.entries.map((entry) => (
              <NavLink
                key={entry.href}
                component={Link}
                href={entry.href}
                label={entry.label}
                active={active(entry.href)}
                leftSection={<entry.icon size={16} stroke={1.6} />}
                rightSection={
                  entry.kind !== undefined && counts[entry.kind] !== undefined ? (
                    <Badge size="xs" variant="light" color="gray" radius="sm" aria-label={`${counts[entry.kind]} ${entry.label}`}>
                      {counts[entry.kind]}
                    </Badge>
                  ) : null
                }
              />
            ))}
          </Box>
        ))}
      </Stack>
    </ScrollArea>
  );
}

/** AppShell frames every page: side navbar, header (brand + status + toggle) and the page's main area. */
/** ActionCountBadge links to the items list and says how many items wait for a human (ADR-0135 §1). */
export function ActionCountBadge({ count }: { count?: number }) {
  if (!count) return null;
  return (
    <Badge
      component={Link}
      href="/"
      color="orange"
      variant="filled"
      size="md"
      style={{ cursor: "pointer" }}
      data-action-count={count}
      aria-label={`${count} item${count === 1 ? "" : "s"} need${count === 1 ? "s" : ""} you`}
    >
      {count} need{count === 1 ? "s" : ""} you
    </Badge>
  );
}

// Pages whose content uses the full width instead of the 1440px column (the board's five columns, ADR-0194).
const WIDE_ROUTES = ["/board"];

export function AppShell({ children, assistant, pathname, online = true, live, onToggleLive, counts, dataPlane, actionCount, user }: AppShellProps) {
  return (
    <MantineAppShell header={{ height: 52 }} navbar={{ width: 230, breakpoint: "sm" }} padding="lg">
      <MantineAppShell.Header>
        <Group h="100%" px="lg" justify="space-between" wrap="nowrap">
          <Brand />
          <Group gap="sm" wrap="nowrap">
            <ActionCountBadge count={actionCount} />
            <DataPlaneBadge backend={dataPlane} />
            <HeaderStatus online={online} live={live} onToggle={onToggleLive} />
            <UserMenu user={user} />
            <ColorSchemeControl />
          </Group>
        </Group>
      </MantineAppShell.Header>
      <MantineAppShell.Navbar>
        <NavLinks pathname={pathname} counts={counts} />
      </MantineAppShell.Navbar>
      <MantineAppShell.Main>
        <Box maw={WIDE_ROUTES.some((p) => pathname?.startsWith(p)) ? undefined : 1440} mx="auto">
          {children}
        </Box>
      </MantineAppShell.Main>
      {assistant}
    </MantineAppShell>
  );
}

/** ConnectedAppShell is the composition the layout uses: it reads the live pathname, the UI API's reachability and the
 * browsable kinds' counts (ADR-0130 §2). */
export function ConnectedAppShell({ children, assistant }: { children: ReactNode; assistant?: ReactNode }) {
  const pathname = usePathname();
  const online = useConsoleOnline();
  const dataPlane = useDataPlane();
  const counts = useResourceKinds();
  const actionCount = useActionCount();
  const live = useLiveUpdates(pathname);
  const [user, setUser] = useState<{ subject: string; email?: string; displayName?: string; groups?: string[]; roles?: string[] } | undefined>();
  useEffect(() => {
    let alive = true;
    fetch("/api/auth/me", { cache: "no-store" })
      .then((res) => {
        if (res.status === 401 && typeof window !== "undefined" && !window.location.pathname.startsWith("/login")) {
          window.location.assign("/login");
          return null;
        }
        return res.ok ? res.json() : null;
      })
      .then((data: { mode?: string; user?: { subject: string; email?: string; displayName?: string; groups?: string[]; roles?: string[] } | null } | null) => {
        if (alive && data?.mode === "oidc" && data.user) setUser(data.user);
      })
      .catch(() => undefined);
    return () => {
      alive = false;
    };
  }, []);
  return (
    <AppShell pathname={pathname ?? undefined} online={online} live={live.state} onToggleLive={live.toggle} assistant={assistant} counts={counts} dataPlane={dataPlane} actionCount={actionCount} user={user}>
      {children}
    </AppShell>
  );
}
