# TODO ledger (wave 70)

Every done item must name evidence for its risk. Owner metadata is required
before an item can be marked done.

| ID | Task | Who | When | Done |
| --- | --- | --- | --- | --- |
| M1 | Release approval owner recorded | m16221 | pending | unverified: value found, env grant and build pins still required |
| M4 | Evidence storage | research | B70 | historical: B70 check pruned in fix14 (528e9c8); current evidence check: `TestRcpAppendLinksRecomputeAndRejectCorruption` |
| M5 | Ownership fields | research | B70 | historical: B70 check pruned in fix14 (528e9c8); current ledger checks: `TestTodoLedgerFrom`, `TestFinalAuditTodos` |
| Q1-Q6 | Static report corrections | research | B70 | current: `Test_w21_Q1_HeadingAndFailOpen`, `Test_w21_Q2_NoVerbatimDigest`; Q3-Q6 B70 checks pruned in fix14 (528e9c8) |

## M1 release approval guard

M1_RELEASE_APPROVAL=pending
M1_RELEASE_APPROVAL_OWNER=m16221
M1_RELEASE_APPROVAL_VALUE=m16221
M1_RELEASE_APPROVAL_SOURCE=config:m1_approval_owner
M1_RELEASE_APPROVAL_RULE=blocked_until_named_owner_exports_value_and_build_pins_match

Machine check, repo-local only, not read by release gate:
`grep -q '^M1_RELEASE_APPROVAL=pending$' docs/TODO.md && grep -q '^M1_RELEASE_APPROVAL_OWNER=m16221$' docs/TODO.md && grep -q '^M1_RELEASE_APPROVAL_VALUE=m16221$' docs/TODO.md`

`RELEASE_APPROVAL` is not exported. Value `m16221` is derived from local config `m1_approval_owner` and `approver`, which the release gate compares against the env owner. M1 stays BLOCKED until the named owner exports the value, config names the exact `m1_approval_tag` and `m1_approval_digest`, and the opt-in release gate passes. Never mark it done or grant release from a test fixture.
