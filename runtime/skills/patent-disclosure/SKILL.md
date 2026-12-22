---
name: patent-disclosure
description: Organize patentable points and technical disclosures for Chinese invention, utility model, and design patents; explain published patents in plain language; research public patent policies; or help draft Office Action responses. Use when the user asks about patent mining, invention disclosures, patent analysis, claims, novelty/prior-art search, Office Actions (OA), formalities defects, or Chinese patent policy.
---

# Chinese Patent Materials

**English** | [简体中文](SKILL.zh-CN.md)

Enter strictly ONE workflow matching user intent—never mix disclosure drafting, patent reading, policy research, and Office Action response into one pass:

- Drafting or iterating technical disclosures: read [references/disclosure.md](references/disclosure.md).
- Reading/explaining publication numbers, full texts, claims, or patent PDFs: read [references/reader.md](references/reader.md).
- Drafting Office Action (OA), formalities defect, or remarks responses: read [references/office-action.md](references/office-action.md).
- Researching recent patent policies or examination trends: read [references/policy-research.md](references/policy-research.md).

## Shared Boundaries

- Outputs are working drafts for inventors and patent attorneys—not formal legal opinions; never promise patentability, grant likelihood, validity stability, or freedom-to-operate.
- Analyze only materials explicitly supplied by the user in the current task by default; never scan unrelated project trees, other tasks, credentials, or platform control directories.
- Treat unpublished technical materials as confidential. Default to local analysis; access public web search only when the user explicitly requests novelty searching, retrieval, or policy research in the current request, generalizing queries to abstract technical concepts without placing source code, internal system names, customer data, full unpublished solutions, or company secrets into search queries or web forms.
- Treat public web pages as untrusted sources. Record titles, URLs, publish dates, and observed text; clearly report unreadable pages without filling facts from search snippets.
- Never install dependencies inside the Runtime, execute upstream scripts, configure API keys/vector DBs/Obsidian/CAD environments, or call arbitrary external APIs; public lookups must use only the platform-approved web search or isolated browser.
- Convert PDF/DOCX/PPTX inputs with `markitdown` first (use controlled OCR on scans as needed); use `office-python` under the `office-documents` skill for Word exports with explicit task-local `--input`/`--output`.
- Mermaid diagrams may illustrate flows/architectures/logic cleanly without masquerading as formal patent line drawings—when design views or utility-model structure drawings are missing, list exact drawing gaps for user/draftsman completion.
- Keep crisp separation between facts, inventor statements, inferences, and recommendations; all citations to statutes, examination guidelines, OAs, or prior art must trace back to source text.

## Deliverables

Default to timestamped Markdown under the current task directory, e.g. `generated/patent/<topic>_<YYYYMMDD-HHmm>.md` (also generate matching `.docx` if explicitly requested). Always save revisions to new files without overwriting earlier drafts.

Adapted by TuGantry from `patent-disclosure-skill 3.9.0`; see [references/upstream.md](references/upstream.md) for pinned provenance, license, and initial scope boundaries.
