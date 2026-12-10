/** mermaidFence wraps a diagram's source in its Markdown fences, so a copied diagram pastes back as a Mermaid block. */
export function mermaidFence(code: string): string {
  return "```mermaid\n" + code.replace(/\n+$/, "") + "\n```\n";
}
