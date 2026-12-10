package ui

// AskRunAnnotation marks a pre-ADR-0144 ask run about one run's output. Ask runs are no longer created (ADR-0144 §6);
// existing ones stay readable as history and the run inspector still groups them under the run they asked about.
const AskRunAnnotation = "factory.ai-dlc.io/ask-run"
