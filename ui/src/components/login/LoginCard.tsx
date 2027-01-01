"use client";

// The sign-in card (ADR-0192 §3, ADR-0220 §1). With OIDC configured, signing in starts the authorization-code + PKCE
// flow at the console server (`/api/auth/login`), which keeps the event scene and timeline unchanged; in the explicit
// loopback unauthenticated mode the form remains the single-user stub that enters the console without identity.

import { Button, PasswordInput, Stack, Text, TextInput } from "@mantine/core";
import { IconTopologyStar3 } from "@tabler/icons-react";
import type { FormEvent } from "react";

import { loginDestination } from "../../lib/auth/config";
import styles from "./login.module.css";

export function LoginCard({ authMode = "loopback" }: { authMode?: "oidc" | "loopback" }) {
  const oidc = authMode === "oidc";
  const onSubmit = (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    if (typeof window !== "undefined") {
      window.location.assign(loginDestination(authMode));
    }
  };

  return (
    <form className={styles.card} aria-label="Sign in" onSubmit={onSubmit}>
      <Stack gap="md">
        <Stack gap={6} align="center">
          <IconTopologyStar3 size={34} stroke={1.5} className={styles.mark} />
          <Text component="h1" className={styles.title}>
            Software Factory
          </Text>
          <Text size="sm" className={styles.subtitle}>
            Sign in to the console
          </Text>
        </Stack>
        {oidc ? null : (
          <>
            <TextInput
              label="Email"
              type="email"
              name="email"
              autoComplete="username"
              placeholder="you@example.com"
              classNames={{ label: styles.label, input: styles.input }}
              data-autofocus
            />
            <PasswordInput
              label="Password"
              name="password"
              autoComplete="current-password"
              placeholder="••••••••"
              classNames={{ label: styles.label, input: styles.input, innerInput: styles.innerInput }}
            />
          </>
        )}
        <Button type="submit" fullWidth size="md" className={styles.submit}>
          Sign in
        </Button>
        <Text size="xs" ta="center" className={styles.note}>
          {oidc ? "You will be redirected to your identity provider." : "Sign-in is not enforced yet: any credentials enter the console."}
        </Text>
      </Stack>
    </form>
  );
}
