// The Explainer port (ADR-0144 §1): answer a question in the voice of the agent that did a run, read-only, streamed.

/** What to explain: a run of an item (Rivet may name a stage/step or an artifact; resolved to the newest live run). */
export interface ExplainTarget {
  workItem: string;
  run?: string;
  stage?: string;
  step?: string;
  artifact?: string;
}

export interface ExplainRequest extends ExplainTarget {
  question: string;
  quote?: string;
  /** The previous Explanation of the conversation (same run). */
  thread?: string;
  via: "popover" | "rivet";
}

/** A started explanation: who answers, the recorded Explanation, and the streamed answer. */
export interface ExplainStream {
  explanation: string;
  run: string;
  agent: string;
  /** The answer as it streams. */
  text: AsyncIterable<string>;
  /** The full answer once recorded (rejects with the reason when answering failed). */
  done: Promise<string>;
}

export interface Explainer {
  explain(req: ExplainRequest): Promise<ExplainStream>;
}
