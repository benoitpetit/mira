# Webhooks

The webhook manager can register endpoints, queue events, sign deliveries, and
retry failures through its dead-letter queue. The application does not currently
call `WebhookManager.Trigger`, so enabling webhooks does not produce
notifications. The event names in `config.example.yaml` are placeholders; in
particular, `store.completed` has no defined payload, transaction boundary, or
deduplication semantics. Do not rely on it for storage notifications.

A production event producer needs a privacy-safe payload contract, a post-commit
boundary, and explicit delivery and idempotency guarantees.
