import assert from "node:assert/strict";
import test from "node:test";
import { parseSearchArgs, safeSearchError } from "../tencent-web-search-cli.mjs";
test("search CLI parses only the reviewed SearchPro fields",()=>{
 assert.deepEqual(parseSearchArgs(["search","--query","天气","--site","example.com","--freshness","d7"]),{Query:"天气",Site:"example.com",Freshness:"d7"});
 for(const args of [["search"],["search","--query","a","--url","https://evil.test"],["search","--query","a","--query","b"],["search","--query","中".repeat(501)],["search","--query","a","--site","127.0.0.1"],["search","--query","a","--count","10"],["search","--query","a","--freshness","d31"],["search","--query","a","--industry","news"],["search","--query","a","--token","secret"]]) assert.throws(()=>parseSearchArgs(args));
});
test("search CLI preserves reviewer quota errors without leaking unexpected responses",()=>{
 for(const code of ["capability_daily_limit_exceeded","capability_daily_limit_unavailable","review_account_identity_unavailable"]) assert.equal(safeSearchError(code),code);
 assert.equal(safeSearchError("token=secret"),"web_search_failed");
});
