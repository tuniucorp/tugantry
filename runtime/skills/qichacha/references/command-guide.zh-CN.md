# 企查查受控命令指南

[English](command-guide.md) | **简体中文**

## 服务选择

- `company`：主体定位、工商登记、股东、实控人、受益所有人、主要人员、分支、对外投资、年报、财务和上市信息。
- `risk`：失信、被执行、限高、诉讼、处罚、经营异常、股权冻结/质押、税务及企业风险扫描。
- `operation`：资质许可、融资、招投标概览、招聘、新闻舆情、土地、抽查、产品召回等经营信息。
- `ipr`：商标、专利、著作权、软件著作权、标准、互联网账号、网店、小程序和知识产权质押。
- `executive`：董监高任职、投资、控制企业与个人关联风险。必须有明确自然人及企业语境，避免同名误查。
- `regulation`：法律法规、法条检索/详情及法条引用核验。
- `case`：普通/权威司法案例检索、案例详情和案号引用核验。
- `tender`：招投标、拟建项目、企业标讯画像与详情。

## 常用命令

```bash
qichacha company get_company_by_query '小米' --json
qichacha company get_company_registration_info '统一社会信用代码或完整企业名' --json
qichacha company verify_company_accuracy --searchKey '统一社会信用代码' --name '完整企业名' --json
qichacha company get_shareholder_info '完整企业名' --json
qichacha company get_actual_controller '完整企业名' --json
qichacha company get_beneficial_owners '完整企业名' --json
qichacha risk get_company_risk_scan '完整企业名' --json
qichacha risk get_administrative_penalty --searchKey '完整企业名' --date_from '2023-01-01' --json
qichacha operation get_qualifications '完整企业名' --json
qichacha ipr get_trademark_info '完整企业名' --json
qichacha regulation get_legal_regulation_search '数据出境' --json
qichacha regulation get_legal_article_search '劳动合同解除补偿' --json
qichacha case get_judicial_case_search --keyword '卖方违约' --caseReason '买卖合同纠纷' --json
qichacha case get_judicial_citation_verify --text '包含待核验案号的文本' --json
qichacha tender search_tenders --keywords '智慧工地' --regions '湖北省武汉市' --budgetMin 500000 --json
qichacha tender search_companies --keywords '某企业' --json
qichacha tender search_company_tenders --id '企业ID' --beginDate '2026-01-01' --json
qichacha tender get_tender_detail --id '标讯ID' --json
```

## 结果处理

- `get_company_by_query` 返回多候选时完整展示名称、统一社会信用代码和状态，等待用户选择。
- 股权穿透工具的聚合终值优先于任何手工计算；不得臆测未返回的中间层。
- 案例搜索摘要不是完整裁判文书；逐字引用前使用详情工具。案号核验未返回的条目只能标记为“未核验”，不能断言不存在。
- 标讯详情 ID、拟建项目 ID 和企业 ID 只能来自前一步搜索结果，不猜测或枚举。
- 日期、地区、金额筛选只在用户明确提出或语义必要时添加；向用户回显实际生效口径。
