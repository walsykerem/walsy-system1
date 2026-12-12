# Suggestions

- Keep `RAPOR.md` static-only: no PID, no endpoint-200 claim, no live SO call narrative.
- Keep the full digest in `walsy-system1.digest.json`, never inline in the report.
- Keep M1 BLOCKED: `docs/TODO.md` pins `M1_RELEASE_APPROVAL=pending`, named owner `m16221`, and derived value `M1_RELEASE_APPROVAL_VALUE=m16221`. The value comes from local config `m1_approval_owner` and `approver`. No `RELEASE_APPROVAL` export, `m1_approval_tag`, or `m1_approval_digest` exists, so do not grant release. `release.tag` is `0.1.0-fix-9` metadata only.
