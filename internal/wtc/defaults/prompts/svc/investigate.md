---
id: svc.investigate
version: 1
inputs: [collection, cause, target, affected, evidence]
audience: private
---
Investigate a service problem that status observed in collection {{collection}}: {{cause}} at {{target}}, affecting {{affected}}. Evidence: {{evidence}}. Recheck the current service state and logs before acting. Report the cause and the narrowest fix; do not restart services, change tunnel exposure, log in or change accounts without the person's approval.
