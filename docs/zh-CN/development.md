# 开发与测试指南

[English](../development.md) | **简体中文**

本指南面向希望本地运行、修改或扩展 **TuGantry** 源码的开发者。

## 1. 环境准备

- **Go**：1.26+
- **Node.js**：24+（包含 npm）
- **Python**：3.12+（用于文档检查、不变量检查脚本及 Office/Worker 辅助）
- **Docker**：Docker Engine + Docker Compose v2

## 2. 本地开发模式 (`Makefile`)

根目录 `Makefile` 封装了日常开发与容器混合联调命令：

- **Mock 模式快速开发**（不启动重型 Agent Runtime 镜像）：

```bash
make dev
```

- **真实 Pi / Codex Runtime 容器联调**：

```bash
make dev-pi       # Backend/Frontend + 容器化 pi-runtime + PostgreSQL
make dev-codex    # Backend/Frontend + 容器化 codex-runtime + PostgreSQL
make dev-status   # 查看本地开发栈状态
make dev-logs     # 查看服务日志
make dev-down     # 停止开发环境
make dev-clean    # 清理本地开发容器与临时卷
```

- **Share / 协作转发开发模式**（通过独立端口与环境切换联调移动端或局域网访问）：

```bash
make dev-share
make dev-share-pi
make dev-share-down
```

底层编排逻辑位于 [scripts/dev-local.sh](../../scripts/dev-local.sh) 与 `docker-compose.pi.yml`、`docker-compose.share.yml`。

## 3. 自动化测试与构建验证

提交任何代码变更前，请在仓库根目录及各子目录运行完整校验：

```bash
# 1. Go Backend 单元测试（包含认证、工作区、模型路由、SSRF 防护与 API 不变量）
cd backend && go test ./...

# 2. Frontend 单元测试、类型检查与生产构建
cd frontend && npm ci && npm test && npm run build

# 3. Node.js Runtime 单元测试
cd runtime && npm ci && npm test

# 4. Browser 字体与构建策略测试
node --test browser/*.test.mjs

# 5. 独立 Worker 单元测试
make test-workers

# 6. 仓储不变量、RBAC 清单与文档规范校验
python3 scripts/lint-agent-invariants.py
python3 scripts/update-doc-index.py --check
python3 -m unittest scripts/test_lint_agent_invariants.py scripts/test_update_doc_index.py
scripts/verify-vat-rbac.sh
```

## 4. 代码修改约定

1. **分支协作**：始终在个人特性分支（`feature/...`）上开发，不直接向受保护主干强推。
2. **目录边界**：
   - 控制面逻辑与鉴权边界放在 `backend/internal/`；
   - UI 界面与自定义品牌文本放在 `frontend/app/` 与 `frontend/lib/`；
   - Agent 行为、受控 CLI proxy 与内置通用 Skills 放在 `runtime/`；
   - 企业内部专有 CLI 或私有业务接口优先通过声明式插件机制接入（参考 [插件指南](plugins.md)），保持开源核心仓库通用、无硬编码企业域名与私有凭证。
3. **字体与第三方资产**：`browser/` 仅允许通过系统 APT 安装开源字体，禁止向代码仓库提交商业授权字体文件、明文 API Key 或内部私有镜像地址。
