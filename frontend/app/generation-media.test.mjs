import assert from "node:assert/strict";
import test from "node:test";
import {generationMedia} from "./generation-media.mjs";
const url = "/api/v1/tasks/" + "a".repeat(32) + "/generations/" + "b".repeat(32);
const images = Array.from({length:8},(_,index)=>({index:index+1,filename:`image-0${index+1}.png`,contentUrl:`${url}/content?image=${index+1}`}));

test("旧单张和视频保持原同源链接，ZIP 仅使用逐张受保护内容",()=>{
  for(const kind of ["image","video"]) assert.equal(generationMedia({kind,contentUrl:url+"/content"},url).contentUrl,url+"/content");
  const batch=generationMedia({kind:"image",contentType:"application/zip",contentUrl:url+"/content",images},url);
  assert.deepEqual(batch.images,images);
  assert.equal(batch.contentType,"application/zip");
});
test("聊天图片拒绝外部、跨任务、越界或重号的媒体引用",()=>{
  for(const contentUrl of ["https://outside.test"+url+"/content",url.replace("aaaa","ffff")+"/content",url+"/content?image=1"]) assert.deepEqual(generationMedia({kind:"image",contentUrl},url),{});
  for(const changed of [[],images.slice(0,1),[...images,images[0]],images.map((item,index)=>index===0?{...item,contentUrl:"https://outside.test"}:item),images.map((item,index)=>index===1?images[0]:item),[null,images[1]]]) assert.throws(()=>generationMedia({kind:"image",contentType:"application/zip",contentUrl:url+"/content",images:changed},url));
});
