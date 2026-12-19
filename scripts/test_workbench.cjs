'use strict';
const assert = require('node:assert/strict');
const fs = require('node:fs');
const {createHash,webcrypto} = require('node:crypto');
const {performance} = require('node:perf_hooks');
if (!globalThis.crypto) globalThis.crypto = webcrypto;
const W = require('../internal/web/static/workbench.js');
const point = (offset, value, name = '温度') => ({Point:{
  Key:{Area:'holding',SlaveID:1,Offset:offset,Name:name}, Quality:'ok',
  ScaledText:String(value),NumericValue:Number(value),HasNumeric:true,
}});
const file = (...Samples) => JSON.stringify({Version:1,At:'2026-12-01T02:03:04.123456789Z',Source:'fixture',Samples});
async function run() {
  const start = point(0,1,'40001 温度');
  start.Point.Key.Area = '4x';
  const left = '\uFEFF' + file(start) + '\r\n', right = file(point(0,2));
  const diff = (a,b) => W.compare(W.snapshot(a),W.snapshot(b));
  const r = diff(left,right);
  assert.equal(r.length,1);
  assert.deepEqual([r[0].key[3],r[0].left,r[0].right,r[0].delta],['温度','1','2','+1']);
  assert.equal(diff(file(point(0,'18446744073709551614')),file(point(0,'18446744073709551615')))[0].delta,'+1');
  const bad = point(0,1);
  bad.Point.Quality = 'timeout';
  assert.equal(diff(left,file(bad))[0].status,'faulted');
  assert.equal(diff(file(bad),left)[0].delta,'质量恢复');
  assert.deepEqual(diff(left,file(point(1,5))).map(x => x.status),['removed','added']);
  const zero = point(0,1);
  zero.Point.Key.SlaveID = 0;
  assert.equal(diff(file(zero),file(zero))[0].key[0],0);
  delete zero.Point.Key.SlaveID;
  assert.throws(() => W.snapshot(file(zero)));
  assert.throws(() => W.snapshot(file(start,start)),/重复/);
  assert.throws(() => W.snapshot(file(point(65536,0))));
  assert.throws(() => W.snapshot('{}'));
  assert(W.csv(diff(file(point(0,1,'=CMD()')),right)).includes("'=CMD()"));
  const found = JSON.stringify({found:[{slave:1,probe:'40001'},{slave:2,note:'ok'}]});
  let devices = W.scan([], '南线', found);
  devices = W.merge(devices, {gateway:'南线',slave:1,alias:'A1',model:'M1',note:'备注',evidence:''});
  devices = W.scan(W.scan(devices, '南线', found),'北线',found);
  assert.equal(devices.length,4);
  assert.equal(devices.find(d => d.alias === 'A1').evidence,'40001');
  assert.throws(() => W.scan(devices, '南线', '{"running":true,"found":[{"slave":1}]}'));
  assert.throws(() => W.scan(devices, '南线', '{"found":[{"slave":1,"note":"changed"},{"slave":256,"note":"bad"}]}'));
  assert.equal(devices.find(d => d.alias === 'A1').evidence,'40001');
  const project = await W.project({name:'现场',left,right,devices});
  assert.equal(project.leftSHA256,createHash('sha256').update(left).digest('hex'));
  const restored = await W.project(W.parse(JSON.stringify(project)),true);
  assert.deepEqual(restored,project);
  await assert.rejects(W.project({...project,left:right},true),/SHA-256/);
  await assert.rejects(W.project({...project,format:'future'},true));
  console.log('PASS v1 diff, exact integer, quality, validation, CSV, scan import, device merge and project integrity');
  if (process.argv.length === 4) {
    const [a,b] = process.argv.slice(2).map(f => fs.readFileSync(f,'utf8'));
    const saved = await W.project({name:'legacy',left:a,right:b,devices:[]});
    const loaded = await W.project(W.parse(JSON.stringify(saved)),true);
    assert.equal(loaded.left,a);
    assert.equal(loaded.right,b);
    console.log('PASS legacy CLI snapshots, rows:',diff(loaded.left,loaded.right).length);
  }
  const fixture = n => file(...Array.from({length:10000},(_,i)=>point(i,i+n,'T'+i)));
  const a = fixture(0), b = fixture(1);
  const A = W.snapshot(a), B = W.snapshot(b);
  assert.equal(W.compare(A,B).length,10000);
  const calc = [], total = [];
  for (let i=0; i<30; ++i) {
    let t = performance.now();
    const rows = W.compare(A,B);
    calc.push(performance.now()-t);
    assert.equal(rows.length,10000);
    assert(rows.every(r => r.status === 'modified' && r.delta === '+1'));
    t = performance.now();
    assert.equal(diff(a,b).length,10000);
    total.push(performance.now()-t);
  }
  const p95 = values => values.sort((a,b) => a-b)[Math.ceil(.95*values.length)-1].toFixed(2);
  console.log('10k points x30, P95 ms, compare',p95(calc),'parse+compare',p95(total),'process peak RSS MiB',(process.resourceUsage().maxRSS/1024).toFixed(1));
}
run().catch(e => { console.error(e); process.exitCode = 1; });
