# Runtime Office Python 依赖

**简体中文** | [English](README.en.md)

Runtime 固定安装 python-docx、python-pptx、openpyxl 及传递依赖，并校验发行文件哈希。只有明确升级依赖时才重新生成锁文件：

```bash
uv pip compile --generate-hashes --python-version 3.12 --universal \
  runtime/office-python/requirements.in \
  --output-file runtime/office-python/requirements.lock
```

## openpyxl 透视缓存修复

`patch_openpyxl.py` 仅在 Pi/Codex 公共基础镜像构建期应用。第一版给固定 openpyxl `3.1.5` 的 `WorkbookParser.pivot_caches` 增加实例缓存，同一工作簿中的同一缓存不再随每张工作表重复解析；重新解析工作簿时失效，解析失败不保存部分结果。不同工作簿和进程不共享缓存。

第二版标识为 `tugantry-pivot-record-stream-v2`，保留上述修复，并解决单份缓存仍同时占用整棵 XML 树和数百万字段对象的问题：

- 只对 `get_rel(..., cls=RecordList)` 流式打开 ZIP 成员，按行调用原 `Record.from_tree` 完整校验，转换失败仍在加载时抛出；其他关系类型沿用原读取路径。
- 校验后的每行保留完整 XML，随即释放字段对象和该行 XML 节点。直接访问 `record._fields` 时才按原转换器展开并保存普通可变列表；字段修改、整体替换和行列表操作仍使用原类型。
- 保存未访问的记录时，逐行临时转换并调用原序列化器，不把所有字段重新常驻在工作簿中。保留原始行 XML，而非提前写成规范 XML，避免二次浮点或日期序列化改变读取值。
- 使用 lxml 时显式禁用实体解析和网络；带 DTD 的记录部分保留原字段对象，避免把依赖文档实体声明的行单独重解析。标准库后端沿用平台原有 XML 解析器。

这不替换 `load_workbook`、不强制 `read_only`、不删透视缓存，也不设置 import hook 或改写模型命令。平台 Python 的直接调用、`from openpyxl import load_workbook` 和 `office-python` 的 `-I` 调用都使用同一修复后的库；员工另建虚拟环境安装的其他库不在覆盖范围内。

上游 wheel 仍按原锁安装；补丁另外核对版本、安装后的 `RECORD` 和三个源文件 SHA-256，只接受以下源码转换：

| 源文件 | 原始 SHA-256 | 第二版 SHA-256 |
| --- | --- | --- |
| `reader/workbook.py` | `e30d0b455eea34d1870e761dd7dcd48169c93845fcb478e6def964c70965cefe` | `3ab1ad7e8a4d31f32c5a00e10597714d2ebee426f4adcd4bed39c91633541365` |
| `packaging/relationship.py` | `8cb86f16f0d56414536535e8911aebb0488b23d0a6165ba5846cc0fce60a3344` | `2d886ce8c1aef4ecdad6939f12b71af0a2f1b3472a396add8af42e6a2b74fa39` |
| `pivot/record.py` | `738e5fb7562c3c05519de31587f5af510d6766df51250fe3a2c46ea252b1dea1` | `4acc3a3160ff4147e9cacb8901a86ce1591ea9002ea96940af0667f61b59ab38` |

补丁在写任何文件前校验三个原始文件及安装记录，同步更新三个 `RECORD` 条目，并登记 `openpyxl-3.1.5.dist-info/tugantry-pivot-cache-patch.json`。依赖版本仍为 `3.1.5`，这是平台维护补丁，不是上游新版本。重复安装时同时核对补丁 ID、上游版本、全部源文件摘要和标记的 `RECORD` 条目，完整匹配后跳过；不匹配则构建失败，不能忽略错误继续发布。第二版要求从锁定的原始 wheel 重新构建，不在线升级第一版安装。以后升级 openpyxl 时须核实上游是否修复，移除或重新适配本补丁，并重跑回归。

第二版的 `reader/workbook.py` 摘要与第一版相同，不能只凭该文件或 `openpyxl.__version__` 判断是否生效；验收必须核对补丁 ID 和全部三个文件。

第二版已在实际原生 x86_64、1 GiB 容器环境完成原文件普通读取、13 表数据摘要及基础 Office 冒烟验证。

同一工作簿内相同 `cacheId` 的透视表现在复用同一个缓存对象，直接修改私有 `_pivots[].cache` 会被引用该缓存的其他透视表看到；不同缓存 ID 和工作簿仍隔离。仓库现有业务代码没有直接修改该私有对象的调用，不能据此推断员工自备脚本也没有此用法。

未展开记录在私有 `__dict__` 中暂存 `_fields_xml`，不预置 `_fields`；通常的 `record._fields` 访问仍返回原类型的列表。直接读取私有字典的代码会看到不同表示。主动访问全部透视缓存字段仍会展开并保留完整对象，不承诺该用法或任意 Python 分配都能在 1 GiB 内完成；带 DTD 的缓存也不使用字段延迟展开。

## 验证

PPTX 普通 PDF 和预览使用 `office-python render`。新增代码不改变本页 openpyxl 补丁。真实 Linux 门禁必须在实际镜像运行；默认单元测试跳过这项显式门禁不能视为已验收：

```bash
python3 runtime/test/pptx_inspect_test.py
node --test runtime/test/office-render.test.mjs
sh scripts/verify-office-render-image.sh <本机镜像引用>
```

镜像验证脚本分别限制 1 GiB/2 GiB、2 CPU，固定非 root、只读根、禁止提权、丢弃 capabilities，执行实际转换、隔离和三并发检查。测试样本不含业务数据。编排单元测试使用可执行夹具，需要允许执行夹具的临时目录；这不是给生产转换放宽临时目录权限。

在装有该修复的隔离构建或测试环境运行：

```bash
python3 runtime/office-python/smoke_test.py
python3 runtime/test/openpyxl_pivot_cache_test.py
python3 runtime/test/openpyxl_record_stream_test.py
python3 runtime/test/openpyxl_compatibility_test.py
node --test runtime/test/office-python.test.mjs runtime/test/office-worker-image.test.mjs
```

公开参数矩阵可加 `--report <本地 JSON 路径>`，分别在未修改库和修复库中采集快照对照。23 个场景包含 `read_only`、`data_only`、内存文件、公式缓存、富文本、外部链接元数据、宏保留元数据、图表页、编辑回存及无效输入；宏夹具仅包含惰性字节，不执行宏。矩阵一致证明的是没有新增差异，不代表原库所有能力正确。

已确认 openpyxl `3.1.5` 自身存在多份不同透视缓存的记录回存串用：写入关系目标时尚未更新第二份记录的编号。未修改库和修复库均可复现，原始文件的两版保存包在忽略保存时间后也一致；本补丁没有修改写入器。普通回存还会丢失上游不支持的部分 Excel 扩展，不能据此承诺复杂透视工作簿无损编辑。需要保留这些特性的业务尚未验收。

本地补丁验证可在独立依赖副本上使用 `--site-packages`；不要在线修改容器或开发者的全局 Python。补丁只优化已定位的透视缓存加载与对象驻留，不限制任意 Python 内存，也不承诺多个大工作簿并发总能在容器额度内完成。

## PPTX 渲染权限边界

`render` 与 `run` 复用当前 Runtime 文件权限，不额外依赖 Landlock。普通 CLI 仍只接受当前任务相对路径，但不能据此承诺转换进程只访问本次临时目录。

子进程保留显式最小环境、独立 Profile/HOME/TMPDIR、`no_new_privs`、禁止 socket/进程内存等系统调用防护，以及超时取消与父进程死亡保护；防护建立失败仍停止。显式环境不等于独立凭据隔离。构建自检使用正式进程防护入口，转换自己生成的可信 PPTX，并检查五页 PDF、隐藏页/备注排除和真实 PNG 解码；员工实际上下文仍须另验。

构建同时核对当前 C 源文件和实际复制后 helper 的 SHA-256 回执，拒绝旧跨阶段 COPY 缓存混入；回执位于 `/usr/local/share/tugantry/native-helper-{sources,binaries}.sha256`。构建自检的可信夹具失败会保留有界原因，接口仍只返回稳定错误。
