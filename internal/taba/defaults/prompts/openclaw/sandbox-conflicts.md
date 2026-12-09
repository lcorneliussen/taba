---
id: openclaw.sandbox-conflicts
version: 1
inputs: [base, paths, command]
audience: private
---
merging {{base}} stopped on conflicts in: {{paths}}. Resolve them with git as in any merge (git log --merge, git show :1:<file>, :2:, :3:), git add each, then run {{command}} catch-up --continue. Do not rebase
