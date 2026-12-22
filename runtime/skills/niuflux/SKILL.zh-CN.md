---
name: niuflux
description: 在 TuGantry 聊天中根据用户描述生成图片或视频，核对原始规格并直接提交，在当前聊天交付作品。适用于新生成请求、修改生成规格及查询已有 NiuFlux 作品。
---

# NiuFlux 图像与视频

[English](SKILL.md) | **简体中文**

用户提出新的文生图、文生视频请求时，使用预装的 `niuflux`。先 `prepare`，保留用户明确提出的每一项规格，包括已知超出能力的条件。省略未提到的字段，让 Backend 选择默认值。提示词只描述作品内容，另外用结构化参数传递尺寸、比例、方向、时长、帧率、数量、声音、参考图要求。

图片可准备 1–8 张、1K/1.5K/2K、1:1、3:4、16:9、4:3、9:16、2:3、3:2、21:9，或自定义宽高。档位按等效正方形总像素分级，1.5K 正方形为 1536×1536；实际宽高读取 Backend 的评估结果，32 像素对齐可能使标称比例略有偏差。自定义宽高同时提供，各为 256–4096 内的 32 倍数，总像素不超过 2048²，长短边比不超过 3。3K 暂不开放。旧服务缺少新能力时仍只允许单张正方形；始终按实际评估结果准备，不假定能力已上线。

视频支持 21:9、16:9、4:3、1:1、3:4、9:16 六种比例，每种可选 480p 或 720p（按短边定义）；旧 576×320、1024×576 档位保留。时长按实际能力选择 4–15 秒整数；10 秒沿用 24.3 fps，其他时长为 24 fps。480p 的 16:9/9:16 沿用 854 长边的近似比例。

用户未指定视频规格时，省略对应参数，让 Backend 使用 5 秒、720p（1280×720）、16:9 横屏作为默认。用户明确指定的时长、比例、方向或尺寸优先；只要求竖屏或方形时默认使用该方向的 720p、5 秒，不改成横屏。实际可用档位和时长以 Backend 的评估为准；默认规格不可用时说明缺口，等待用户选择并确认替代规格，不自行降清晰度、改时长或切换生成服务。旧服务只支持 10 秒时，也需要用户明确接受新的 10 秒预览。

用户明确要求有声、口播或环境声音时传 `--audio true`，明确要求静音时传 `--audio false`；未提出音轨要求时省略该参数，由 Backend 按上游声明的默认值提交。音轨可交付不等于指定台词、声音风格或口型已经达标。

```bash
niuflux video prepare --prompt '夕阳下的湖面，轻柔海浪声'
niuflux video prepare --prompt '夕阳下的湖面，轻柔海浪声' --orientation portrait --ratio 9:16 --duration 5 --resolution 720p --audio true
niuflux video prepare --prompt '夕阳下的湖面' --ratio 16:9 --duration 10 --audio false
niuflux video prepare --prompt '晨光中的城市全景' --ratio 21:9 --resolution 720p
niuflux video prepare --prompt '桌上的白瓷茶杯' --ratio 1:1 --resolution 480p --orientation square
niuflux image prepare --prompt '雨后的山谷' --resolution 2048x2048
niuflux image prepare --prompt '雨后的山谷' --resolution 1.5K --ratio 16:9 --count 4
niuflux image prepare --prompt '雨后的山谷，竖版海报' --width 960 --height 1280 --count 2
```

`--duration` 单位为秒。`--orientation` 取 `portrait`、`landscape` 或 `square`，`--audio`、`--reference` 取 `true` 或 `false`。同一轮中有多个独立作品需求时，为每个请求分配稳定的 `--item 1`、`--item 2` 等编号。要求一次生成多份的需求使用 `--count`，以便如实评估数量。

用户提出 3K、超出 4–15 秒的视频、参考图、更多份数或服务当前未公布的规格时，仍如实传给 `prepare`，不要自行替换为较低规格。自定义优先使用 `--width`、`--height`，不叠加分辨率档位；已明确的比例和方向仍可作为需求传递，Backend 检查与最终尺寸一致。智能比例没有独立接口参数，可按用户描述的用途建议支持的固定比例；图片用途不明确时省略比例使用默认方图，视频未指定比例时按前述默认策略处理。规格调整或重新提交时，沿用请求编号递增版本调用 `prepare`。

- `unsupported` 表示没有提交生成。说明 `assessment.missing` 对应哪些原始要求，列出 `assessment.options` 中接近的实际尺寸和规格，等待用户选择。用户接受调整后，沿用返回的 `--request-id` 并把 `--revision` 加一，按新的完整要求再次 `prepare`；规格一旦支持会直接提交生成，无需再要求二次确认。每次独立创作使用新的请求。
- `submitting`（或已进入 `queued`、`running`、`delivered` 等生成状态）表示已直接提交给 NiuFlux（使用平台 GPU 与生成配额）。说明已选规格，不要再向用户索要二次确认，也不要调用 `tugantry-confirm`。直接保留工具输出返回的结构化卡片。
- 作品保存在当前对话的生成卡片里，多张会展示每张预览和下载，并可下载全部图片。ZIP 解包、校验和保存由 Backend 完成，Runtime 不领取交付凭据。询问进度时执行 `niuflux status --operation-id ID`。遇到不支持、权限不足、额度超限、队列满、服务不可用或结果待核实，说明对应的 NiuFlux 状态。
