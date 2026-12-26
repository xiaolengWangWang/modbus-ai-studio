'use strict';

// Offline only. No request API, remote resources, cookies or local storage.
const Workbench = (() => {
  const format = 'modbus-studio/project-1';
  const encoder = new TextEncoder();
  const maxFile = 16 * 1024 * 1024, maxProject = 6 * maxFile;
  const areas = new Map(Object.entries({holding:'4x', input:'3x', discrete:'1x', coil:'0x', '4x':'4x', '3x':'3x', '1x':'1x', '0x':'0x'}));
  function check(ok, message) { if (!ok) throw Error(message); }
  function parse(text) {
    try { return JSON.parse(text.replace(/^\uFEFF/, '')); }
    catch { throw Error('JSON 无效，请检查文件是否完整。'); }
  }
  function snapshot(text) {
    check(typeof text === 'string' && encoder.encode(text).length <= maxFile, '快照超过 16 MiB');
    const s = parse(text);
    check(s?.Version === 1 && typeof s.Source === 'string' && s.Source.trim() && typeof s.At === 'string' &&
      !s.At.startsWith('0001-') && Number.isFinite(Date.parse(s.At)) && Array.isArray(s.Samples) &&
      s.Samples.length && s.Samples.length <= 10000, '需要 v1 快照，含 1 至 10000 个点');
    const points = new Map();
    for (const sample of s.Samples) {
      const p = sample?.Point, k = p?.Key;
      const area = areas.get(String(k?.Area).trim().toLowerCase());
      check(area && Number.isInteger(k.SlaveID) && k.SlaveID >= 0 && k.SlaveID <= 255 &&
        Number.isInteger(k.Offset) && k.Offset >= 0 && k.Offset <= 65535 &&
        (p.RawRegs == null || (Array.isArray(p.RawRegs) && p.RawRegs.length <= 125 &&
          p.RawRegs.every(n => Number.isInteger(n) && n >= 0 && n <= 65535))) &&
        (!p.HasNumeric || Number.isFinite(p.NumericValue)) &&
        [k.Name,p.ScaledText,p.Quality,p.Unit,p.DataType,p.Endian].every(v => v == null || typeof v === 'string'),
        '快照中的地址、站号或数值无效');
      const width = k.Offset > 9998 ? 6 : 5;
      const ref = area === '0x'
        ? String(1 + k.Offset).padStart(width, '0')
        : String(Number(area[0]) * (k.Offset > 9998 ? 100000 : 10000) + 1 + k.Offset);
      let name = (k.Name || '').trim();
      if (name === ref) name = '';
      else if (name.startsWith(ref + ' ')) name = name.slice(ref.length).trim();
      const key = [k.SlaveID, area, k.Offset, name];
      const id = JSON.stringify(key);
      check(!points.has(id), '重复点位 ' + ref + ' ' + name + '，请分别保存窗口');
      points.set(id, {key, p});
    }
    return {points, at:s.At, source:s.Source};
  }
  function healthy(p) { return !p?.Quality?.trim() || p.Quality.trim().toLowerCase() === 'ok'; }
  const integer = s => typeof s === 'string' && /^[+-]?\d{1,20}$/.test(s);
  function compare(a, b) {
    const rows = [];
    function add(key, l, r) {
      let status, delta;
      if (!r) { status = 'removed'; delta = '已移除'; }
      else if (!healthy(r)) { status = 'faulted'; delta = (l ? '质量异常: ' : '新增且异常: ') + r.Quality; }
      else if (!l) { status = 'added'; delta = '新增点位'; }
      else {
        status = 'modified';
        if (!healthy(l)) delta = '质量恢复';
        else if (['DataType','Unit','Endian','Scale'].some(f => (l[f] || '') !== (r[f] || ''))) delta = '点位定义变化';
        else if (l.HasNumeric && r.HasNumeric) {
          const exact = integer(l.ScaledText) && integer(r.ScaledText);
          const d = exact ? BigInt(r.ScaledText) - BigInt(l.ScaledText) : r.NumericValue - l.NumericValue;
          if (d) delta = (d > 0 ? '+' : '') + d + (r.Unit ? ' ' + r.Unit : '');
        } else if ((l.ScaledText || '') !== (r.ScaledText || '') || String(l.RawRegs || []) !== String(r.RawRegs || [])) {
          delta = (l.ScaledText || '') + ' → ' + (r.ScaledText || '');
        }
        if (!delta) { status = 'unchanged'; delta = '-'; }
      }
      rows.push({key, status, left:l?.ScaledText ?? '', right:r?.ScaledText ?? '', delta, before:l?.Quality || '', after:r?.Quality || ''});
    }
    for (const [id, {key,p}] of a.points) add(key, p, b.points.get(id)?.p);
    for (const [id, {key,p}] of b.points) if (!a.points.has(id)) add(key, undefined, p);
    const cmp = (u,v) => u < v ? -1 : u > v ? 1 : 0;
    return rows.sort(({key:x}, {key:y}) => x[0]-y[0] || cmp(x[1],y[1]) || x[2]-y[2] || cmp(x[3],y[3]));
  }
  function devices(list) {
    check(Array.isArray(list) && list.length <= 4096, '项目最多保存 4096 台设备');
    const seen = new Set();
    for (const d of list) {
      check(d && typeof d.gateway === 'string' && d.gateway.trim() && d.gateway.trim() === d.gateway &&
        Number.isInteger(d.slave) && d.slave > 0 && d.slave <= 255 &&
        [d.alias,d.model,d.note,d.evidence].every(x => typeof x === 'string'), '请检查网关名称、站号和设备档案');
      const id = JSON.stringify([d.gateway,d.slave]);
      check(!seen.has(id), '同一网关下站号重复');
      seen.add(id);
    }
    return list.slice().sort((a,b) => (a.gateway < b.gateway ? -1 : a.gateway > b.gateway ? 1 : a.slave-b.slave));
  }
  function merge(list, d, observation = false) {
    const next = list.slice();
    const i = next.findIndex(x => x.gateway === d.gateway && x.slave === d.slave);
    if (i < 0) next.push(d);
    else next[i] = observation ? {...list[i], evidence:d.evidence} : {...d, evidence:list[i].evidence};
    return devices(next);
  }
  function scan(list, gateway, text) {
    const data = parse(text);
    check(!data?.running && !data?.stopped && data?.ok !== false && !data?.error && Array.isArray(data?.found) &&
      data.found.length > 0 && data.found.length <= 255, '请选择已完成且有应答的搜索结果');
    for (const hit of data.found) {
      const evidence = [hit.probe,hit.note].filter(x => typeof x === 'string').join(' ').trim();
      check(evidence, '搜索结果缺少应答说明');
      list = merge(list, {gateway, slave:hit.slave, evidence, alias:'', model:'', note:''}, true);
    }
    return list;
  }
  async function hash(s) {
    check(globalThis.crypto?.subtle, '校验项目需要 HTTPS、本机 localhost 或本地文件环境');
    const bytes = await globalThis.crypto.subtle.digest('SHA-256', encoder.encode(s));
    return Array.from(new Uint8Array(bytes), x => x.toString(16).padStart(2,'0')).join('');
  }
  async function project(p, verify = false) {
    check(p && (!verify || p.format === format) && typeof p.name === 'string' && p.name.trim() &&
      typeof p.left === 'string' && typeof p.right === 'string', '项目版本或内容无效');
    if (p.left) snapshot(p.left);
    if (p.right) snapshot(p.right);
    const leftSHA256 = await hash(p.left), rightSHA256 = await hash(p.right);
    check(!verify || (leftSHA256 === p.leftSHA256 && rightSHA256 === p.rightSHA256), '项目快照 SHA-256 不匹配');
    return {format, name:p.name.trim(), left:p.left, right:p.right, leftSHA256, rightSHA256, devices:devices(p.devices)};
  }
  function csv(rows) {
    const quote = value => {
      let s = String(value);
      if (/^[=+@-]/.test(s.trim()) && !/^[+-]?\d+(?:\.\d+)?$/.test(s.trim())) s = "'" + s;
      return '"' + s.replaceAll('"','""') + '"';
    };
    return '\uFEFF站号,寄存器区,偏移,点位名称,状态,基准值,对比值,变化量,基准质量,对比质量\r\n' +
      rows.map(r => [...r.key,r.status,r.left,r.right,r.delta,r.before,r.after].map(quote).join(',')).join('\r\n');
  }
  return {snapshot, compare, parse, scan, merge, project, csv, maxFile, maxProject};
})();
if (typeof module !== 'undefined') module.exports = Workbench;
