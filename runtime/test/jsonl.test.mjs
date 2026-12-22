import test from "node:test"; import assert from "node:assert/strict"; import { LFJSONParser } from "../jsonl.mjs";
test("splits only LF and preserves unicode separators",()=>{const values=[];const p=new LFJSONParser((x)=>values.push(x));p.push(Buffer.from('{"v":"a\u2028b"}'));p.push(Buffer.from('\n{"v":2}\r\n'));assert.deepEqual(values,[{v:"a\u2028b"},{v:2}])});
test("rejects oversized records",()=>{const p=new LFJSONParser(()=>{},4);assert.throws(()=>p.push(Buffer.from("12345")))})

