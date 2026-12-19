'use strict';
// Exercise the actual offline assets without a network, disk picker or device.
const fs = require('node:fs');
const vm = require('node:vm');
const assert = require('node:assert/strict');
const {webcrypto} = require('node:crypto');
const asset = name => fs.readFileSync(__dirname + '/../internal/web/static/' + name,'utf8');
const downloads = [], nodes = new Map();
class Element {
  constructor(tag) { this.tag = tag; this.children = []; this.value = ''; }
  append(child) { this.children.push(child); }
  replaceChildren(...children) { this.children = children; }
  click() {
    if (this.tag === 'a') downloads.push(this);
    else if (this.onclick && !this.disabled) return this.onclick();
  }
}
const $ = id => nodes.get(id);
for (const m of asset('workbench.html').matchAll(/<(\w+)\b[^>]*\bid="([^"]+)"/g)) {
  assert(!$(m[2]),'duplicate id');
  nodes.set(m[2],new Element(m[1]));
}
const context = vm.createContext({
  document:{getElementById:$,createElement:t=>new Element(t)},
  window:{addEventListener(){},confirm(){return true;}},
  crypto:webcrypto, URL:{createObjectURL:b=>b,revokeObjectURL(){}},
  Blob, TextDecoder, TextEncoder, setTimeout:fn=>fn(),
});
vm.runInContext(asset('workbench.js'),context);
vm.runInContext(asset('project.js'),context);
async function select(id, raw) {
  $(id).click();
  $('file').files = [Object.assign(new Blob([raw]), {name:id + '.json'})];
  await $('file').onchange();
}
function readings(n) {
  return JSON.stringify({Version:1, Source:'cli', At:'2026-12-19T10:00:00Z',
    Samples:Array.from({length:101},(_,i) => ({Point:{
      Key:{SlaveID:1,Area:'4x',Offset:i,Name:i ? '泵'+i : '温度'},
      ScaledText:String(n),NumericValue:n,HasNumeric:true,
    }})),
  });
}
async function run() {
  $('name').value = '泵站';
  await select('left','\ufeff'+readings(1));
  await select('right',readings(2));
  assert.equal($('rows').children.length,100);
  assert.deepEqual($('rows').children[0].children.slice(3).map(x=>x.textContent),['温度','变化','1','2','+1']);
  $('next').click();
  assert.equal($('rows').children.length,1);
  $('query').value = '温度';
  $('query').oninput();
  $('csv').click();
  assert.equal((await downloads.pop().href.text()).split('\n').length,2);
  $('gateway').value = '南线';
  await select('scan','{"found":[{"slave":1,"note":"OK"},{"slave":2,"note":"OK"}]}');
  const group = $('devices').children[0];
  assert.equal(group.children.length,3);
  group.children[1].click();
  $('alias').value='泵 A';
  $('add').click();
  await $('save').click();
  const text = await downloads.pop().href.text();
  const obj = JSON.parse(text);
  assert.equal(obj.devices[0].alias,'泵 A');
  assert.equal(obj.left,'\ufeff'+readings(1));
  await select('open',text);
  assert.equal($('name').value,'泵站');
  await select('open',JSON.stringify({...obj,name:'bad',left:readings(3)}));
  assert.match($('message').textContent,/SHA-256/);
  assert.equal($('name').value,'泵站');
  console.log('PASS simulated UI: old files, page, search, CSV, gateway, edit, save, reload, invalid project rollback');
}
run().catch(e=>{console.error(e); process.exitCode=1;});
