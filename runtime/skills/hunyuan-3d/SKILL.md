---
name: hunyuan-3d
description: Generate 3D models via Tencent Hunyuan 3D from text descriptions or images in the current task. Use only when the user explicitly requests generating, creating, or converting a 3D model or asset; do not invoke for ordinary images, OCR, designs, or video tasks.
---

# Hunyuan 3D

**English** | [简体中文](SKILL.zh-CN.md)

Use only the preinstalled `hunyuan-3d` CLI. Credentials reside strictly in Backend (and optional APISIX egress)—never install SDKs, make direct Tencent Cloud HTTP calls, inspect keys, or invoke disabled rigging/UV/animation/splitting endpoints.

## Workflow

1. Prepare a Pro generation request based on user intent (the platform uses Tencent Hunyuan 3D's OpenAI-compatible Pro endpoint; Rapid mode is disabled):

   ```bash
   hunyuan-3d prepare --prompt "A cartoon calf wearing a travel hat and holding a map" --mode pro
   hunyuan-3d prepare --image ./cow.png --mode pro --model 3.1 --generate-type Normal --pbr
   ```

   Provide either `--prompt` or `--image` (not both). Input images must be PNG/JPEG files inside the current task directory; never send confidential screenshots, employee identity info, or credentials.

2. Present the Backend preview and billing warning in a plain chat reply describing the content and parameters, and ask the user directly whether to proceed. Never display `confirmationKey` and never self-confirm in the same Turn.

3. Only after the user explicitly confirms in the next message should you run once:

   ```bash
   tugantry-confirm confirm --confirmation-key KEY
   ```

   Run `reject` if declined, or clarify if ambiguous. Confirmation returns `operationId`.

4. Save `operationId`. Generation runs asynchronously; wait briefly before querying rather than re-submitting:

   ```bash
   hunyuan-3d status --operation-id ID
   ```

5. Immediately retrieve deliverables once status succeeds (Tencent temporary jobs and download URLs expire in 24 hours):

   ```bash
   hunyuan-3d retrieve --operation-id ID
   ```

   Complete artifacts include OBJ (ZIP), GLB, and preview image(s). Tencent returns preview thumbnails in `previewImageUrl` pointing to temporary COS URLs; `retrieve` saves all model files and deduplicated preview images together under `generated/hunyuan-3d/<operationId>/` before expiry, returning both `file` artifacts and `image` artifacts.

   Reference the same-origin model file and preview image URLs returned by the CLI in your final answer—never print temporary Tencent/COS URLs, `/workspace` paths, job IDs, or credentials. If `retrieve` omits a preview image artifact, state clearly that deliverables are incomplete rather than claiming full persistence.

## Constraints

- Pro supports `--model 3.0|3.1`, `--generate-type Normal|Geometry|Sketch`, and `--face-count 3000..1500000` (`3.1` does not support `LowPoly`).
- Omitting format yields default assets (OBJ ZIP + GLB + preview image); explicit formats allow `STL`, `USDZ`, and `FBX`.
- Always check for all three categories (OBJ ZIP, GLB, preview image)—preview thumbnails are durable deliverables, not optional text.
- On `unknown` / `hunyuan_3d_result_unknown`, never auto-retry or re-submit with modified parameters; report and ask an admin to verify.
- On `hunyuan_3d_not_authorized`, direct the user to TuGantry **Skills -> Hunyuan 3D -> Authorization** to configure an Admin default or personal API key without asking for keys in chat.
- Never widen scope on query failure or trigger duplicate charges on generation failure.
