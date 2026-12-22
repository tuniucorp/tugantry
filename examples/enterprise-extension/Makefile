.PHONY: test render check-manifest check-skills kustomize-check

RENDER_SCRIPT ?= ../../scripts/render-plugins-manifest.py

test: check-manifest check-skills
	node --test workers/acme-ticket-worker/worker.test.mjs

render:
	python3 $(RENDER_SCRIPT) --src deploy/plugins.json --out deploy/k8s/plugins.json

check-manifest:
	python3 $(RENDER_SCRIPT) --src deploy/plugins.json --out deploy/k8s/plugins.json --check

check-skills:
	python3 -c 'import pathlib, re; root=pathlib.Path("skills"); fm=re.compile(r"\A---\n(.*?)\n---\n", re.S); files=sorted(root.glob("*/SKILL.md")); assert files; [None for p in files if (lambda t: (fm.match(t) or (_ for _ in ()).throw(AssertionError(p))) and re.search(r"(?m)^name:\s*\S+", t) and re.search(r"(?m)^description:\s*\S+", t))(p.read_text("utf-8"))]; print(f"skills ok: {len(files)} SKILL.md verified")'

kustomize-check: check-manifest
	kubectl kustomize deploy/k8s >/dev/null
