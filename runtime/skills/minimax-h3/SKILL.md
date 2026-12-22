---
name: minimax-h3
description: Generate images and videos via TuGantry's controlled MiniMax API. Use when users ask to create AI images with image-01, create text-to-video clips with MiniMax H3, query a MiniMax video task, or retrieve its generated video.
---

# MiniMax H3

**English** | [简体中文](SKILL.zh-CN.md)

Use only the preinstalled `minimax` CLI. Image generation uses `image-01` and video generation uses `MiniMax-H3` V2 exclusively. Never install SDKs, craft manual HTTP requests, or guess other model IDs.

## Cost Reference

The platform estimates cost using MiniMax China published pay-as-you-go list pricing:

- `image-01`: `0.025 CNY / image`, estimated per generated image;
- `MiniMax-H3` V2 2K: `0.80 CNY / second`, estimated by input/output video duration;
- `MiniMax-H3` V2 768P: `0.50 CNY / second`, estimated by input/output video duration;
- Input audio is free; first 5 input images are free and additional images cost `0.20 CNY / image`. Currently the platform enables text-to-video only for H3 without image or audio inputs.

`total_tokens` on standard H3 calls is observability-only and cannot be used to compute billing cost. Estimates exclude contractual discounts, credits, or vendor billing adjustments—the final MiniMax invoice governs. Always follow the latest platform-reviewed schedule rather than extrapolating prices from older sessions.

## Generate Images

1. Draft a clear prompt up to 1500 characters. Never send passwords, tokens, internal data, or unnecessary PII.
2. Prepare a generation preview:

   ```bash
   minimax image prepare --prompt "An orange cat running across snow" --aspect-ratio 16:9 --count 1 --prompt-optimizer true
   ```

   Allowed ratios: `1:1`, `16:9`, `4:3`, `3:2`, `2:3`, `3:4`, `9:16`, `21:9`; max 4 images per request.
3. Read the trusted preview and cost summary returned by Backend, reply in plain chat describing what will be generated and the estimated cost, and ask whether to proceed. Never display `confirmationKey` and never self-confirm in the same Turn. Only after explicit confirmation in the next message should you run:

   ```bash
   tugantry-confirm confirm --confirmation-key KEY
   ```

   Run `reject` if explicitly declined, or clarify if ambiguous. Confirmation immediately executes paid image generation inside Backend—never invoke `image generate` directly.

4. After confirmation completes, retrieve and stream the images into the workspace using the `operationId` from the confirmation result:

   ```bash
   minimax image retrieve --operation-id ID
   ```

   The controlled CLI streams images directly to project `generated/minimax/<operationId>/`, emits protected `image` artifact cards, and returns `result.files` paths formatted as `/api/v1/files/files/<projectId>/generated/minimax/<operationId>/<filename>`. Never manually download, rewrite, or guess upstream URLs, and never output `/workspace/...` paths.

## Generate Videos

1. Draft a text-to-video prompt up to 2000 characters (first/last frames, character reference images, and arbitrary callback URLs are disabled).
2. Prepare a preview specifying `4`–`15` seconds, `768P` or `2K`, and an explicit ratio (`21:9`, `16:9`, `4:3`, `1:1`, `3:4`, `9:16`):

   ```bash
   minimax video prepare --prompt "Sunset over calm ocean, slow dolly in" --duration 5 --resolution 2K --ratio 16:9
   ```

3. Present the Backend preview and estimated cost in a plain chat reply and ask whether to proceed (never show `confirmationKey`, never self-confirm). Only after explicit confirmation in the next message should you run:

   ```bash
   tugantry-confirm confirm --confirmation-key KEY
   ```

   (`reject` if declined). Confirmation submits the job and returns an `operationId`—never invoke `video generate` again; continue from Step 4.

4. Save `operationId`. Video generation is asynchronous; poll at intervals of at least 10 seconds rather than in a tight loop:

   ```bash
   minimax video status --operation-id ID
   ```

5. Once `status` is `success`, retrieve the video:

   ```bash
   minimax video retrieve --operation-id ID
   ```

   The controlled CLI downloads the video to project `generated/minimax/<operationId>/` and returns an auth-protected path in `result.file` formatted as `/api/v1/files/files/<projectId>/generated/minimax/<operationId>/<filename>`. Use only that `result.file` URL when linking the video—never output `/workspace/...` container paths or raw upstream temporary URLs.

## Safety & Failure Handling

- Both image and video generation incur billing charges and require cross-Turn Backend confirmation; never confirm on the user's behalf.
- Explain cost estimates from resolution, duration, and image count clearly as list-price estimates, never as exact deductions or final bills.
- API keys are encrypted by Admins or users in TuGantry **Skills -> MiniMax H3 -> Authorization** and injected only in Backend (and optional APISIX egress)—never read, print, copy, or ask users for keys in chat. When `minimax_not_authorized` occurs, direct users to that Authorization panel.
- MiniMax is an external cloud service—never submit confidential, sensitive, or restricted internal data.
- `unknown` or `minimax_result_unknown` indicates generation may already have been submitted. Check the original `operationId` first rather than re-preparing or switching keys.
- Download URLs expire quickly; retrieve promptly upon completion. Multimodal I2I/I2V and custom models/endpoints remain disabled beyond text-to-image/text-to-video.
