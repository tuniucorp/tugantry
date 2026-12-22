---
name: niuflux
description: Generate images and videos in TuGantry chat from user prompts, verify exact specifications with Backend, submit immediately once supported, and deliver assets directly in the conversation. Use for new generation requests, spec revisions, and status queries for NiuFlux assets.
---

# NiuFlux Image & Video

**English** | [简体中文](SKILL.zh-CN.md)

Use the preinstalled `niuflux` CLI for text-to-image and text-to-video requests. Always call `prepare` first while preserving every specification explicitly requested by the user (even if expected to be unsupported by a backend tier) and omitting unrequested options so Backend supplies defaults. Keep `--prompt` strictly descriptive of visual/audio content; pass dimensions, aspect ratio, orientation, duration, FPS, count, audio, and reference flags via structured arguments.

Images support `1`–`8` count, `1K` / `1.5K` / `2K` tiers (tiered by equivalent square pixels, e.g., `1.5K` ≈ `1536×1536`; dimensions align to 32 px), aspect ratios (`1:1`, `3:4`, `16:9`, `4:3`, `9:16`, `2:3`, `3:2`, `21:9`), or explicit `--width` and `--height` (multiples of 32 between `256` and `4096`, total pixels ≤ `2048²`, aspect ratio ≤ `3`). `3K` is not yet enabled; older endpoints may allow only a single square image—always rely on Backend assessment rather than assuming tier availability.

Videos support `21:9`, `16:9`, `4:3`, `1:1`, `3:4`, `9:16` across `480p` or `720p` (measured on short edge, plus legacy `576×320` and `1024×576`) and `4`–`15` second durations (`24.3` fps at `10s`, `24` fps otherwise; `480p` `16:9`/`9:16` uses `854` long-edge approximation).

When the user omits video settings, omit those flags so Backend defaults to `5`s, `720p` (`1280×720`), landscape `16:9`. User-specified duration, aspect ratio, orientation, or dimensions take precedence (e.g., requesting "portrait" defaults to portrait `720p` `5s`, never landscape). Never silently downgrade resolution, duration, or switch services if defaults are rejected—report the gap and let the user choose an alternative returned by Backend.

Pass `--audio true` when sound/voiceover/ambient audio is explicitly requested, `--audio false` when explicitly muted, and omit otherwise so Backend applies the upstream default (note that an audio track does not guarantee lip-sync accuracy or specific spoken phrasing).

```bash
niuflux video prepare --prompt 'Lakeside sunset with gentle ripples'
niuflux video prepare --prompt 'Lakeside sunset with gentle ripples' --orientation portrait --ratio 9:16 --duration 5 --resolution 720p --audio true
niuflux video prepare --prompt 'Lakeside sunset' --ratio 16:9 --duration 10 --audio false
niuflux video prepare --prompt 'Panoramic morning cityscape' --ratio 21:9 --resolution 720p
niuflux video prepare --prompt 'White porcelain teacup on a wooden table' --ratio 1:1 --resolution 480p --orientation square
niuflux image prepare --prompt 'Misty mountain valley after rain' --resolution 2048x2048
niuflux image prepare --prompt 'Misty mountain valley after rain' --resolution 1.5K --ratio 16:9 --count 4
niuflux image prepare --prompt 'Vertical poster of a misty valley' --width 960 --height 1280 --count 2
```

Use `--item 1`, `--item 2`, etc. to isolate multiple distinct creations in one Turn, and use `--count` for multi-image variations of one item. When revising specifications, reuse the returned `--request-id` and increment `--revision`.

- `unsupported`: Nothing was submitted. Explain which requirements failed (`assessment.missing`), list the closest supported options (`assessment.options`), and wait for the user's choice before incrementing `--revision` on `--request-id`. Once valid specs are supplied, `prepare` submits automatically without asking for secondary confirmation.
- `submitting` (`queued` / `running` / `delivered`): Already submitted directly to NiuFlux! Summarize chosen specs cleanly without asking for secondary confirmation or calling `tugantry-confirm`, and let the returned structured card display directly.
- Deliverables appear as chat cards with per-image previews and zip download handled safely by Backend without exposing credentials to the Runtime. Poll progress only when requested via `niuflux status --operation-id ID` and surface exact status codes on errors/quotas/unavailability.
