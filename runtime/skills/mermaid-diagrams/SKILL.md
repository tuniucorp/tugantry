---
name: mermaid-diagrams
description: Create concise Mermaid diagrams directly in TuGantry answers when a flow, sequence, lifecycle, data relationship, class relationship, or schedule is materially clearer than prose. Use for architecture flows, process maps, sequence diagrams, state machines, class diagrams, ER diagrams, and Gantt plans that should render inline in the task workspace.
---

# Mermaid Diagrams

**English** | [简体中文](SKILL.zh-CN.md)

Use a Mermaid diagram only when it makes the relationship easier to understand than a short paragraph or list. Keep the surrounding explanation useful when the diagram cannot render.

Emit the source in a fenced `mermaid` block in the final answer:

````markdown
```mermaid
flowchart LR
  A(Receive request) --> B(Prepare result)
  B --> C{Approved?}
  C -->|Yes| D(Complete)
  C -->|Revise| B
```
````

Use only these reviewed diagram families:

- `flowchart` or `graph`
- `sequenceDiagram`
- `stateDiagram` or `stateDiagram-v2`
- `classDiagram`
- `erDiagram`
- `gantt`

Prefer short labels, stable node identifiers, simple styling, and diagrams that remain readable at normal workspace width. Split a very large graph into multiple focused diagrams.

The workspace renders a fenced Mermaid block with built-in source and copy controls. Emit the diagram once; do not repeat the same source in a second code block or add a node-by-node explanation unless the user explicitly requests it. For an edit, return the updated diagram with at most one short sentence describing the change. This keeps the answer compact and avoids duplicating the diagram's source tokens.

For a short business flow, prefer a left-to-right layout, rounded process nodes, and diamond decision nodes with short branch labels. Put captions such as "Demo Flow" outside the diagram: making a caption a connected node adds a false process relationship and stretches the layout. Use the existing theme rather than emitting custom styling for each node.

When rounded steps are requested, use `A(Step)` and `B{Decision}`. `A[Step]` produces a plain rectangle, so check the node syntax before returning both the initial diagram and later edits; layout direction alone does not satisfy the shape requirement.

Do not include Mermaid frontmatter, `%%{init...}%%` directives, `click`, `callback`, `link`, HTML labels, external URLs, external images, scripts, or custom executable interactions. Do not emit Mermaid inside Thinking or tool output. If the user needs a downloadable PNG/SVG or a quantitative interactive chart, use the reviewed artifact-producing capability instead of treating Mermaid source as a file URL.
