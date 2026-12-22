# Technical Disclosure Drafting

**English** | [简体中文](disclosure.zh-CN.md)

## Confirm Inputs & Patent Type First

Extract title, application scenario, prior approach & defects, core technical solution, essential technical features, optional features, effect evidence, embodiments, and existing drawings. Only follow up on gaps that materially change the technical scheme; when asked for a first draft directly, mark unresolved gaps as `[To be confirmed by inventor]` rather than fabricating details.

Default to an **Invention** disclosure when unspecified, but note differences and ask when the materials cover only physical product structure/shape or external appearance:

- **Invention**: Methods, systems, apparatuses, materials, algorithms, and technical processing steps.
- **Utility Model**: Shape, structure, or combination of a physical product (pure software/methods cannot be utility models).
- **Industrial Design**: Whole or partial product aesthetics (shape, pattern, color combination).

## Patent Mining

Structure candidate patentable points around **Technical Problem -> Essential Feature Combination -> Verifiable Technical Effect**, specifying for each:
1. Concrete technical problem solved;
2. Novel/modified technical features over conventional practice;
3. Interactive synergy among features (beyond desired functionality statements);
4. Observable or measurable technical effect;
5. Alternative embodiments and fallback protection tiers;
6. Supporting evidence and open confirmation items.

Never present bare business rules, marketing claims, or "uses AI/big data" slogans as technical innovation; algorithm proposals must anchor inputs, data structures, constraints, outputs, and coupling to concrete technical targets.

## Optional Public Prior-Art Search

Execute only when explicitly requested. Start with non-confidential Chinese/English conceptual terms, synonyms, and structural combinations, then narrow via IPC/CPC/LOC classes, prioritizing CNIPA, WIPO, EPO, Google Patents, and official databases.

For relevant documents, log publication number, title, filing/publication date, applicant, relevant claims/paragraphs, similarities, differences, and evidence URL (never treat publications post-dating the intended filing date as prior art; withhold conclusions if dates are missing). Frame findings strictly as "found / did not find within this bounded search" rather than exhaustive clearance or legal novelty conclusions.

## Disclosure Structure

- **Invention**: (1) Title & field, (2) Background & closest prior art, (3) Objective drawbacks, (4) Technical problem, (5) Full technical scheme (system modules, control/data flows, numbered steps), (6) Causal technical effects, (7) Drawing descriptions, (8) Concrete working embodiments with parameters/bounds, (9) Alternatives & fallback claim angles, (10) Inventor open questions. Mermaid blocks using explicit `S1`, `S2` step labels are helpful illustrations.
- **Utility Model**: Focus on product purpose, structural flaws, part names/numbers, spatial geometry, mechanical connections/assemblies, operating cycle, and drawing mappings (flag a Drawing Requirements Table when formal line drawings are absent).
- **Design**: Cover product name/use, whole vs partial protection, key design points, primary view, orthographic correspondences, color claims, and omitted views cleanly without inventing unseen surfaces.

## Pre-Generation Preview & Self-Check

For rich/long materials, preview working title, patent type, core problem, innovations, closest prior art (if searched), outline, and open questions first (skip preview when asked to draft straight away). Before delivery, verify consistent terminology, causal feature-to-effect backing, concrete embodiments, strict separation of essential vs optional features, matching drawing/step numbers, and clean separation of factual context from search hypotheses.
