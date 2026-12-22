# Qichacha Controlled Command Guide

**English** | [简体中文](command-guide.zh-CN.md)

## Service Routing

- `company`: Entity lookup, business registration, shareholders, actual controllers, beneficial owners, key personnel, branches, outbound investments, annual reports, financials, and listing details.
- `risk`: Dishonesty records, enforcement actions, consumption restrictions, lawsuits, administrative penalties, abnormal operations, equity freezes/pledges, tax risks, and comprehensive risk scans.
- `operation`: Licenses/qualifications, financing rounds, tender summaries, hiring, news sentiment, land records, spot checks, and recalls.
- `ipr`: Trademarks, patents, copyrights, software copyrights, standards, online accounts/stores/mini-programs, and IP pledges.
- `executive`: Officer/director roles, investments, controlled entities, and personal risk associations (requires explicit person + company context to avoid homonym collisions).
- `regulation`: Statutes, regulations, article search/detail, and statutory citation verification.
- `case`: Judicial case search, case details, and case-number citation verification.
- `tender`: Public procurement notices, planned projects, and company tender profiles/details.

## Common Commands

```bash
qichacha company get_company_by_query 'Example' --json
qichacha company get_company_registration_info 'USCC or full company name' --json
qichacha company verify_company_accuracy --searchKey 'USCC' --name 'Full company name' --json
qichacha company get_shareholder_info 'Full company name' --json
qichacha company get_actual_controller 'Full company name' --json
qichacha company get_beneficial_owners 'Full company name' --json
qichacha risk get_company_risk_scan 'Full company name' --json
qichacha risk get_administrative_penalty --searchKey 'Full company name' --date_from '2023-01-01' --json
qichacha operation get_qualifications 'Full company name' --json
qichacha ipr get_trademark_info 'Full company name' --json
qichacha regulation get_legal_regulation_search 'cross-border data transfer' --json
qichacha regulation get_legal_article_search 'severance compensation' --json
qichacha case get_judicial_case_search --keyword 'breach of contract' --caseReason 'sales contract dispute' --json
qichacha case get_judicial_citation_verify --text 'Text containing case citations to verify' --json
qichacha tender search_tenders --keywords 'smart site' --regions 'Hubei Wuhan' --budgetMin 500000 --json
qichacha tender search_companies --keywords 'Example Co' --json
qichacha tender search_company_tenders --id 'CompanyID' --beginDate '2026-01-01' --json
qichacha tender get_tender_detail --id 'TenderID' --json
```

## Result Handling

- Present full company names, Unified Social Credit Codes (USCC), and registration statuses when `get_company_by_query` returns multiple candidates, then wait for user confirmation.
- Trust backend-aggregated equity penetration outputs over manual arithmetic and never fabricate intermediate layers.
- Case search snippets are not full judgments—fetch details before verbatim quoting, and mark unverified citations as "unverified" rather than "nonexistent".
- Obtain tender/project/company IDs strictly from prior search responses without guessing.
- Apply date, region, and budget filters only when requested or semantically required, echoing active filter scopes back to the user.
