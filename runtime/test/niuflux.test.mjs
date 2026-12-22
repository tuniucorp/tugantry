import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { readFileSync } from "node:fs";
import test from "node:test";
import { fluxArguments } from "../niuflux-cli.mjs";
import { artifactEventsFromToolOutput } from "../artifact-event.mjs";
import { CodexEventMapper, codexThreadHistory } from "../codex-event-map.mjs";
import { createPiEventMapper } from "../event-map.mjs";

test("NiuFlux CLI preserves original wishes separately from defaults and routes no writes", () => {
  const id = "e".repeat(32);
  assert.deepEqual(fluxArguments(["video","prepare","--prompt","星空","--ratio","9:16","--resolution","2K","--duration","15","--reference","true","--item","2"]), {
    action:"prepare",kind:"video",prompt:"星空",spec:{ratio:"9:16",resolution:"2K",duration:"15",reference:"true"},item:2,requestId:undefined,revision:1,
  });
  assert.deepEqual(fluxArguments(["image","prepare","--prompt","星空","--request-id",id,"--revision","2"]).spec,{});
  assert.deepEqual(fluxArguments(["video","prepare","--prompt","湖面","--resolution","720p","--orientation","portrait","--ratio","9:16","--audio","false"]).spec, {
    resolution:"720p", orientation:"portrait", ratio:"9:16", audio:"false",
  });
  assert.deepEqual(fluxArguments(["status","--operation-id",id]),{action:"status",operationId:id});
  assert.deepEqual(fluxArguments(["image","prepare","--prompt","海报","--resolution","1.5K","--ratio","16:9","--count","8"]).spec,{resolution:"1.5K",ratio:"16:9",count:"8"});
  assert.deepEqual(fluxArguments(["image","prepare","--prompt","海报","--width","960","--height","1280","--count","2"]).spec,{width:"960",height:"1280",count:"2"});
  assert.throws(()=>fluxArguments(["image","prepare","--prompt","海报","--width","960"]));
  for (const args of [["video","generate"],["image","prepare","--prompt","星空","--endpoint","outside"],["image","prepare","--prompt","星空","--revision","2"]]) assert.throws(()=>fluxArguments(args));
});

test("both engines use the main VAT skill catalog and respect the employee's disable policy", () => {
  const cwd = new URL("../", import.meta.url);
  const code = `
    import {buildCodexInstructions,codexSkillConfig} from "./codex-runtime.mjs";
    import {buildRuntimeSystemPrompt} from "./sdk-runtime.mjs";
    import {platformSkillPaths} from "./model-config.mjs";
    import {installedSkillCatalog} from "./skill-catalog.mjs";
    const model="deepseek-flash";
    const result = (disabledSkills) => ({
      loaded:platformSkillPaths("litellm",model,disabledSkills).some(path=>path.endsWith("/niuflux")),
      hidden:codexSkillConfig(model,disabledSkills).skills.config.some(x=>x.path.endsWith("/niuflux/SKILL.md")&&!x.enabled),
      codex:buildCodexInstructions(model,disabledSkills),
      pi:buildRuntimeSystemPrompt({modelId:model,disabledSkills}).join(" "),
    });
    const listedOn = ["pi", "codex"].filter(engine =>
      installedSkillCatalog("litellm", model, engine).some(skill => skill.id === "niuflux")
    );
    console.log(JSON.stringify({owner: result([]), disabled: result(["niuflux"]), listedOn}));
  `;
  for (const enabled of [true,false]) {
    const {owner, disabled, listedOn} = JSON.parse(execFileSync(process.execPath,["--input-type=module","-e",code],{
      cwd,encoding:"utf8",env:{...process.env,TUGANTRY_NIUFLUX_CHAT_ENABLED:String(enabled)},
    }));
    assert.deepEqual(listedOn, enabled ? ["pi", "codex"] : []);
    assert.equal(owner.loaded,enabled);assert.equal(owner.hidden,!enabled);
    assert.equal(disabled.loaded,false);assert.equal(disabled.hidden,true);
    for (const engine of ["pi","codex"]) {
      assert.equal(owner[engine].includes("Use only the niuflux Skill"),enabled);
      if (enabled) assert.match(disabled[engine],/generation is unavailable/);
    }
  }
});

test("both engines attach generation card on direct submission, skip unsupported, and reject foreign URLs",() => {
  const op="a".repeat(32), task="b".repeat(32);
  const url="/api/v1/tasks/"+task+"/generations/"+op;
  const row={version:1,kind:"generated-media",title:"NiuFlux 生成作品",url};
  const unsupportedLine=JSON.stringify({status:"unsupported",requestId:"c".repeat(32),revision:1});
  const piUnsupported=createPiEventMapper()({type:"tool_execution_end",toolName:"bash",toolCallId:"unsup",result:{content:[{type:"text",text:unsupportedLine}]}});
  const unsupCmd={id:"unsup",type:"commandExecution",status:"completed",aggregatedOutput:unsupportedLine};
  const codexUnsupported=new CodexEventMapper().map("item/completed",{item:unsupCmd});
  const submitLine=JSON.stringify({status:"submitting",operationId:op,message:"已提交给 NiuFlux，作品会显示在当前聊天。",artifacts:[row]});
  const piSubmit=createPiEventMapper()({type:"tool_execution_end",toolName:"bash",toolCallId:"submit",result:{content:[{type:"text",text:submitLine}]}});
  const submitCmd={id:"submit",type:"commandExecution",status:"completed",aggregatedOutput:submitLine};
  const codexSubmit=new CodexEventMapper().map("item/completed",{item:submitCmd});
  const history=codexThreadHistory({turns:[
    {id:"turn-unsupported",status:"completed",items:[{type:"userMessage",content:[{type:"text",text:"生成 3K 图片"}]},unsupCmd]},
    {id:"turn-submit",status:"completed",items:[{type:"userMessage",content:[{type:"text",text:"用 2K 生成"}]},submitCmd]},
  ]});
  for (const events of [piUnsupported.map(x=>x.event),codexUnsupported,history[0].events]) {
    assert.equal(events.filter(x=>x.type==="artifact").length,0);
  }
  for (const events of [piSubmit.map(x=>x.event),codexSubmit,history[1].events]) {
    const cards=events.filter(x=>x.type==="artifact");
    assert.equal(cards.length,1);assert.equal(cards[0].data.url,url);assert.equal(cards[0].data.id,op);
    assert.equal(cards[0].data.kind,"generated-media");
  }
  for (const events of [codexSubmit,history[1].events]) {
    assert.equal(events.find(x=>x.type==="artifact")?.data.toolCallId,"submit");
  }
  for (const unsafe of ["https://example.invalid"+url,url+"/content",url+"?key=1",url.replace("/generations/","/attachments/")]) {
    assert.deepEqual(artifactEventsFromToolOutput(JSON.stringify({artifacts:[{...row,url:unsafe}]})),[]);
  }
});

test('six video ratios and both quality tiers reach the broker without changing explicit wishes', () => {
  for (const ratio of ['21:9', '16:9', '4:3', '1:1', '3:4', '9:16']) {
    for (const quality of ['480p', '720p']) {
      const result = fluxArguments(['video', 'prepare', '--prompt', 'lake', '--resolution', quality, '--ratio', ratio]);
      assert.deepEqual(result.spec, {resolution: quality, ratio});
    }
  }
});

test('all video durations and omitted defaults reach the broker unchanged', () => {
  assert.deepEqual(fluxArguments(['video', 'prepare', '--prompt', 'lake']).spec, {});
  for (let seconds = 4; seconds <= 15; seconds++) {
    const result = fluxArguments(['video', 'prepare', '--prompt', 'lake', '--resolution', '720p', '--ratio', '16:9', '--duration', String(seconds)]);
    assert.deepEqual(result.spec, {resolution: '720p', ratio: '16:9', duration: String(seconds)});
  }
});

test('NiuFlux CLI version agrees with the published Skill catalog', () => {
  const catalog = JSON.parse(readFileSync(new URL('../skill-catalog.json', import.meta.url), 'utf8'));
  const version = catalog.find(skill => skill.id === 'niuflux').version;
  const output = execFileSync(process.execPath, [new URL('../niuflux-cli.mjs', import.meta.url).pathname, '--version'], {encoding: 'utf8'});
  assert.equal(output.trim(), `niuflux ${version}`);
});
