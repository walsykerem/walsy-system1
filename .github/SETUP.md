# CI setup controls (not automated by this PR)

This PR adds workflow YAML only. Every item below is a **repository/organization setting** and is NOT automated by this PR.

## Required in GitHub settings

- **Secret scanning + push protection**: enable for the repo, with a custom pattern matching the Evren API key format, so a token cannot be committed or pushed. CI holds no API key and makes no live System One call.
- **Branch protection on `main`**: require passing status checks, require review, disallow force pushes and deletion.
- **Environment approval**: gate `ci-so-protected-dispatch.yml` behind an environment with required reviewers. Only an authorized human approves; the workflow holds no signing key and publishes nothing.
- **CODEOWNERS for `.github/workflows`**: add an owner so workflow edits require security review (add the CODEOWNERS file outside this PR).
- **Loopback-only self-hosted runner egress** (if a self-hosted runner is used): allow loopback egress only; no dashboard or SO endpoint reachable from CI. No workflow starts a service.

## Hermetic workflows

All 14 workflows in the suite are hermetic: no live System One stage runs in any of them. The two this PR touches:

| Workflow | Runner | Purpose |
| --- | --- | --- |
| `ci-go-tests.yml` (new) | `ubuntu-latest` | gofmt, vet, build, `go test`, then the same suite under `-race`. |
| `ci-evidence-freshness.yml` | `ubuntu-latest` | Fails when the cited digest or recorded app test count drifts from this tree. |

The deleted `audit-doc-presence.yml` and `signed-provenance-attestation-manual.yml` only ever ran on the release branch or on dispatch, so the suite carries no manual attestation step any more.

No `pull_request_target`, no `secrets:` references, no `scripts/verify.sh` stage 9, no live network and no key in CI. True signed provenance requires an org-level trusted signer configured by org admins.
