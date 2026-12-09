# ADR 0018 — Send attention messages through the verified Slack pairing

## Decision

The opt-in official relay accepts a delivery request authenticated by the
existing pairing proof. It accepts a notice ID, goal ID, and known attention
reason. It formats a fixed plain-text message and posts to the paired operator
DM. The caller supplies neither message text nor destination. The pilot uses
the bot's existing [`chat:write` permission](https://docs.slack.dev/reference/methods/chat.postMessage/).
The operator explicitly enables delivery for the linked DM in Connections.
The local service starts at the current attention record and sends new open
records using a stable ID. It persists progress with the pairing. Opt-out
and disconnect serialize with the local send. A 202 advances progress while
showing an unconfirmed-delivery status. A failed HTTP exchange retries with
the same ID, relying on the relay's durable reservation. The local sender
backs off independently of inbound goal polling and shows a retry status
while delivery is pending. A relay with the POST route but no HEAD capability
probe must be upgraded before a local operator can enable delivery.

When the relay feature is enabled during pairing, preserve the bot token
encrypted under the existing pairing and workspace scope. Disable the route
with the relay setting and retire the pairing to remove its delivery token and
receipt metadata. Previously paired DMs require new authorization because
their setup token was discarded.

## Alternatives and consequences

Giving a local agent the bot token would expose a broader Slack credential
than its one verified DM. The relay keeps the credential on the existing
credential holder. It reserves delivery IDs before sending to prevent
duplicate Slack messages across retries and restarts. A successfully posted
notice returns 204, and a reserved notice with no confirmed result returns
202. Ambiguous delivery is never retried automatically with a new ID.
Independent new notices are limited to one per second per pairing.
The bounded provider call runs under the pairing lock to order delivery
with revocation. Slack access errors retire the pairing.
