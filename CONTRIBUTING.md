# Contributing to BELTWISE

Thank you for helping the factory grow. Contributions of code, documentation, examples, bug reports, and workflow ideas
are welcome.

By contributing, you agree that your work is licensed under [Apache-2.0](LICENSE) and that you will follow the
[Code of Conduct](CODE_OF_CONDUCT.md).

## Start with the right change

- **Bug:** open an issue with the BELTWISE version, what you expected, what happened, and the smallest reproduction.
  Remove tokens, private repository names, and proprietary source from logs.
- **Feature or workflow idea:** open an issue describing the user problem and the desired outcome before implementing a
  large change.
- **Documentation:** keep the public guide focused on user tasks. Put engineering rationale and implementation detail
  in the contributor documentation, not in `docs/guide/` or the agent bundles.
- **Security:** do not open a public issue. Use [private vulnerability reporting](SECURITY.md).

## Set up a development environment

You need Go, Node.js 22+, Python 3 with PyYAML, kubectl, and Docker. Use kind for an isolated local cluster; never run
an end-to-end test against a production context.

```bash
git clone https://github.com/ron96g/beltwise.git
cd beltwise

# Control plane checks.
make -C controlplane manifests generate build vet test

# Data plane checks.
cd dataplane
npm ci
npx tsc --noEmit
node --test

# Console checks.
cd ../ui
npm ci
npx tsc --noEmit
node --test
```

For a local installation of the published release, use [`./install.sh`](docs/guide/getting-started.md). It creates an
isolated kind cluster from the published GHCR images (no git clone or local build needed) and uses only the generic
resources in `examples/quickstart/`. Personal installation definitions belong in a separate manifests repository, not
in a pull request.

To try an **unreleased** change end to end, build and deploy from your checkout instead:
`make -C controlplane kind-cluster && make -C controlplane kind-up` (then apply `examples/quickstart/` as above). This
is what `./install.sh` itself did before images were published (ADR-0219).

## Make a focused change

1. Create a branch from the current development branch.
2. Keep the change small and preserve the existing public contracts unless the change explicitly proposes a new one.
3. Add or update tests for behavior you change. Update documentation and examples when user-facing behavior changes.
4. Format and validate your work:

   ```bash
   make -C controlplane fmt-yaml lint-yaml
   /usr/bin/python3 tools/docs/gen.py
   /usr/bin/python3 tools/docs/gen.py --check
   /usr/bin/python3 tools/acceptance.py --check
   git diff --check
   ```

   Use `python3` rather than `/usr/bin/python3` if that is how your environment provides PyYAML.

5. Write [Conventional Commits](https://www.conventionalcommits.org) (`feat(M41): …`, `fix: …`, `docs: …`); run
   `npm install` at the repository root once to install the commit-msg hook. CI checks commits and pull request
   titles, and semantic-release versions `main` (and `next` as prereleases) from them (ADR-0217).
6. Commit only intentional changes. Never commit `.env` files, credentials, private manifests, generated workspaces, or
   runtime data.
7. Open a pull request explaining the user-visible result, the implementation, and the checks you ran.

The binding engineering conventions are in [`AGENTS.md`](AGENTS.md). Generated CRDs, RBAC, deep-copy code, and other
generated files must be regenerated with their owning tools rather than edited by hand.

## Documentation and the website

Public documentation lives in `docs/guide/`. Build the website locally with:

```bash
make docs
make docs-serve
```

Regenerate the agent-readable index after adding, removing, or retitling a guide page. The public navigation and
`llms.txt` deliberately exclude ADRs, architecture notes, acceptance criteria, and milestone history.

## Review expectations

A maintainer may ask for a smaller scope, clearer documentation, or additional proof. Please be responsive and kind.
The best pull request is easy for a user to understand and easy for a maintainer to verify.
