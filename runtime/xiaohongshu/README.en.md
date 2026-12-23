# Xiaohongshu CLI dependency lock

[简体中文](README.md) | **English**

`pyproject.toml` and `uv.lock` are copied unchanged from upstream tag `v0.6.4`, commit `368b1cf58e4c7548c82073b949577e38ed2cb39a`.

The Runtime build exports hash-pinned requirements from the lock and installs them from the Infra Nexus PyPI proxy with pip using `--require-hashes --no-deps`, then installs the fixed PyPI distribution `xiaohongshu-cli==0.6.4` without dependency resolution. No public fallback index is configured. This keeps VAT builds independent of GitHub and public PyPI while preserving the reviewed dependency graph.

When upgrading, review the upstream source and lock, replace both files together, update the fixed image version, and run the Runtime image tests before release.
