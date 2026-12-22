import assert from 'node:assert/strict';
import test from 'node:test';
import {wecomGatewayOptions} from './gateway.mjs';
test('WeCom gateway uses fixed WSS and verified TLS without redirects',()=>{
 assert.deepEqual(wecomGatewayOptions(),{});
 const cfg={transport:'gateway',gatewayURL:'wss://gateway.example.com/wecom/ws',gatewayKey:'k'.repeat(32)};
 const value=wecomGatewayOptions(cfg);assert.equal(value.wsUrl,'wss://gateway.example.com/wecom/ws');assert.deepEqual(value.wsOptions,{headers:{apikey:cfg.gatewayKey},rejectUnauthorized:true,followRedirects:false,handshakeTimeout:20_000});
 for(const extra of [{transport:'other'},{gatewayURL:'http://gateway.example.com/ws'},{gatewayKey:'short'},{gatewayKey:'k'.repeat(32)+' '},{gatewayKey:'k'.repeat(32)+'\t'},{transport:'direct'}])assert.throws(()=>wecomGatewayOptions({...cfg,...extra}));
});
