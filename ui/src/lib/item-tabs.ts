// The item detail's tabs (ADR-0190 §1), kept in the URL's `?tab=` so a tab survives a reload and is linkable.

export const ITEM_TABS = [
  { id: "overview", label: "Overview" },
  { id: "plan", label: "Plan & Design" },
  { id: "implementation", label: "Implementation & checks" },
  { id: "activity", label: "Activity" },
] as const;

export type ItemTab = (typeof ITEM_TABS)[number]["id"];

/** parseTab reads a `?tab=` value; anything unknown is the overview. */
export function parseTab(value: string | null | undefined): ItemTab {
  return ITEM_TABS.some((t) => t.id === value) ? (value as ItemTab) : "overview";
}

/** tabHref is the current URL with `tab` set (the overview drops the parameter). */
export function tabHref(href: string, tab: ItemTab): string {
  const url = new URL(href);
  if (tab === "overview") url.searchParams.delete("tab");
  else url.searchParams.set("tab", tab);
  return url.pathname + url.search + url.hash;
}
