# Pull request milestones and labels, scope all (dry run: nothing written)

19 pull request(s) checked. Release tags: from the snapshot's checkout, not checked against the forge.

Plan digest `52a64d5e469272a4aadfe777065870050cb2610f7c929aaf90e2f6453b1c28fc` (`-apply -expect` refuses any other plan).
To write it, the repository owner starts the PR sync workflow from main with scope `all`, this digest and dry run off.

## Changes (11)

| PR | State | Milestone now | Changes | Why |
|---|---|---|---|---|
| #101 | merged | none | set milestone 0.2.0 | first released in v0.2.0-rc.2 |
| #102 | merged | 0.3.0 | set milestone 0.2.0 | first released in v0.2.0 |
| #104 | merged | none | set milestone 0.3.0 | merged on main, in no release tag; main is building 0.3.0 |
| #106 | merged | none | set milestone 0.3.0 | first released in v0.3.0-rc.1 |
| #108 | merged | 0.3.0 | remove the milestone; remove `status:in-progress` | labelled internal-tooling |
| #109 | merged | none | add `internal-tooling` | every issue it closes or references is internal-tooling: #13 (internal-tooling) |
| #201 | open | none | set milestone 0.3.0 | follows its issues: #10 (0.3.0) |
| #204 | open | 0.3.0 | set milestone 0.4.0 | follows its issues: #11 (0.4.0) |
| #205 | open | 0.4.0 | remove the milestone | its issues have no milestone: #12 (none) |
| #208 | open | 0.3.0 | remove `planning:human` | follows its issues: #10 (0.3.0) |
| #209 | open | 0.3.0 | add `internal-tooling`; remove the milestone | every issue it closes or references is internal-tooling: #13 (internal-tooling) |

## Milestone needs a decision (5)

- #110 (milestone none): its merge commit is absent from the checkout. Fix: fetch the full history and tags and rerun; if the commit no longer exists, exclude the PR in lint.json with the reason.
- #202 (milestone none): its issues target different releases: #10 (0.3.0), #11 (0.4.0). Fix: split the PR, or decide on the issues which release it belongs to; pr-sync never chooses.
- #203 (milestone none): it closes or references no issue. Fix: name its issue in the body (Closes #N or Refs #N), or label it internal-tooling.
- #206 (milestone none): its issues are in 0.2.0, which is closed: #14 (0.2.0). Fix: reference the issue that tracks the remaining work, in an open milestone.
- #207 (milestone none): its issues target different releases: #10 (0.3.0), #13 (internal-tooling). Fix: split the PR, or decide on the issues which release it belongs to; pr-sync never chooses.

## No milestone expected (2)

- #107: first released in v0.1.0, which has no milestone; none is created for it
- #105: merged into "stack-base" and not on main yet; its milestone follows when a release or main contains it
