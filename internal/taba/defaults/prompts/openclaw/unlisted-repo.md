---
id: openclaw.unlisted-repo
version: 1
inputs: [project, unlisted, all, here, register, separate, elsewhere, command]
audience: private
---
taba project {{project}} does not list {{unlisted}}. Ask the person which they want:
  1. ad hoc beside the project's repositories, in this collection: {{command}} add-repo {{all}}{{here}} --ad-hoc
  2. registered in the project: {{register}}add it to .harness-repos.yml in the collection's worktree of its harness {{project}} and commit that (it is published like any repository), then {{command}} add-repo {{all}}{{here}}
  3. a collection of its own, in an ad-hoc taba project: {{separate}}{{elsewhere}}
