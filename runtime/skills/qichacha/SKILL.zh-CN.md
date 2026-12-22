---
name: qichacha
description: 通过 TuGantry 受控企查查 CLI 查询中国企业工商登记、股东与实控人、经营风险、经营信息、知识产权、董监高、法律法规、司法案例及招投标数据。用于企业尽调、KYB/AML、供应商准入、竞品研究、法律检索、知识产权核查和标讯商机查询；结果来自企查查实时数据而非网页搜索。
---

# 企查查企业数据

[English](SKILL.md) | **简体中文**

使用无凭证命令 `qichacha`。API Key 只存在于隔离 Worker；不得索取、读取或输出 Key，不得改用 `qcc init`、`curl`、通用 MCP、任意 URL 或 Header 绕过受控入口。

## 基本流程

1. 先锁定主体。企业名称、简称或品牌存在歧义时，先调用 `company get_company_by_query`，完整展示候选并等待用户选择；禁止默认选择第一项。
2. 根据问题选择一个最窄的服务和工具。不要为了“更全面”并发扫全部维度。
3. 所有命令必须以 `--json` 结尾。原样保留返回中的日期、金额、比例、案号和数据口径。
4. 企查查按积分计费；避免对同一主体重复调用相同工具，遇到 429 等待用户后续重试，不自动循环。

```bash
qichacha company get_company_registration_info '企查查科技股份有限公司' --json
qichacha company get_shareholder_info '企查查科技股份有限公司' --json
qichacha risk get_company_risk_scan '企查查科技股份有限公司' --json
qichacha tender search_tenders --keywords '智慧工地' --regions '湖北省武汉市' --budgetMin 500000 --json
```

按需阅读 [references/command-guide.zh-CN.md](references/command-guide.zh-CN.md)（[English](references/command-guide.md)），了解服务选择、典型命令和数据纪律。

## 安全与解释规则

- 仅使用当前 Skill 列出的只读能力；历史存档 Server、文档上传/在线 URL 解析、配置管理和动态新增工具均未开放；
- 查询董监高、联系方式、风险、案件等可能涉及个人或敏感信息时，只返回完成当前请求所需字段，不做无关扩散；
- 企业简称、同名主体或自然人身份不唯一时必须先澄清，不能凭排名、地域或任职关系猜测；
- 服务端返回的穿透持股比例、受益所有人比例、财务比率和风险结论必须逐字引用，不自行重算或补全穿透路径；
- 查询结果是信息检索证据，不是自动的准入、授信、投资或法律结论；说明数据日期与适用边界；
- 401/403 只报告认证、额度或权限错误，不更换入口绕过；结果不明确时不得自动重试。返回 `qichacha_not_authorized` 时，提示用户在 TuGantry `Skills → 企查查 → 授权配置` 中保存管理员默认或个人 API Key，不要索取或粘贴 Key 到聊天中。
