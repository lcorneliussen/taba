---
id: openclaw.action-catch-up
version: 1
inputs: [command]
audience: private
---
Merge the destination branch into this session's worktree ({{command}} catch-up; in a worker's worktree, the task's branch), or with payload.from another branch of the repository, a sub-session's ({{command}} catch-up --from). Never rebases, never pushes.
