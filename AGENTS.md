# AGENTS.md

Repository layout:
- `backend/` — Go HTTP API, auth, workspace persistence, K8s runtime coordinator, integrations (`cd backend && go test ./...`)
- `frontend/` — Next.js web UI (`cd frontend && npm test`)
- `runtime/` — Node.js Pi/Codex agent runtime, controlled CLI proxies, skills (`cd runtime && npm test`)
- `workers/` — isolated integration workers (`make test-workers`)
- `scripts/` — CI/release/lint scripts (`python3 scripts/lint-agent-invariants.py`, `scripts/verify-vat-rbac.sh`)
- `deploy/` — Kubernetes manifests

Keep changes scoped, verified with automated tests, and on a feature branch (never push directly to `develop`).
