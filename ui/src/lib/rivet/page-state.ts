// The item view's live selection and its navigation handles (ADR-0142 §2/§5), shared with the assistant without
// coupling the components: the item view publishes what is selected and registers how to select something; the page
// context reads the former, the WebMCP navigation tools call the latter. Module state — one console per tab.

export interface PageSelection {
  item?: string;
  phase?: string;
  stage?: string;
  run?: string;
  /** The item detail's tab (ADR-0190 §1). */
  tab?: string;
}

export interface PageNavigator {
  selectPhase: (phase: string) => boolean;
  openStage: (stage: string) => boolean;
  openRun: (run: string) => boolean;
  /** Select a tab of the item detail (ADR-0190 §1). */
  selectTab?: (tab: string) => boolean;
}

let selection: PageSelection = {};
let navigator: PageNavigator | null = null;

export function setPageSelection(next: PageSelection): void {
  selection = { ...next };
}

export function pageSelection(): PageSelection {
  return selection;
}

/** registerNavigator installs the item view's handles; the returned function removes them (on unmount). */
export function registerNavigator(nav: PageNavigator): () => void {
  navigator = nav;
  return () => {
    if (navigator === nav) navigator = null;
    selection = {};
  };
}

export function pageNavigator(): PageNavigator | null {
  return navigator;
}

/** An explain thread handed from the popover to Rivet (ADR-0144 §4). */
export interface ExplainHandoff {
  item: string;
  run: string;
  agent: string;
  explanation: string;
  quote?: string;
  question: string;
  answer: string;
}

export const CONTINUE_IN_RIVET_EVENT = "factory:continue-in-rivet";
let handoff: ExplainHandoff | null = null;

/** continueInRivet opens the chat on an explain thread; the next turns carry it in the page context. */
export function continueInRivet(h: ExplainHandoff): void {
  handoff = h;
  window.dispatchEvent(new CustomEvent(CONTINUE_IN_RIVET_EVENT, { detail: h }));
}

export function explainHandoff(): ExplainHandoff | null {
  return handoff;
}

/** scrollToText scrolls the first rendered passage containing the text into view (a drafted note's quote). */
export function scrollToText(text: string, root: ParentNode = document): boolean {
  const needle = text.replace(/\s+/g, " ").trim().slice(0, 40);
  if (!needle) return false;
  const scopes = root.querySelectorAll("[data-annotatable]");
  for (const scope of Array.from(scopes.length ? scopes : [document.body])) {
    const walker = document.createTreeWalker(scope, NodeFilter.SHOW_TEXT);
    for (let n = walker.nextNode(); n; n = walker.nextNode()) {
      if ((n.textContent ?? "").replace(/\s+/g, " ").includes(needle)) {
        n.parentElement?.scrollIntoView({ block: "center", behavior: "smooth" });
        return true;
      }
    }
  }
  return false;
}

/** showQuote opens the stage holding a note and scrolls to its passage (ADR-0148 "Show in page"). */
export function showQuote(stage: string, quote: string): boolean {
  const opened = pageNavigator()?.openStage(stage) ?? false;
  setTimeout(() => scrollToText(quote), 400);
  return opened;
}
