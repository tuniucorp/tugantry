---
name: qichacha
description: Query Chinese enterprise registry, shareholders, beneficial owners, business risks, operations, intellectual property, executives, laws/regulations, judicial cases, and public tenders via TuGantry's controlled Qichacha CLI. Use for corporate due diligence, KYB/AML, vendor onboarding, competitive analysis, legal lookup, IP verification, and tender intelligence (live Qichacha registry data rather than web search).
---

# Qichacha Enterprise Intelligence

**English** | [简体中文](SKILL.zh-CN.md)

Use only the credentialless `qichacha` CLI. API keys reside solely in the isolated Worker—never inspect, request, or print keys, and never bypass via `qcc init`, `curl`, generic MCP, custom URLs, or headers.

## Workflow

1. Resolve the exact legal entity first. Whenever a company name, short name, or brand is ambiguous, call `company get_company_by_query`, display all candidates, and wait for the user's selection rather than picking the first hit by default.
2. Pick the narrowest service and tool needed—do not fan out across unrelated endpoints just for completeness.
3. End every command with `--json` and preserve dates, amounts, percentages, case numbers, and reporting scopes verbatim.
4. Qichacha is credit-metered—avoid redundant identical calls on the same entity, wait for user confirmation on HTTP 429 rate limits, and never retry in loops.

```bash
qichacha company get_company_registration_info 'Full Company Legal Name' --json
qichacha company get_shareholder_info 'Full Company Legal Name' --json
qichacha risk get_company_risk_scan 'Full Company Legal Name' --json
qichacha tender search_tenders --keywords 'smart construction' --regions 'Wuhan, Hubei' --budgetMin 500000 --json
```

Read [references/command-guide.md](references/command-guide.md) as needed for service routing, sample commands, and data discipline.

## Safety & Interpretation

- Use only read-only tools documented here (archiving, document/URL parsing, config management, and dynamic tools remain disabled).
- Limit executive/contact/litigation queries strictly to fields required by the user's request.
- Always disambiguate short names, homonyms, and natural-person identities before asserting links.
- Quote equity penetration ratios, beneficial ownership shares, financial ratios, and risk findings verbatim without manual recalculation or fabricated intermediate links.
- Present results as registry intelligence with data timestamps and scope boundaries rather than automated legal, credit, or onboarding decisions.
- On 401/403 errors report quota/permission limits without workarounds or auto-retries. On `qichacha_not_authorized`, direct the user to **Skills -> Qichacha -> Authorization** to save an Admin default or personal API key without asking for keys in chat.
