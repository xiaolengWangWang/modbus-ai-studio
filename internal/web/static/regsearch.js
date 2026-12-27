'use strict';

(() => {
  const dlg = $('regsearch-dialog');
  const openBtn = $('regsearch-open');
  if (!dlg || !openBtn) return;

  let lastBrief = null;
  let lastFetchID = 0;
  let fetchCtrl = null;
  let filterTimer = null;

  function setError(msg) {
    $('rs-error').textContent = msg || '';
  }

  function setStatus(msg) {
    $('rs-status').textContent = msg || '';
  }

  function syncControls(running, hasSnap) {
    $('rs-start').disabled = !!running;
    $('rs-stop').hidden = !running;
    $('rs-refine').disabled = !!running || !hasSnap;
    $('rs-csv').disabled = !!running || !hasSnap;
    $('rs-json').disabled = !!running || !hasSnap;
  }

  function syncFormFields() {
    const autoSlave = $('rs-auto-slave').checked;
    $('rs-from').disabled = !autoSlave;
    $('rs-to').disabled = !autoSlave;
    if ($('rs-probe-addr')) $('rs-probe-addr').disabled = !autoSlave;
    $('rs-slaves').disabled = autoSlave;
    const isFull = $('rs-mode').value === 'full';
    $('rs-range').disabled = isFull;
    $('rs-strategy').disabled = !isFull;
  }

  function parseSlaves(text) {
    return String(text || '')
      .split(',')
      .map((s) => s.trim())
      .filter((s) => s !== '')
      .map((s) => Number(s))
      .filter((n) => Number.isInteger(n));
  }

  async function fetchResults() {
    const filter = $('rs-filter').value || 'nonzero';
    const text = $('rs-text').value.trim();
    const qs = new URLSearchParams({ filter, limit: '500' });
    if (text) qs.set('text', text);
    const reqID = ++lastFetchID;
    if (fetchCtrl) fetchCtrl.abort();
    fetchCtrl = new AbortController();
    try {
      const r = await fetch('/api/regsearch/results?' + qs.toString(), { signal: fetchCtrl.signal });
      let data = null;
      try { data = await r.json(); } catch { /* non-JSON */ }
      if (r.status === 401) {
        if (typeof showLogin === 'function') showLogin('登录已过期，请重新登录');
        throw new Error('请先登录');
      }
      if (!r.ok) throw new Error((data && data.error) || `HTTP ${r.status}`);
      if (reqID !== lastFetchID) return;
      renderResults(data);
    } catch (err) {
      if (err && err.name === 'AbortError') return;
      if (reqID === lastFetchID) setError(err.message);
    }
  }

  async function createReadTable(slave, area, offset, type, order, hexText, scale) {
    setError('');
    const fnMap = { '0x': 1, '1x': 2, '3x': 4, '4x': 3 };
    const fn = fnMap[area] || 3;
    const widthMap = { INT32: 2, UINT32: 2, FLOAT32: 2, INT64: 4, UINT64: 4, FLOAT64: 4 };
    let count = widthMap[type] || 1;
    if ((type === 'STRING' || type === 'HEX') && hexText) {
      const words = String(hexText).trim().split(/\s+/).filter(Boolean).length;
      if (words > 0) count = words;
    }
    const maxCount = (fn === 1 || fn === 2) ? 2000 : 125;
    count = Math.min(count, maxCount, Math.max(1, 65536 - Number(offset)));
    const cfg = {
      name: `发现 S${slave} ${area}+${offset}`,
      slave,
      function: fn,
      address: String(offset),
      count,
      intervalMs: 1000,
    };
    if (fn === 3 || fn === 4) {
      cfg.type = type && type !== 'HEX' && type !== 'STRING' ? type : 'UINT16';
      if (order && type !== 'HEX' && type !== 'STRING') cfg.order = order;
      if (Number.isFinite(scale) && scale > 0 && scale !== 1) cfg.scale = scale;
    }
    try {
      await api('POST', '/api/tables', cfg);
      setStatus(`已创建读取窗口：Slave ${slave} ${area} 偏移 ${offset}（数量 ${count}）`);
    } catch (err) {
      setError('新建读取窗口失败：' + err.message);
    }
  }

  function renderResults(data) {
    const box = $('rs-results');
    box.replaceChildren();
    if (!data || !data.hasSnap) {
      box.append(h('p', { class: 'muted' }, '暂无搜索结果。'));
      return;
    }
    const filter = $('rs-filter').value;
    if (filter === 'error') {
      const spans = data.spans || [];
      if (!spans.length) {
        box.append(h('p', { class: 'muted' }, '无异常段。'));
        return;
      }
      const rows = spans.map((sp) =>
        h('tr', null,
          h('td', null, String(sp.slave)),
          h('td', null, sp.areaName || ''),
          h('td', null, sp.refSpan || ''),
          h('td', null, sp.state || ''),
          h('td', null, sp.excCode ? '0x' + sp.excCode.toString(16).toUpperCase().padStart(2, '0') : '—'),
          h('td', null, String(sp.count || 0)),
        ),
      );
      box.append(h('table', null,
        h('thead', null, h('tr', null,
          h('th', null, '站号'), h('th', null, '区域'), h('th', null, '区间'),
          h('th', null, '状态'), h('th', null, '异常码'), h('th', null, '数量'),
        )),
        h('tbody', null, rows),
      ));
      return;
    }

    const cands = data.candidates || [];
    const entries = data.entries || [];
    const useCands = cands.length > 0;
    const list = useCands ? cands : entries;
    if (!list.length) {
      box.append(h('p', { class: 'muted' }, '当前筛选条件下没有匹配项。'));
      return;
    }

    const rows = list.slice(0, 500).map((item) => {
      const type = useCands ? (item.type || 'UINT16') : (item.areaName === '0x' || item.areaName === '1x' ? 'BOOL' : 'UINT16');
      const order = useCands ? (item.order || '') : '';
      const valText = useCands ? (item.valueText || '') : String(item.raw);
      const hexText = useCands ? (item.hex || '') : Number(item.raw || 0).toString(16).toUpperCase().padStart(4, '0');
      const note = item.changed
        ? (item.prevValueText ? `变化 (${item.prevValueText}→${valText})` : '变化')
        : (item.batchOnly && item.zero ? '批量全0' : '');
      const btn = h('button', {
        type: 'button',
        class: 'ghost',
        onclick: () => createReadTable(item.slave, item.areaName, item.offset, type, order, hexText, useCands ? item.scale : 1),
      }, '新建窗口');
      return h('tr', null,
        h('td', null, String(item.slave)),
        h('td', null, item.areaName || ''),
        h('td', null, item.ref || String(item.offset)),
        h('td', null, type + (order ? ' ' + order : '')),
        h('td', null, valText),
        h('td', null, hexText),
        h('td', null, note),
        h('td', null, btn),
      );
    });

    const totalShown = useCands ? (data.totalCandidates || list.length) : (data.totalEntries || list.length);
    if (data.truncatedView || totalShown > list.length) {
      box.append(h('p', { class: 'muted' }, `共 ${totalShown} 项，页面展示前 ${list.length} 项，完整内容请导出 CSV 或缩小筛选范围。`));
    }
    box.append(h('table', null,
      h('thead', null, h('tr', null,
        h('th', null, '站号'), h('th', null, '区域'), h('th', null, '地址'),
        h('th', null, '类型'), h('th', null, '值'), h('th', null, 'Hex'),
        h('th', null, '标记'), h('th', null, '操作'),
      )),
      h('tbody', null, rows),
    ));
  }

  window.onRegSearchState = (brief) => {
    const prevRunning = lastBrief && lastBrief.running;
    const prevID = lastBrief && lastBrief.id;
    lastBrief = brief || null;
    if (!brief) {
      syncControls(false, false);
      return;
    }
    syncControls(brief.running, brief.hasSnap);
    if (brief.progress) setStatus(brief.progress);
    setError(brief.error || '');
    if (dlg.open && brief.hasSnap && (!brief.running && (prevRunning || prevID !== brief.id))) {
      fetchResults();
    }
  };

  $('rs-auto-slave').addEventListener('change', syncFormFields);
  $('rs-mode').addEventListener('change', syncFormFields);
  syncFormFields();

  openBtn.addEventListener('click', () => {
    setError('');
    syncFormFields();
    if (!dlg.open) dlg.showModal();
    if (lastBrief && lastBrief.hasSnap && !lastBrief.running) fetchResults();
  });
  $('regsearch-close').addEventListener('click', () => dlg.close());

  $('regsearch-form').addEventListener('submit', async (ev) => {
    ev.preventDefault();
    setError('');
    const autoSlave = $('rs-auto-slave').checked;
    const fromRaw = $('rs-from').value.trim();
    const toRaw = $('rs-to').value.trim();
    const tolRaw = $('rs-tol').value.trim();
    const payload = {
      autoScanSlaves: autoSlave,
      from: fromRaw === '' ? 1 : Number(fromRaw),
      to: toRaw === '' ? 247 : Number(toRaw),
      probeAddress: $('rs-probe-addr') ? $('rs-probe-addr').value.trim() : '',
      slaves: autoSlave ? [] : parseSlaves($('rs-slaves').value),
      mode: $('rs-mode').value,
      range: $('rs-range').value.trim(),
      strategy: $('rs-strategy').value,
      areas: $('rs-areas').value.trim() || '3,4',
      value: $('rs-value').value.trim(),
      tolerance: tolRaw === '' ? 0 : Number(tolRaw),
      tryCommonScales: $('rs-scales').checked,
      hex: $('rs-hex') ? $('rs-hex').value.trim() : '',
      needle: $('rs-needle').value.trim(),
    };
    try {
      const brief = await api('POST', '/api/regsearch', payload);
      window.onRegSearchState(brief);
    } catch (err) {
      setError(err.message);
    }
  });

  $('rs-stop').addEventListener('click', async () => {
    try { await api('POST', '/api/regsearch/stop', {}); } catch (err) { setError(err.message); }
  });

  $('rs-refine').addEventListener('click', async () => {
    setError('');
    const payload = {
      filter: $('rs-filter').value || 'nonzero',
      delta: $('rs-delta').value || 'changed',
      target: Number($('rs-value').value) || 0,
      tolerance: Number($('rs-tol').value) || 0,
    };
    try {
      const brief = await api('POST', '/api/regsearch/refine', payload);
      window.onRegSearchState(brief);
    } catch (err) {
      setError(err.message);
    }
  });

  $('rs-filter').addEventListener('change', () => { if (lastBrief && lastBrief.hasSnap) fetchResults(); });
  $('rs-text').addEventListener('input', () => {
    if (!lastBrief || !lastBrief.hasSnap) return;
    clearTimeout(filterTimer);
    filterTimer = setTimeout(fetchResults, 150);
  });

  $('rs-csv').addEventListener('click', () => {
    const qs = new URLSearchParams({ format: 'csv', filter: $('rs-filter').value || 'nonzero' });
    const text = $('rs-text').value.trim();
    if (text) qs.set('text', text);
    window.location.href = '/api/regsearch/export?' + qs.toString();
  });

  $('rs-json').addEventListener('click', () => {
    window.location.href = '/api/regsearch/export?format=json';
  });
})();
