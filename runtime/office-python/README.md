# Runtime Office Python Dependencies

**English** | [简体中文](README.zh-CN.md)

The Agent Runtime installs pinned `python-docx`, `python-pptx`, `openpyxl`, and their transitive dependencies with package hashes verified. Regenerate the lock file only when intentionally upgrading dependencies:

```bash
uv pip compile --generate-hashes --python-version 3.12 --universal \
  runtime/office-python/requirements.in \
  --output-file runtime/office-python/requirements.lock
```

## `openpyxl` Pivot Cache Patch

`patch_openpyxl.py` is applied only during Pi/Codex base image builds. Version 1 added an instance cache on `WorkbookParser.pivot_caches` for pinned `openpyxl 3.1.5` so a shared pivot cache inside one workbook is not parsed repeatedly per worksheet; invalidating when re-parsed and never persisting partial failures. Workbooks and processes remain isolated.

Version 2 (`tugantry-pivot-record-stream-v2`) retains the instance cache while preventing large pivot XML trees and millions of field objects from remaining resident at once:

- Streams `get_rel(..., cls=RecordList)` ZIP members row-by-row, calling the original `Record.from_tree` validator per row so invalid XML still fails on load; other relationship types keep default behavior.
- Stores validated raw row XML and frees field objects and row XML trees immediately. Accessing `record._fields` lazily materializes and caches a normal mutable list using the original converter; field edits, whole replacements, and row-list mutations preserve native types.
- Saves unexpanded records by converting and serializing row-by-row temporarily rather than materializing all fields in memory. Raw row XML is preserved instead of pre-canonicalizing so float/date serialization never shifts on untouched rows.
- Explicitly disables entity resolution and network access when using `lxml`; record sections with DTD declarations retain native field objects rather than re-parsing isolated rows. Standard-library XML backends preserve existing behavior.

This patch never monkey-patches `load_workbook`, forces `read_only`, strips pivot caches, installs import hooks, or alters user scripts. Direct Python calls, `from openpyxl import load_workbook`, and `office-python -I` share the same patched site-packages; separate user virtualenvs are outside its scope.

Before modifying any file, `patch_openpyxl.py` verifies `openpyxl 3.1.5`, installed `RECORD` metadata, and the SHA-256 digests of three source files, accepting only these exact transitions:

| Source File | Original SHA-256 | Patched v2 SHA-256 |
| --- | --- | --- |
| `reader/workbook.py` | `e30d0b455eea34d1870e761dd7dcd48169c93845fcb478e6def964c70965cefe` | `3ab1ad7e8a4d31f32c5a00e10597714d2ebee426f4adcd4bed39c91633541365` |
| `packaging/relationship.py` | `8cb86f16f0d56414536535e8911aebb0488b23d0a6165ba5846cc0fce60a3344` | `2d886ce8c1aef4ecdad6939f12b71af0a2f1b3472a396add8af42e6a2b74fa39` |
| `pivot/record.py` | `738e5fb7562c3c05519de31587f5af510d6766df51250fe3a2c46ea252b1dea1` | `4acc3a3160ff4147e9cacb8901a86ce1591ea9002ea96940af0667f61b59ab38` |

The patch updates all three `RECORD` entries and writes `openpyxl-3.1.5.dist-info/tugantry-pivot-cache-patch.json`. Package version stays `3.1.5` (platform maintenance patch). Idempotent re-runs check patch ID, upstream version, all three SHA-256 digests, and `RECORD` entries and fail the build on mismatch. Builds always apply v2 fresh from the locked upstream wheel.

Note that v2's `reader/workbook.py` digest matches v1, so verification must inspect both the patch ID and all three source digests rather than `openpyxl.__version__` alone. Also note that tables sharing the same `cacheId` inside one workbook share the cached object (direct private mutations to `_pivots[].cache` become visible across those sheets), and unexpanded records store `_fields_xml` in `__dict__` until `record._fields` is accessed.

## Verification

PPTX PDF export and preview use `office-python render`. Run Linux container integration gates directly against built runtime images (unit tests skip image-level gates when skipped locally):

```bash
python3 runtime/test/pptx_inspect_test.py
node --test runtime/test/office-render.test.mjs
sh scripts/verify-office-render-image.sh <local-image-ref>
```

Image verification runs under strict constraints (1 GiB/2 GiB memory, 2 CPUs, non-root, read-only rootfs, `no-new-privileges`, capabilities dropped) across real conversions, isolation checks, and 3-way concurrency.

Run the `openpyxl` patch verification suite inside an environment with the patched site-packages installed:

```bash
python3 runtime/office-python/smoke_test.py
python3 runtime/test/openpyxl_pivot_cache_test.py
python3 runtime/test/openpyxl_record_stream_test.py
python3 runtime/test/openpyxl_compatibility_test.py
node --test runtime/test/office-python.test.mjs runtime/test/office-worker-image.test.mjs
```

Pass `--report <local-json-path>` to the compatibility matrix to diff 23 scenarios (`read_only`, `data_only`, in-memory buffers, formula caches, rich text, external link metadata, macro metadata with inert bytes, chart sheets, round-trip edits, invalid inputs) between unpatched and patched builds.

Upstream `openpyxl 3.1.5` itself swaps target relationship numbers when re-saving workbooks with multiple distinct pivot caches (`tugantry` leaves writer behavior untouched; both unpatched and patched versions reproduce upstream's writer behavior). Standard saves also drop Excel extensions not supported by upstream `openpyxl`.

## PPTX Render Privilege Boundary

`render` and `run` inherit Runtime workspace file permissions without requiring Landlock. Subprocesses run with a stripped environment, isolated Profile/`HOME`/`TMPDIR`, `no_new_privs`, syscall guards blocking raw socket/process memory access, timeout cancellation, and parent-death cleanup (failing closed if confinement setup fails). Self-checks verify current C source files and copied native helpers against `/usr/local/share/tugantry/native-helper-{sources,binaries}.sha256` during image builds.
