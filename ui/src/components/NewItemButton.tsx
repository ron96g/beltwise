"use client";

// The console's New item button and modal (ADR-0130 §3), reshaped from v1's `web/src/app/page.tsx`. It is the console's
// second write path (after the feedback note): it creates a WorkItem **spec only** through the same-origin write seam
// (`/api/ui/api/v1/workitems`), which forwards the POST to the control-plane UI listener server-side. It never decides,
// approves or moves an item. The options (the offered workflows, the repositories and the manual source's defaults) are
// read server-side and passed in, so the browser stays behind the read seam (ADR-0109 §3).

import { Alert, Button, Group, Modal, MultiSelect, Select, SimpleGrid, Stack, TextInput, Textarea } from "@mantine/core";
import { useDisclosure } from "@mantine/hooks";
import { IconAlertTriangle, IconPlus } from "@tabler/icons-react";
import { useRouter } from "next/navigation";
import { useEffect, useState } from "react";

import { createWorkItem, previewBase, type NewItemOptions, type ResolvedBase } from "../lib/api";
import { baseFromForm, shortSHA, type BasedOn } from "../lib/base";
import { primary } from "./PrimaryHint";

/** NewItemButton is the items page's header action: it opens the New item modal and, on success, navigates to the item. */
export function NewItemButton({ options }: { options: NewItemOptions }) {
  const router = useRouter();
  const [opened, { open, close }] = useDisclosure(false);
  const [initialWorkflow, setInitialWorkflow] = useState<string | undefined>();

  // `/?new=<workflow>` (e.g. another page's "New ticket") opens the modal with that workflow preselected, then clears the
  // query so a reload does not reopen it (ADR-0130 §3).
  useEffect(() => {
    const wanted = new URLSearchParams(window.location.search).get("new");
    if (wanted) {
      setInitialWorkflow(wanted);
      open();
      window.history.replaceState(null, "", "/");
    }
  }, [open]);

  return (
    <>
      <Button leftSection={<IconPlus size={16} />} onClick={() => open()}>
        New item
      </Button>
      <NewItemModal
        key={initialWorkflow ?? "item"}
        opened={opened}
        onClose={close}
        onCreated={(name) => router.push(`/items/${name}`)}
        options={options}
        initialWorkflow={initialWorkflow}
      />
    </>
  );
}

/** NewItemModal is the New item form: Title (required), Description, Context, a Workflow select and a Repositories
 * multiselect (ADR-0130 §3). A rejected create shows the control plane's message inline. */
function NewItemModal({
  opened,
  onClose,
  onCreated,
  options,
  initialWorkflow,
}: {
  opened: boolean;
  onClose: () => void;
  onCreated: (name: string) => void;
  options: NewItemOptions;
  initialWorkflow?: string;
}) {
  const [title, setTitle] = useState("");
  const [description, setDescription] = useState("");
  const [context, setContext] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | undefined>();
  // null = untouched: follow the manual source's defaults until the human picks something.
  const [workflowPick, setWorkflow] = useState<string | null>(null);
  const [reposPick, setRepos] = useState<string[] | null>(null);

  const preselected = initialWorkflow && options.workflows.some((w) => w.name === initialWorkflow) ? initialWorkflow : undefined;
  const workflow = workflowPick ?? preselected ?? options.defaults.workflow ?? options.workflows[0]?.name ?? null;
  const repos = reposPick ?? options.defaults.repositories ?? [];
  // "Based on" (ADR-0168 §2): the default branch, or a pull request / branch / commit of one of the item's repositories.
  const [basedOn, setBasedOn] = useState<BasedOn>("default");
  const [baseValue, setBaseValue] = useState("");
  const [baseRepoPick, setBaseRepo] = useState<string | null>(null);
  const baseRepo = baseRepoPick && repos.includes(baseRepoPick) ? baseRepoPick : repos[0];
  const [preview, setPreview] = useState<ResolvedBase | undefined>();
  const [baseError, setBaseError] = useState<string | undefined>();
  const formBase = baseFromForm(basedOn, baseValue, baseRepo);

  const check = async () => {
    setPreview(undefined);
    setBaseError(formBase.error);
    if (!formBase.base) return;
    try {
      setPreview(await previewBase(formBase.base));
    } catch (err) {
      setBaseError(err instanceof Error ? err.message : "the base could not be resolved");
    }
  };

  const submit = async () => {
    setBusy(true);
    setError(undefined);
    try {
      const item = await createWorkItem({
        title,
        description,
        context,
        workflowRef: workflow ?? undefined,
        repositoryRefs: repos,
        base: formBase.base,
      });
      onClose();
      onCreated(item.name);
    } catch (err) {
      setError(err instanceof Error ? err.message : "could not create the item");
    } finally {
      setBusy(false);
    }
  };

  return (
    <Modal opened={opened} onClose={onClose} title="New work item" size="lg">
      <Stack>
        <TextInput
          label="Title"
          placeholder="e.g. Show transcript tokens in the run viewer"
          value={title}
          onChange={(event) => setTitle(event.currentTarget.value)}
          data-autofocus
          required
        />
        <Textarea
          label="Description"
          description="Describe the intended outcome and constraints. The selected workflow controls planning and human review."
          autosize
          minRows={4}
          value={description}
          onChange={(event) => setDescription(event.currentTarget.value)}
        />
        <Textarea
          label="Additional context"
          description="Optional. What agents should know up front (environment, setup, what was already tried), so they don't have to ask."
          autosize
          minRows={2}
          value={context}
          onChange={(event) => setContext(event.currentTarget.value)}
        />
        {/* Descriptions below the inputs keep labels and inputs aligned in one row, however long the text. */}
        <SimpleGrid cols={{ base: 1, sm: 2 }} spacing="md" verticalSpacing="md">
          <Select
            label="Workflow"
            description="How agents and humans work on the item"
            inputWrapperOrder={["label", "input", "description", "error"]}
            data={options.workflows.map((w) => ({ value: w.name, label: w.name }))}
            value={workflow}
            onChange={(value) => value && setWorkflow(value)}
            allowDeselect={false}
            styles={{ description: { marginTop: 6 } }}
          />
          <MultiSelect
            label="Repositories"
            description="Code the agents research and work on"
            inputWrapperOrder={["label", "input", "description", "error"]}
            data={options.repositories.map((r) => ({ value: r.name, label: r.name }))}
            value={repos}
            onChange={setRepos}
            styles={{ description: { marginTop: 6 } }}
          />
        </SimpleGrid>
        <SimpleGrid cols={{ base: 1, sm: 3 }} spacing="md">
          <Select
            label="Based on"
            data={[
              { value: "default", label: "Default branch" },
              { value: "pullRequest", label: "Pull request #" },
              { value: "branch", label: "Branch" },
              { value: "commit", label: "Commit" },
            ]}
            value={basedOn}
            onChange={(value) => {
              setBasedOn((value as BasedOn) ?? "default");
              setPreview(undefined);
              setBaseError(undefined);
            }}
            allowDeselect={false}
          />
          {basedOn !== "default" ? (
            <>
              <TextInput
                label={basedOn === "pullRequest" ? "Number" : basedOn === "branch" ? "Branch" : "Commit SHA"}
                value={baseValue}
                onChange={(event) => {
                  setBaseValue(event.currentTarget.value);
                  setPreview(undefined);
                }}
                onBlur={check}
                error={baseError}
              />
              <Select
                label="In repository"
                data={repos.map((r) => ({ value: r, label: r }))}
                value={baseRepo ?? null}
                onChange={(value) => value && setBaseRepo(value)}
                allowDeselect={false}
              />
            </>
          ) : null}
        </SimpleGrid>
        {preview ? (
          <Alert color="teal" variant="light" data-testid="base-preview">
            {preview.title ? `${preview.title} — ` : ""}pinned at {shortSHA(preview.commit)}
          </Alert>
        ) : null}
        {error ? (
          <Alert color="red" variant="light" icon={<IconAlertTriangle size={16} />} role="alert">
            {error}
          </Alert>
        ) : null}
        <Group justify="flex-end">
          <Button variant="default" onClick={onClose}>
            Cancel
          </Button>
          <Button loading={busy} disabled={!title.trim() || !workflow || repos.length === 0 || Boolean(formBase.error)} onClick={submit} {...primary()}>
            Create
          </Button>
        </Group>
      </Stack>
    </Modal>
  );
}
