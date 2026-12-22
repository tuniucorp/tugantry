---
name: office-documents
description: 通过 TuGantry Runtime 预装的本地 Python 环境创建或编辑 DOCX、PPTX、XLSX 文件，并将 PPTX 转为普通 PDF 和逐页 PNG 预览。Use when the user asks to create, update, format, inspect, render, or transform Microsoft Word, PowerPoint, or Excel files.
---

# Office 文档编辑

[English](SKILL.md) | **简体中文**

在当前任务目录编写普通 Python 脚本，再通过预装的 `office-python` 执行。命令在当前 Runtime 内使用 Python 3.12 执行，不调用远程 Worker。也可以直接使用 `python3` 调试、生成或回读文档。

## 工作流

1. 把脚本写在当前任务目录内，例如 `build_report.py`。
2. 显式声明脚本读取的每个已有文件和需要校验的每个输出文件：

```bash
office-python run build_report.py \
  --input source.docx \
  --input data.xlsx \
  --output report.docx \
  --output summary.xlsx \
  -- --title "月度报告"
```

3. `--` 后面的参数原样传给脚本。工作目录就是当前任务目录；输出父目录需预先创建。命令流式显示 stdout/stderr，保留 Python 退出码，不自动重试。Python 使用 `-I`，若需同目录模块，脚本显式加入自己的目录。
4. 执行完成后检查所有输出文件存在且格式正确，使用现有 `project-files` 产物发布流程交付，不要只在回答里声称生成成功。

## PPTX 转 PDF 与预览

完成可编辑的 PPTX 后，需要普通 PDF 或逐页预览时使用固定入口：

```bash
office-python render --input "课件.pptx" --output-dir "课件预览" --preview
```

- 输入是当前任务内的相对 `.pptx` 路径，文件不超过 32 MiB、ZIP 展开不超过 128 MiB；输出父目录需已存在，输出目录必须是新的，不覆盖已有目录。宏、OLE、外部图片等活动或外部资源会被拒绝，普通网页超链接可保留。
- 命令始终生成普通 `slides.pdf`；`--preview` 额外生成每个可见页面的 PNG，最长边 1600 像素。备注和隐藏页不导出，原 PPTX 保留。需要带备注讲义时，先说明当前固定入口不提供该格式。
- 整次转换最多 120 秒；工具调用应允许超过 120 秒的等待和取消清理。不要把“命令仍在执行”当作已成功，也不要重复启动同一次转换。成功标准是退出码 0 和最终 JSON，JSON 中包含相对 PDF 路径、页数及预览路径；检查预览后通过 `project-files` 发布原 PPTX、PDF 和所需图片。
- `office_render_dependency_missing` 表示当前镜像缺少组件；`office_render_sandbox_unavailable` 表示转换进程防护无法建立。停止转换并报告具体缺口；旧环境可通过设置中的“检查运行环境更新”加载平台已发布镜像，仍需遵守空闲更新条件。更新后仍失败时交由平台排查。不要用旧 Landlock helper 的 `--check` 代替实际转换验收。
- 转换失败保留原 PPTX，并说明已完成与未完成的产物。不得在线安装 Impress、解包便携 `.deb`、安装替代渲染库、关闭隔离或反复更换源下载；不要临时拼装另一套渲染器。

## XLSX 单元格值分析

仅为分析、统计或抽样读取已有 XLSX 的单元格值时，使用只读模式并逐行处理。普通 `load_workbook` 会加载工作簿结构和透视缓存，压缩文件很小也可能耗尽内存；只取前几行不能降低加载阶段的峰值。

```python
import openpyxl

wb = openpyxl.load_workbook("source.xlsx", read_only=True, data_only=True)
try:
    ws = wb["数据明细"]  # 按实际工作表名选择
    for row in ws.iter_rows(values_only=True):
        # 汇总或抽样在这里逐行处理，不先收集整表。
        pass
finally:
    wb.close()
```

- `data_only=True` 读取文件中已有的公式缓存值，不计算公式，也不代表只读；需要公式文本时使用 `data_only=False`。缓存缺失或过期应说明，不得把缺失值当作零或声称已经重新计算。
- 只读模式用于单元格值读取，不提供完整编辑结构。需要合并信息、样式、图表、透视定义或编辑保存时，保留对应读取或编辑流程，不用只读工作簿覆盖原文件。
- 核对所需工作表、表头和有效数据范围；只读模式依赖源文件的工作表尺寸信息，尺寸异常时先检查并纠正读取范围，不能静默漏行。

## 可用库

- DOCX：`python-docx`
- PPTX：`python-pptx`
- XLSX：`openpyxl`、`XlsxWriter`

不得在 Runtime 中安装或升级这些包；版本由 Pi/Codex Runtime 镜像固定；另预装 Pillow、lxml 等传递依赖，以及配套 LibreOffice Writer、Impress、Draw 和 Poppler。

## 边界

- 只接受当前任务目录内的相对输入和输出文件；不要传递 `/workspace/...` 绝对路径或其他任务文件。
- 每个已有输入必须使用 `--input`，每个需要校验的产物必须使用 `--output`。不要依靠脚本偷偷扫描目录。
- 不读取或输出凭证环境变量。路径校验不是 Python 沙箱，权限沿用现有 Runtime 的用户/协作者执行边界。
- `run` 继续用于 Office 文件生成或编辑；`render` 仅提供 PPTX 的普通 PDF 和预览，不提供 DOCX 转 PDF 或带备注讲义。
- `render` 与普通 Runtime Python 复用当前文件权限，不建立额外 Landlock 文件沙箱；任务路径检查不代表转换进程只能访问本次临时目录。容器和协作者原有权限保持，输入预检、独立 Profile、进程防护及超时仍生效。
- 失败或结果不明确时不要假装文件已生成；保留脚本和错误摘要供用户继续处理。
