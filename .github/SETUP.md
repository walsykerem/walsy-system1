# CI setup controls (not automated by this PR)

This PR adds workflow YAML only. Every item below is a **repository/organization setting** and is NOT automated by this PR.

## Required in GitHub settings

- **Secret scanning + push protection**: enable for the repo, with a custom pattern matching the Evren API key format, so a token cannot be committed or pushed. CI holds no API key and makes no live System One call.
- **Branch protection on `main`**: require passing status checks, require review, disallow force pushes and deletion.
- **CODEOWNERS for `.github/workflows`**: add an owner so workflow edits require security review (add the CODEOWNERS file outside this PR).
- **Loopback-only self-hosted runner egress** (if a self-hosted runner is used): allow loopback egress only; no dashboard or SO endpoint reachable from CI. No workflow starts a service.

## Hermetic workflows

All 13 workflows in the suite are hermetic: no live System One stage runs in any of them. The two this PR touches:

| Workflow | Runner | Purpose |
| --- | --- | --- |
| `ci-go-tests.yml` (new) | `ubuntu-latest` | gofmt, vet, build, `go test`, then the same suite under `-race`. |
| `ci-evidence-freshness.yml` | `ubuntu-latest` | Fails when the cited digest, recorded app test count, or linux fixture bytes drift from this tree. Darwin identity is citation-checked only; no CI job rebuilds it. |

The deleted `audit-doc-presence.yml` and `signed-provenance-attestation-manual.yml` only ever ran on the release branch or on dispatch, so the suite carries no manual attestation step any more.

No `pull_request_target`, no `secrets:` references, no `scripts/verify.sh` stage 9, no live network and no key in CI. The hermetic scan also rejects any workflow that `go run`s an entry point naming the SO host; a loopback stub such as `scripts/relay56` passes. True signed provenance requires an org-level trusted signer configured by org admins.
