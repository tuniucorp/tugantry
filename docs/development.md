# Development & Testing Guide

**English** | [简体中文](zh-CN/development.md)

This guide is for developers running, modifying, and testing **TuGantry** locally from source.

## 1. Prerequisites

- **Go**: 1.26+
- **Node.js**: 24+ (with npm)
- **Python**: 3.12+ (used for invariant/doc verification scripts and Office/worker helpers)
- **Docker**: Docker Engine and Docker Compose v2

## 2. Local Development Modes (`Makefile`)

The root `Makefile` wraps local mock and hybrid containerized development stacks:

- **Mock runtime mode** (lightweight fast UI/API iteration without building runtime images):

```bash
make dev
```

- **Containerized Pi / Codex Runtime**:

```bash
make dev-pi       # Local Backend/Frontend + containerized pi-runtime + PostgreSQL
make dev-codex    # Local Backend/Frontend + containerized codex-runtime + PostgreSQL
make dev-status   # Show dev stack status
make dev-logs     # Tail dev stack logs
make dev-down     # Stop local dev stack
make dev-clean    # Stop and remove local dev volumes/containers
```

- **Share / LAN tunnel development mode**:

```bash
make dev-share
make dev-share-pi
make dev-share-down
```

Underlying orchestration scripts live in [scripts/dev-local.sh](../scripts/dev-local.sh), `docker-compose.pi.yml`, and `docker-compose.share.yml`.

## 3. Automated Tests & Verification

Run the full verification suite before committing changes:

```bash
# 1. Go Backend unit & integration tests (auth, workspaces, model routing, SSRF guard, HTTP API)
cd backend && go test ./...

# 2. Frontend TypeScript check, unit tests, and Next.js production build
cd frontend && npm ci && npm test && npm run build

# 3. Node.js Runtime unit tests
cd runtime && npm ci && npm test

# 4. Browser font & build policy tests
node --test browser/*.test.mjs

# 5. Standalone worker unit tests
make test-workers

# 6. Repository invariants, RBAC manifests, and documentation checks
python3 scripts/lint-agent-invariants.py
python3 scripts/update-doc-index.py --check
python3 -m unittest scripts/test_lint_agent_invariants.py scripts/test_update_doc_index.py
scripts/verify-vat-rbac.sh
```

## 4. Contribution Conventions

1. **Feature Branches**: Work on personal `feature/...` branches; never push directly to protected mainlines.
2. **Trust-Boundary Separation**:
   - Control-plane logic, secrets, and authorization belong in `backend/internal/`;
   - Web UI and configurable brand strings belong in `frontend/app/` and `frontend/lib/`;
   - Agent execution behavior, credential-free CLI proxies, and generic skills belong in `runtime/`;
   - Connect proprietary enterprise CLIs or internal APIs via declarative plugins ([docs/plugins.md](plugins.md)) rather than hardcoding company URLs or credentials into the core repo.
3. **Fonts & Third-Party Assets**: `browser/` installs only open-source APT font packages; never commit proprietary font binaries, plaintext API keys, or private registry hostnames.
