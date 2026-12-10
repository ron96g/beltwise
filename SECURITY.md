# Security policy

## Report a vulnerability

Please do not disclose a suspected vulnerability in a public issue, pull request, discussion, or agent prompt.

Use GitHub's private advisory form:
**[Report a vulnerability in BELTWISE](https://github.com/ron96g/beltwise/security/advisories/new)**.

Include the affected revision or release, the impact, a minimal reproduction, and any suggested mitigation. Remove real
credentials and private source code from the report. You should receive an acknowledgement as maintainers review the
report; please allow reasonable time for a fix before public disclosure.

## Supported versions

BELTWISE is under active development. Security fixes are applied to the current development branch and included in
subsequent releases. No long-term maintenance branches are currently promised.

## Safe local evaluation

Use an isolated kind cluster and non-production credentials when evaluating BELTWISE. Do not point an experimental
installation at a production Kubernetes context or give its agents a broadly scoped forge token.
