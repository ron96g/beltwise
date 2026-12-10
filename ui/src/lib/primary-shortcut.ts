// Ctrl+Enter (Cmd+Enter on macOS) triggers the primary action of the focused form, dialog or popover — one convention,
// one listener: a container is a primary scope (`data-primary-scope`, or any `role="dialog"`), its primary button is
// marked `data-primary-action`. The shortcut only acts inside the scope that holds focus, never on a disabled button.
// A form whose primary opens a confirm dialog naturally needs a second Ctrl+Enter: the dialog takes focus, and its own
// primary is the confirm.

const SCOPE = '[data-primary-scope], [role="dialog"]';

export function isPrimaryShortcut(e: Pick<KeyboardEvent, "key" | "ctrlKey" | "metaKey" | "altKey" | "shiftKey">): boolean {
  return e.key === "Enter" && (e.ctrlKey || e.metaKey) && !e.altKey && !e.shiftKey;
}

/** primaryButton finds the focused scope's own primary button (not one of a nested scope), or null. */
export function primaryButton(active: Element | null): HTMLElement | null {
  const scope = active?.closest(SCOPE);
  if (!scope) return null;
  for (const el of scope.querySelectorAll<HTMLElement>("[data-primary-action]")) {
    if (el.closest(SCOPE) === scope) return el;
  }
  return null;
}

function isDisabled(el: HTMLElement): boolean {
  return (el as HTMLButtonElement).disabled === true || el.getAttribute("aria-disabled") === "true" || el.hasAttribute("data-disabled") ||
    el.hasAttribute("data-loading");
}

/** onPrimaryShortcut handles one keydown; returns whether it consumed the key. */
export function onPrimaryShortcut(e: KeyboardEvent, doc: Document = document): boolean {
  if (!isPrimaryShortcut(e)) return false;
  const button = primaryButton(doc.activeElement);
  if (!button) return false;
  e.preventDefault();
  e.stopPropagation();
  if (!isDisabled(button)) button.click();
  return true;
}

/** installPrimaryShortcut adds the one capture-phase listener; returns its removal. */
export function installPrimaryShortcut(doc: Document = document): () => void {
  const listener = (e: KeyboardEvent) => void onPrimaryShortcut(e, doc);
  doc.addEventListener("keydown", listener, true);
  return () => doc.removeEventListener("keydown", listener, true);
}

/** The shortcut's label on this platform. */
export function primaryShortcutLabel(platform = typeof navigator !== "undefined" ? navigator.platform : ""): string {
  return /Mac|iPhone|iPad/.test(platform) ? "⌘+Enter" : "Ctrl+Enter";
}
