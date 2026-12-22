# Plain-Language Patent Interpretation

**English** | [简体中文](reader.zh-CN.md)

Base analysis primarily on full patent text, PDFs, or verifiable official publications provided by the user. When only a publication number is given, retrieve the full text only if explicitly asked—if full text cannot be obtained, state the limitation cleanly rather than reconstructing claims or embodiments from abstracts.

## Reading Sequence

1. Verify publication number, application number, title, applicant, filing date, publication date, and legal status metadata (including source & lookup timestamp).
2. Identify patent type (Invention / Utility Model / Design) and whether the document is an unexamined publication, granted specification, or corrected text.
3. Read independent claims first, then map dependent claims' direct dependency tree and added limitations.
4. Use the specification and drawings to interpret terminology and embodiments—never import specification features automatically into claim scope.
5. Identify the technical problem, core mechanism, verifiable effects, applicability boundaries, and potential design-around directions.

## Recommended Output Structure

- One-sentence takeaway + 3–5 bullet highlights;
- Bibliographic metadata and verified sources;
- Plain-language **Problem -> Solution -> Technical Effect** narrative;
- Essential-feature breakdown of each independent claim;
- Dependent-claim tree showing added limitations per parent reference;
- Key working embodiments, parameters, and drawing references;
- Explicitly stated text limitations vs grounded inferences;
- R&D/business takeaways and questions needing patent attorney analysis.

Always re-check source text carefully for multiple dependent claims or complex dependency chains; Mermaid may clarify claim trees alongside tables/prose listing added limitations. Because legal status changes over time, verify current validity, expiration, invalidation, or ownership changes against official registries (recording lookup date) rather than judging status from a PDF cover alone.
