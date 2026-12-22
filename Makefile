.PHONY: dev dev-mobile dev-mobile-safari dev-mobile-mock dev-pi dev-codex dev-status dev-logs dev-down dev-clean dev-share dev-share-pi dev-share-codex dev-share-status dev-share-logs dev-share-down dev-share-clean backend frontend bridge test test-workers build

SHARE_DEV_ENV = DEV_SESSION_NAME=tugantry-dev-share DEV_COMPOSE_PROJECT=tugantry-share DEV_COMPOSE_FILE=docker-compose.share.yml DEV_RUNTIME_TOPOLOGY=dual DEV_FRONTEND_PORT=3100 DEV_BACKEND_PORT=8180 DEV_RUNTIME_PORT=8887 DEV_BOB_RUNTIME_PORT=9887 DEV_FILES_PORT=8181 DEV_BOB_FILES_PORT=9181 DEV_BROWSER_PORT=8895 DEV_DREAMINA_ADAPTER_PORT=8890 DEV_OCR_ADAPTER_PORT=8892 DEV_MEDIA_WORKER_PORT=8893 DEV_MARKITDOWN_WORKER_PORT=8894 DEV_CHART_WORKER_PORT=8902 DEV_XIAOHONGSHU_WORKER_PORT=8896 DEV_PUBLIC_URL=http://127.0.0.1:3100 DEV_PUBLIC_URLS=http://alice.share.tugantry.local:3100,http://bob.share.tugantry.local:3100,http://127.0.0.1:3100 DEV_MDNS_HOSTS=alice.share.tugantry.local,bob.share.tugantry.local DEV_PI_IMAGE=tugantry/pi-runtime:share DEV_BROWSER_IMAGE=tugantry/browser:share DEV_DREAMINA_ADAPTER_IMAGE=tugantry/dreamina-adapter:share DEV_OCR_ADAPTER_IMAGE=tugantry/ocr-adapter:share DEV_MEDIA_WORKER_IMAGE=tugantry/media-worker:share DEV_MARKITDOWN_WORKER_IMAGE=tugantry/markitdown-worker:share DEV_CHART_WORKER_IMAGE=tugantry/chart-worker:share DEV_XIAOHONGSHU_WORKER_IMAGE=tugantry/xiaohongshu-worker:share

dev:
	scripts/dev-local.sh start mock

dev-mobile:
	scripts/dev-local.sh start pi mobile

dev-mobile-safari:
	scripts/dev-local.sh start pi mobile-safari

dev-mobile-mock:
	scripts/dev-local.sh start mock mobile

dev-pi:
	scripts/dev-local.sh start pi

dev-codex:
	LOCAL_RUNTIME_ENGINE=codex DEV_PI_IMAGE=tugantry/codex-runtime:local scripts/dev-local.sh start pi

dev-status:
	scripts/dev-local.sh status

dev-logs:
	scripts/dev-local.sh logs

dev-down:
	scripts/dev-local.sh stop

dev-clean:
	scripts/dev-local.sh clean

dev-share:
	$(SHARE_DEV_ENV) scripts/dev-local.sh start mock

dev-share-pi:
	$(SHARE_DEV_ENV) scripts/dev-local.sh start pi

dev-share-codex:
	$(SHARE_DEV_ENV) LOCAL_RUNTIME_ENGINE=codex DEV_PI_IMAGE=tugantry/codex-runtime:share scripts/dev-local.sh start pi

dev-share-status:
	$(SHARE_DEV_ENV) scripts/dev-local.sh status

dev-share-logs:
	$(SHARE_DEV_ENV) scripts/dev-local.sh logs

dev-share-down:
	$(SHARE_DEV_ENV) scripts/dev-local.sh stop

dev-share-clean:
	$(SHARE_DEV_ENV) scripts/dev-local.sh clean

backend:
	cd backend && AUTH_MODE=dev RUNTIME_MODE=echo go run ./cmd/tugantry

frontend:
	cd frontend && npm run dev

bridge:
	cd runtime && npm run dev

test:
	scripts/verify-vat-rbac.sh
	python3 scripts/update-doc-index.py --check
	python3 scripts/lint-agent-invariants.py
	python3 -m unittest scripts/test_update_doc_index.py scripts/test_lint_agent_invariants.py scripts/test_render_plugins_manifest.py scripts/test_verify_oss_bundle.py scripts/test-gitea-release-pr.py
	node --test browser/*.test.mjs scripts/test-company-model-packaging.mjs scripts/test-worker-gateway-packaging.mjs
	cd backend && go test ./...
	cd connector/downloads-server && go test ./...
	cd frontend && npm test
	cd runtime && npm test
	$(MAKE) -C examples/enterprise-extension test
	$(MAKE) test-workers

test-workers:
	node --test \
		workers/worker-lib/*.test.mjs \
		workers/dreamina-adapter/*.test.mjs \
		workers/markitdown-worker/*.test.mjs \
		workers/media-worker/*.test.mjs \
		workers/ocr-adapter/*.test.mjs \
		workers/qichacha-worker/*.test.mjs \
		workers/gcx-worker/*.test.mjs \
		workers/video-index-worker/*.test.mjs \
		workers/xiaohongshu-worker/*.test.mjs \
		workers/wecom-worker/gateway.test.mjs \
		workers/wecom-worker/execution-failure.test.mjs \
		workers/wecom-worker/file-operation.test.mjs \
		workers/wecom-worker/manual-auth.test.mjs \
		workers/wecom-worker/stream-reply.test.mjs
	@if [ -d workers/wecom-worker/node_modules ]; then node --test workers/wecom-worker/file-delivery.test.mjs workers/wecom-worker/gateway-wire.test.mjs; else echo "skip wecom SDK tests on host (workers/wecom-worker/node_modules not installed)"; fi

build:
	cd backend && go build ./cmd/tugantry
	cd frontend && npm run build
