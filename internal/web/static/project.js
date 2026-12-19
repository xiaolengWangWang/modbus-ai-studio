'use strict';

(() => {
  const $ = id => document.getElementById(id);
  const W = Workbench;
  const fields = ['gateway','slave','alias','model','note'];
  const states = {added:'新增',removed:'移除',modified:'变化',unchanged:'未变',faulted:'异常'};
  let p = {left:'',right:'',devices:[]}, diff = [], visible = [], page = 0;
  let dirty = false, revision = 0;
  function message(text, error = false) {
    $('message').textContent = text;
    $('message').className = error ? 'error' : '';
  }
  function changed() { revision++; dirty = true; }
  function download(filename, text) {
    const link = document.createElement('a');
    link.download = filename;
    link.href = URL.createObjectURL(new Blob([text], {type:'application/octet-stream'}));
    link.click();
    setTimeout(() => URL.revokeObjectURL(link.href), 30000);
  }
  function filter(reset = true) {
    const q = $('query').value.trim().toLowerCase();
    visible = diff.filter(r => ($('all').checked || r.status !== 'unchanged') &&
      (!q || r.key.join(' ').toLowerCase().includes(q)));
    if (reset) page = 0;
    const pages = Math.max(1,Math.ceil(visible.length/100));
    $('prev').disabled = page === 0;
    $('next').disabled = page >= pages-1;
    $('csv').disabled = !(p.left && p.right);
    $('count').textContent = visible.length + ' 行 · ' + (page+1) + ' / ' + pages;
    $('rows').replaceChildren(...visible.slice(page*100,page*100+100).map(r => {
      const tr = document.createElement('tr');
      tr.className = r.status;
      for (const value of [...r.key,states[r.status],r.left,r.right,r.delta]) {
        const cell = document.createElement('td');
        cell.textContent = value;
        tr.append(cell);
      }
      return tr;
    }));
    $('hint').textContent = !p.left || !p.right ? '可从现场点检下载快照，或打开 modbus-cli get 保存的两份快照。'
      : visible.length ? '请核对两次采集是否来自同一设备。' : '当前筛选条件下没有差异。';
  }
  function renderDevices() {
    const groups = new Map();
    $('devices').replaceChildren();
    for (const d of p.devices) {
      if (!groups.has(d.gateway)) {
        const group = document.createElement('div');
        const title = document.createElement('strong');
        title.textContent = d.gateway + ' → ';
        group.append(title);
        groups.set(d.gateway, group);
        $('devices').append(group);
      }
      const button = document.createElement('button');
      button.textContent = [d.slave,d.alias,d.model,d.note,d.evidence].filter(Boolean).join(' · ');
      button.onclick = () => fields.forEach(k => { $(k).value = String(d[k]); });
      groups.get(d.gateway).append(button);
    }
  }
  function render(next) {
    const read = k => next[k] ? W.snapshot(next[k]) : null;
    const a = read('left'), b = read('right');
    diff = a && b ? W.compare(a,b) : [];
    p = next;
    for (const [id,s] of [['leftInfo',a],['rightInfo',b]]) {
      $(id).textContent = s ? s.at + ' · ' + s.points.size + ' 点' : '等待 v1 快照';
    }
    filter();
    renderDevices();
  }
  for (const id of ['open','left','right','scan']) {
    $(id).onclick = () => {
      if (id === 'open' && dirty && !window.confirm('当前项目有未保存的修改，继续打开其他项目？')) return;
      const input = $('file'), version = ++revision;
      input.value = '';
      input.onchange = async () => {
        const f = input.files[0];
        if (!f) return;
        try {
          if (f.size > (id === 'open' ? W.maxProject : W.maxFile)) throw Error('文件过大');
          const raw = new TextDecoder('utf-8', {fatal:true, ignoreBOM:true}).decode(await f.arrayBuffer());
          const next = id === 'open' ? await W.project(W.parse(raw), true)
            : id === 'scan' ? {...p, devices:W.scan(p.devices,$('gateway').value.trim(),raw)} : {...p,[id]:raw};
          if (revision !== version) return;
          render(next);
          dirty = id !== 'open';
          if (!dirty) {
            $('name').value = next.name;
            fields.forEach(k => { $(k).value = ''; });
          }
          message('已载入 ' + f.name);
        } catch (err) { if (revision === version) message(err.message,true); }
      };
      input.click();
    };
  }
  $('name').oninput = changed;
  $('add').onclick = () => {
    try {
      const d = Object.fromEntries(fields.map(k => [k,$(k).value.trim()]));
      p.devices = W.merge(p.devices,{...d,slave:Number(d.slave),evidence:''});
      changed();
      renderDevices();
      message('档案已更新，请另存项目。');
    } catch (err) { message(err.message,true); }
  };
  $('save').onclick = async () => {
    const version = ++revision;
    try {
      const result = await W.project({...p,name:$('name').value});
      const text = JSON.stringify(result);
      if (new Blob([text]).size > W.maxProject) throw Error('项目超过 96 MiB');
      if (version !== revision) return;
      download('project.json',text);
      dirty = false;
      message('已生成项目，请确认浏览器完成下载。');
    } catch (err) { message(err.message,true); }
  };
  $('query').oninput = $('all').onchange = () => filter();
  $('prev').onclick = () => { page--; filter(false); };
  $('next').onclick = () => { page++; filter(false); };
  $('csv').onclick = () => download('diff.csv',W.csv(visible));
  window.addEventListener('beforeunload', e => { if (dirty) { e.preventDefault(); e.returnValue = true; } });
  render(p);
})();
