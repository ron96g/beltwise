"use client";

// The sign-in card (ADR-0192 §3). Authentication is not implemented yet (AGENTS.md rule 9): the form checks nothing and
// sends the credentials nowhere — submitting only enters the console. Real sign-in replaces `onSubmit` behind a
// `Principal` when auth lands.

import { Button, PasswordInput, Stack, Text, TextInput } from "@mantine/core";
import { IconTopologyStar3 } from "@tabler/icons-react";
import { useRouter } from "next/navigation";
import type { FormEvent } from "react";

import styles from "./login.module.css";

export function LoginCard() {
  const router = useRouter();
  const onSubmit = (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    router.push("/");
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
        <Button type="submit" fullWidth size="md" className={styles.submit}>
          Sign in
        </Button>
        <Text size="xs" ta="center" className={styles.note}>
          Sign-in is not enforced yet: any credentials enter the console.
        </Text>
      </Stack>
    </form>
  );
}
