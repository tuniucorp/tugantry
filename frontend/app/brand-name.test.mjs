import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { APP_ASSISTANT_LABEL, APP_BRAND_EYEBROW, APP_BRAND_LOGO, APP_BRAND_NAME, APP_BRAND_TAGLINE, resolveBrandConfig } from "./brand.mjs";
import { buildHelpSections, buildSkillHelp } from "./help-content.mjs";
import { buildSkillExamples } from "./skill-examples.mjs";
import { buildHelpSearchEntries, searchHelp } from "./help-search.mjs";

const page = readFileSync(new URL("./page.tsx", import.meta.url), "utf8");
const layout = readFileSync(new URL("./layout.tsx", import.meta.url), "utf8");
const help = readFileSync(new URL("./help-document.tsx", import.meta.url), "utf8");
const productionDockerfile = readFileSync(new URL("../Dockerfile", import.meta.url), "utf8");
const localDockerfile = readFileSync(new URL("../Dockerfile.local", import.meta.url), "utf8");

test("brand configuration defaults cleanly to TuGantry without Tuniu copy", () => {
  assert.equal(APP_BRAND_NAME, "TuGantry");
  assert.equal(APP_BRAND_EYEBROW, "TUGANTRY");
  assert.equal(APP_BRAND_LOGO, "/brand-logo.png");
  assert.equal(APP_ASSISTANT_LABEL, "Agent");
  assert.match(APP_BRAND_TAGLINE, /工作台/);
  assert.match(layout, /resolveBrandConfig/);
  assert.match(layout, /<BrandProvider brand=\{brand\}>/u);
  assert.match(page, /useBrand\(\)/u);
  assert.match(page, /className="sidebar-brand"><img className="mark small" src=\{brand\.logoSrc\}/u);
  assert.match(page, /<strong>\{brand\.name\}<\/strong>/u);
  assert.match(help, /useBrand\(\)/u);
  assert.match(help, /brand\.name/);
  assert.doesNotMatch(help, /牛派|小牛会协助|途牛智能/);
  assert.doesNotMatch(page, /牛派|小牛会协助|途牛智能/);
});

test("help sections, skill docs, examples, and search reflect runtime brand override", () => {
  const sections = buildHelpSections("牛派");
  const skills = buildSkillHelp("牛派");
  const examples = buildSkillExamples("牛派");
  const entries = buildHelpSearchEntries("牛派");
  assert.match(sections[0].intro, /牛派/);
  assert.doesNotMatch(JSON.stringify(sections), /TuGantry/);
  assert.equal(skills.find((item) => item.id === "mermaid-diagrams")?.cli, "牛派");
  assert.doesNotMatch(JSON.stringify(skills), /TuGantry/);
  assert.match(examples["local-computer"][0].description, /牛派/);
  assert.doesNotMatch(JSON.stringify(examples), /TuGantry/);
  const matches = searchHelp("牛派", entries);
  assert.ok(matches.length > 0);
});

test("brand configuration can be overridden at runtime via env vars or __TUGANTRY_BRAND__", () => {
  const prev = process.env.NEXT_PUBLIC_APP_BRAND_NAME;
  const prevRuntime = process.env.APP_BRAND_NAME;
  const prevInjected = globalThis.__TUGANTRY_BRAND__;
  process.env.NEXT_PUBLIC_APP_BRAND_NAME = "AcmeDock";
  try {
    const cfg = resolveBrandConfig();
    assert.equal(cfg.name, "AcmeDock");
    assert.equal(cfg.eyebrow, "ACMEDOCK");

    process.env.APP_BRAND_NAME = "牛派";
    const runtimeCfg = resolveBrandConfig();
    assert.equal(runtimeCfg.name, "牛派");
    assert.equal(runtimeCfg.eyebrow, "牛派");

    globalThis.__TUGANTRY_BRAND__ = { name: "牛派", eyebrow: "牛派" };
    const injectedCfg = resolveBrandConfig();
    assert.equal(injectedCfg.name, "牛派");
    assert.equal(injectedCfg.eyebrow, "牛派");
  } finally {
    if (prev === undefined) delete process.env.NEXT_PUBLIC_APP_BRAND_NAME;
    else process.env.NEXT_PUBLIC_APP_BRAND_NAME = prev;
    if (prevRuntime === undefined) delete process.env.APP_BRAND_NAME;
    else process.env.APP_BRAND_NAME = prevRuntime;
    if (prevInjected === undefined) delete globalThis.__TUGANTRY_BRAND__;
    else globalThis.__TUGANTRY_BRAND__ = prevInjected;
  }
});

test("brand migration keeps stable technical identifiers", () => {
  assert.match(page, /NEXT_PUBLIC_TUGANTRY_FRONTEND_VERSION/u);
  assert.match(page, /isTuGantryAPIRequest/u);
});

test("standalone frontend images include the public brand assets", () => {
  for (const dockerfile of [productionDockerfile, localDockerfile]) {
    assert.match(dockerfile, /COPY --from=build --chown=app:app \/app\/public \.\/public/u);
  }
});
