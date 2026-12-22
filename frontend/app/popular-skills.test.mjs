import test from "node:test";
import assert from "node:assert/strict";
import { popularSkills } from "./popular-skills.mjs";

test("ranks available enabled platform skills by real usage and caps at ten", () => {
 const skills = Array.from({length: 14}, (_, i) => ({id:`skill-${String(i).padStart(2,"0")}`, enabled:true, available:true, recentUses:i+1}));
 const original = [...skills];
 const result=popularSkills([...skills, {id:"private",origin:"personal",enabled:true,available:true,recentUses:500}, {id:"off",enabled:false,available:true,recentUses:300}, {id:"unavailable",enabled:true,available:false,recentUses:200}]);
 assert.equal(result.length,10); assert.equal(result[0].id,"skill-13"); assert.equal(result[9].id,"skill-04"); assert.deepEqual(skills,original);
});
test("does not invent popularity and breaks ties consistently", () => {
 const skill={enabled:true,available:true};
 assert.deepEqual(popularSkills([{...skill,id:"zero",recentUses:0},{...skill,id:"missing"},{...skill,id:"invalid",recentUses:NaN}]),[]);
 assert.deepEqual(popularSkills([{...skill,id:"b",recentUses:3},{...skill,id:"a",recentUses:3}]).map(s=>s.id),["a","b"]);
});
