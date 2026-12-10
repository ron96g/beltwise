"use client";

// The console's one view for a page that cannot be shown: a missing item or resource (404) and a failed read (any
// other error). It replaces Next's default error page, which leaked a stack trace. Accessibility follows the Modern
// Web Guidance accessibility guide: the page's single <h1> is focused on mount so assistive tech announces where it
// landed, the message is an Alert (announced with role="alert" when the failure is critical, i.e. not a plain 404),
// and the recovery actions are real buttons and links, never colour alone.

import { Alert, Button, Group, Stack, Title } from "@mantine/core";
import { IconAlertTriangle, IconError404 } from "@tabler/icons-react";
import { useEffect, useRef } from "react";

import { AnchorLink } from "./AppLink";

/** ErrorNotice renders the not-found / error view: a focused heading, the message, and the way back. */
export function ErrorNotice({
  title,
  message,
  announce = false,
  onRetry,
  retryHref,
}: {
  title: string;
  message: string;
  /** announce interrupts a screen reader (role="alert") — for a failure, not for a missing page reached by navigation. */
  announce?: boolean;
  /** onRetry retries in place (the error boundary's reset). */
  onRetry?: () => void;
  /** retryHref reloads the page (a server-rendered error view has no reset callback). */
  retryHref?: string;
}) {
  const heading = useRef<HTMLHeadingElement>(null);
  useEffect(() => {
    heading.current?.focus();
  }, []);

  return (
    <Stack gap="md" maw={720} mx="auto" mt="xl">
      <Title order={1} ref={heading} tabIndex={-1}>
        {title}
      </Title>
      <Alert
        color={announce ? "red" : "gray"}
        variant="light"
        icon={announce ? <IconAlertTriangle size={18} /> : <IconError404 size={18} />}
        // Mantine's Alert defaults to role="alert"; a plain not-found page must not interrupt a screen reader, so the
        // role is set explicitly either way.
        role={announce ? "alert" : "none"}
      >
        {message}
      </Alert>
      <Group>
        {onRetry && <Button onClick={onRetry}>Try again</Button>}
        {retryHref && (
          <Button component={AnchorLink} href={retryHref} variant="default">
            Try again
          </Button>
        )}
        <AnchorLink href="/">← Work items</AnchorLink>
      </Group>
    </Stack>
  );
}
