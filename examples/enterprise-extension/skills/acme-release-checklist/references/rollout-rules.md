# Acme Production Rollout Rules

- Standard production releases run Tuesday–Thursday between `10:00` and `16:00` local time.
- Every release summary must include:
  - Target image tag (`vX.Y.Z` or immutable commit SHA — avoid `:latest` for production rollbacks).
  - Pre-flight check result (`make test`, `kubectl kustomize` diff).
  - On-call owner and rollback target revision (`kubectl rollout undo`).
- Never paste API keys, database URLs, or Kubernetes Secret values into release tickets.
