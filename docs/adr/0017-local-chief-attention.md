# ADR 0017 — Record Chief of Staff attention in the local service

## Decision

The installed service reconciles the current attempt and review state for
confirmed Chief of Staff coding runs, even when the browser is closed. It stores
one record per attempt and reason in the same PostgreSQL database. Each update
resolves obsolete reasons and preserves the ID of existing records.
`GET /chief/attention` returns open records with the task, project, and milestone
needed to find the evidence. Task attempt and approval state remains authoritative.

## Alternatives and consequences

Browser alerts cover an open tab. They cannot see a worker lease expire when
the tab is closed. Attaching a hook to worker completion would also miss lease
expiry. Periodic reconciliation reads the authoritative state and catches
expiry without extending worker or approval transactions. It reports persistent
states on the next successful pass and can miss a state that starts and
resolves entirely between passes. Concurrent service instances serialize
reconciliation in PostgreSQL. The ledger avoids storing evidence or task
output again. External delivery and its receipt tracking are separate changes.
