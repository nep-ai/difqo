# ADR 0016 — Scope Chief of Staff conversation context by project

## Decision

Keep one Chief of Staff surface and one active local turn lease. Persist the
registered project ID and binding on each scoped turn. Derive both values from
a current catalog match at intake. Read recent history and inherit file-only
context only within that scope. Read the matching local profile at submission
and include it as context in the isolated Codex turn. The profile and recent
context are sent to the signed-in provider. The profile confers no permissions.

A confirmed coding proposal from a scoped turn must use the same project ID and
binding. A project needs its existing execution binding and the operator must
still confirm the proposal. Reusing a request ID across scopes returns a conflict.

## Alternatives and consequences

Reusing the general transcript would retain more history but would mix files
and operator responsibilities across projects. Provider-side sessions would
create a second source of conversation scope. Separate local histories reuse
the existing disposable runtime and local transcript. Older turns remain in
General. A changed project binding opens a new history and cannot inherit the
prior binding's turns. A single active turn remains a resource limit across
the app. Switching the view while it runs leaves the turn in its original scope.
