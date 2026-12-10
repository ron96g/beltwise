// Conventional Commits (https://www.conventionalcommits.org). Scopes name a milestone item (M41, C34, K3) or an area,
// so their case is free; long bodies (test output, ADR excerpts) are allowed.
export default {
  extends: ["@commitlint/config-conventional"],
  rules: {
    "scope-case": [0],
    "body-max-line-length": [0],
    "footer-max-line-length": [0],
  },
};
