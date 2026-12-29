'use strict';

(() => {
  const dlg = $('regsearch-dialog');
  const openBtn = $('regsearch-open');
  if (!dlg || !openBtn) return;

  const PREF_KEY = 'modbus-ai-regsearch-prefs-v1';
  let lastBrief = null;
  let lastData = null;
  let lastFetchID = 0;
  let fetchCtrl = null;
  let filterTimer = null;
  let sortBy = 'addr';
  let sortDir = 'asc';
  const selectedKeys = new Set();
  let activeRowKey = '';

  function setError(msg) {
    $('rs-error').textContent = msg || '';
  }

  function setStatus(msg) {
    $('rs-status').textContent = msg || '';
  }

  function loadPrefs() {
    try {
      const raw = localStorage.getItem(PREF_KEY);
      if (!raw) return;
      const p = JSON.parse(raw);
      if (typeof p.autoSlave === 'boolean') $('rs-auto-slave').checked = p.autoSlave;
      if (p.from != null) $('rs-from').value = String(p.from);
      if (p.to != null) $('rs-to').value = String(p.to);
      if (p.slaves != null) $('rs-slaves').value = String(p.slaves);
      if (p.mode) $('rs-mode').value = p.mode;
      if (p.range != null) $('rs-range').value = String(p.range);
      if (p.strategy) $('rs-strategy').value = p.strategy;
      if (p.areas != null) $('rs-areas').value = String(p.areas);
      if (p.probeAddr != null && $('rs-probe-addr')) $('rs-probe-addr').value = String(p.probeAddr);
      if (p.chunk != null && $('rs-chunk')) $('rs-chunk').value = String(p.chunk);
      if (p.delay != null && $('rs-delay')) $('rs-delay').value = String(p.delay);
    } catch { /* ignore storage errors */ }
  }

  function savePrefs() {
    try {
      localStorage.setItem(PREF_KEY, JSON.stringify({
        autoSlave: $('rs-auto-slave').checked,
        from: $('rs-from').value,
        to: $('rs-to').value,
        slaves: $('rs-slaves').value,
        mode: $('rs-mode').value,
        range: $('rs-range').value,
        strategy: $('rs-strategy').value,
        areas: $('rs-areas').value,
        probeAddr: $('rs-probe-addr') ? $('rs-probe-addr').value : '',
        chunk: $('rs-chunk') ? $('rs-chunk').value : '',
        delay: $('rs-delay') ? $('rs-delay').value : '',
      }));
    } catch { /* ignore storage errors */ }
  }

  function syncControls(running, hasSnap, canResume) {
    if ($('rs-scan-slaves')) $('rs-scan-slaves').disabled = !!running;
    $('rs-start').disabled = !!running;
    $('rs-stop').hidden = !running;
    if ($('rs-resume')) $('rs-resume').disabled = !!running || !canResume;
    if ($('rs-quick-changed')) $('rs-quick-changed').disabled = !!running || !hasSnap;
    for (const btn of dlg.querySelectorAll('[data-rs-delta]')) btn.disabled = !!running || !hasSnap;
    $('rs-undo').disabled = !!running || !lastBrief?.canUndo;
    $('rs-refine').disabled = !!running || !hasSnap;
    if ($('rs-batch-tables')) $('rs-batch-tables').disabled = !!running || !hasSnap;
    if ($('rs-import-points')) $('rs-import-points').disabled = !!running || !hasSnap;
    $('rs-csv').disabled = !!running || !hasSnap;
    if ($('rs-md')) $('rs-md').disabled = !!running || !hasSnap;
    $('rs-json').disabled = !!running || !hasSnap;
    if ($('rs-copy')) $('rs-copy').disabled = !!running || !hasSnap;
  }

  function renderSlavePicker(hits) {
    const picker = $('rs-slave-picker');
    if (!picker) return;
    if (!hits || !hits.length) {
      picker.hidden = true;
      picker.replaceChildren();
      return;
    }
    const boxes = hits.map((x) => {
      const cb = h('input', { type: 'checkbox', value: String(x.slave), checked: true });
      return h('label', null, cb, ` Slave ${x.slave} (${Number(x.rttMs || 0).toFixed(1)}ms)`);
    });
    const scanSelBtn = h('button', {
      type: 'button',
      class: 'primary',
      onclick: async () => {
        const picked = Array.from(picker.querySelectorAll('input[type=checkbox]:checked'))
          .map((el) => Number(el.value))
          .filter((n) => Number.isInteger(n) && n >= 1 && n <= 255);
        if (!picked.length) {
          setError('请至少勾选一个已发现的站号');
          return;
        }
        $('rs-auto-slave').checked = false;
        $('rs-slaves').value = picked.join(', ');
        syncFormFields();
        await startSearch(false);
      },
    }, '扫描已选站号');
    const allBtn = h('button', {
      type: 'button',
      class: 'ghost',
      onclick: () => picker.querySelectorAll('input[type=checkbox]').forEach((cb) => { cb.checked = true; }),
    }, '全选');
    const noneBtn = h('button', {
      type: 'button',
      class: 'ghost',
      onclick: () => picker.querySelectorAll('input[type=checkbox]').forEach((cb) => { cb.checked = false; }),
    }, '清空');
    picker.replaceChildren(
      h('strong', null, `阶段 1 发现 ${hits.length} 个站号：`),
      ...boxes,
      allBtn,
      noneBtn,
      scanSelBtn,
    );
    picker.hidden = false;
  }

  function renderSummary(brief) {
    const sumEl = $('rs-summary');
    if (!sumEl) return;
    if (!brief || !brief.hasSnap || !brief.summary) {
      sumEl.hidden = true;
      renderSlavePicker([]);
      return;
    }
    const s = brief.summary;
    const chips = [
      h('span', { class: 'rs-chip' }, `站号 ${s.slavesScanned || 0}`),
      h('span', { class: 'rs-chip ok' }, `可用 ${s.readableEntries || 0}`),
      h('span', { class: 'rs-chip ok' }, `非 0：${s.nonZeroEntries || 0}`),
      h('span', { class: 'rs-chip' }, `全 0：${s.zeroEntries || 0}`),
      h('span', { class: s.errorSpans ? 'rs-chip err' : 'rs-chip' }, `异常段 ${s.errorSpans || 0}`),
      h('span', { class: 'rs-chip' }, `请求 ${s.requests || 0}`),
    ];
    if (s.strategy === 'fast') chips.push(h('span', {class:'rs-chip'}, '快速探查可能遗漏孤立地址'));
    if (brief.canResume) {
      chips.push(h('span', { class: 'rs-chip err' }, '可断点续扫'));
    }
    sumEl.replaceChildren(...chips);
    sumEl.hidden = false;
    renderSlavePicker(brief.slaveHits || []);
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

  function currentFilterParams() {
    const qs = new URLSearchParams({ filter: $('rs-filter').value || 'nonzero' });
    const text = $('rs-text').value.trim();
    if (text) qs.set('text', text);
    const sl = $('rs-filter-slave') ? $('rs-filter-slave').value : '';
    if (sl) qs.set('slave', sl);
    const ar = $('rs-filter-area') ? $('rs-filter-area').value : '';
    if (ar) qs.set('area', ar);
    const mn = $('rs-min') ? $('rs-min').value.trim() : '';
    if (mn !== '') qs.set('min', mn);
    const mx = $('rs-max') ? $('rs-max').value.trim() : '';
    if (mx !== '') qs.set('max', mx);
    if (sortBy) qs.set('sort', sortBy);
    if (sortDir) qs.set('dir', sortDir);
    return qs;
  }

  function currentActionPayload() {
    return {
      filter: $('rs-filter').value || 'nonzero',
      text: $('rs-text').value.trim(),
      slave: $('rs-filter-slave') && $('rs-filter-slave').value ? Number($('rs-filter-slave').value) : 0,
      area: $('rs-filter-area') ? $('rs-filter-area').value : '',
      min: $('rs-min') ? $('rs-min').value.trim() : '',
      max: $('rs-max') ? $('rs-max').value.trim() : '',
      sort: sortBy,
      dir: sortDir,
      keys: Array.from(selectedKeys),
    };
  }

  function updateSlaveDropdown(slaves) {
    const sel = $('rs-filter-slave');
    if (!sel) return;
    const prev = sel.value;
    const opts = [h('option', { value: '' }, '全部站号')];
    for (const id of slaves || []) {
      opts.push(h('option', { value: String(id) }, `Slave ${id}`));
    }
    sel.replaceChildren(...opts);
    if (prev && Array.from(sel.options).some((o) => o.value === prev)) {
      sel.value = prev;
    } else {
      sel.value = '';
    }
  }

  function updateSelBadge(totalCount) {
    const el = $('rs-sel-count');
    if (!el) return;
    if (selectedKeys.size > 0) {
      el.textContent = `已选 ${selectedKeys.size} / ${totalCount} 项`;
    } else {
      el.textContent = `${totalCount} 项`;
    }
  }

  async function fetchDecodePreview(slave, area, offset) {
    const box = $('rs-decode-box');
    if (!box) return;
    try {
      const qs = new URLSearchParams({ slave: String(slave), area, offset: String(offset) });
      const data = await api('GET', '/api/regsearch/decode?' + qs.toString());
      const items = (data && data.items) || [];
      if (!items.length) {
        box.hidden = true;
        return;
      }
      box.replaceChildren(
        h('strong', null, `选中行多类型即时解码预览（零发包）：Slave ${slave} · ${area} · ${data.ref || offset}（偏移 ${offset}）`),
        h('div', { class: 'rs-decode-grid' },
          ...items.map((it) => h('div', { class: 'rs-decode-item' }, h('span', { class: 'muted' }, it.label + '：'), it.value)),
        ),
      );
      box.hidden = false;
    } catch {
      box.hidden = true;
    }
  }

  const pageSize = 500;
  let currentPage = 1;
  $('rs-prev').onclick = () => fetchResults(currentPage - 1);
  $('rs-next').onclick = () => fetchResults(currentPage + 1);
  $('rs-page').onchange = () => fetchResults(Math.min(Number($('rs-page').max), Math.max(1, Math.floor(Number($('rs-page').value) || 1))));
  async function fetchResults(page = 1) {
    const qs = currentFilterParams();
    qs.set('limit', String(pageSize));
    qs.set('offset', String((page - 1) * pageSize));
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
      const total = $('rs-filter').value === 'error' ? data.totalSpans : (data.totalCandidates || data.totalEntries || 0);
      const pages = Math.max(1, Math.ceil(total / pageSize));
      if (page > pages) return fetchResults(pages);
      currentPage = page;
      $('rs-pages').hidden = pages <= 1;
      $('rs-page').max = String(pages);
      $('rs-page').value = String(page);
      $('rs-prev').disabled = page <= 1;
      $('rs-next').disabled = page >= pages;
      $('rs-page-count').textContent = '共 ' + pages + ' 页 · ' + total + ' 项 · 勾选仅限本页，未勾选时导出全部筛选结果';
      $('rs-results').scrollTop = 0;
      lastData = data;
      updateSlaveDropdown(data.availableSlaves || []);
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

  function makeSortHeader(label, key) {
    const arrow = sortBy === key ? (sortDir === 'desc' ? ' ↓' : ' ↑') : '';
    return h('th', {
      class: 'rs-sort',
      onclick: () => {
        if (sortBy === key) {
          sortDir = sortDir === 'asc' ? 'desc' : 'asc';
        } else {
          sortBy = key;
          sortDir = 'asc';
        }
        if (lastBrief && lastBrief.hasSnap) fetchResults();
      },
    }, label + arrow);
  }

  function rowKeyOf(kind, item) {
    if (kind === 'sp') return `sp:${item.slave}:${item.area}:${item.start}:${item.end}`;
    if (kind === 'c') return `c:${item.slave}:${item.area}:${item.offset}:${item.type || ''}:${item.order || ''}`;
    return `e:${item.slave}:${item.area}:${item.offset}`;
  }

  function renderResults(data) {
    const box = $('rs-results');
    const decodeBox = $('rs-decode-box');
    box.replaceChildren();
    if (decodeBox) decodeBox.hidden = true;
    if (!data || !data.hasSnap) {
      selectedKeys.clear();
      updateSelBadge(0);
      box.append(h('p', { class: 'muted' }, '暂无搜索结果。'));
      return;
    }
    const filter = $('rs-filter').value;
    if (filter === 'error') {
      const spans = data.spans || [];
      const liveKeys = new Set(spans.map((sp) => rowKeyOf('sp', sp)));
      for (const k of Array.from(selectedKeys)) if (!liveKeys.has(k)) selectedKeys.delete(k);
      updateSelBadge(spans.length);
      if (!spans.length) {
        box.append(h('p', { class: 'muted' }, '无异常段。'));
        return;
      }
      const allCb = h('input', {
        type: 'checkbox',
        checked: spans.length > 0 && selectedKeys.size === spans.length,
        onchange: () => {
          if (allCb.checked) spans.forEach((sp) => selectedKeys.add(rowKeyOf('sp', sp)));
          else selectedKeys.clear();
          renderResults(data);
        },
      });
      const rows = spans.map((sp) => {
        const k = rowKeyOf('sp', sp);
        const cb = h('input', {
          type: 'checkbox',
          checked: selectedKeys.has(k),
          onchange: (ev) => {
            ev.stopPropagation();
            if (cb.checked) selectedKeys.add(k); else selectedKeys.delete(k);
            updateSelBadge(spans.length);
          },
        });
        return h('tr', null,
          h('td', null, cb),
          h('td', null, String(sp.slave)),
          h('td', null, sp.areaName || ''),
          h('td', null, sp.refSpan || ''),
          h('td', null, sp.state || ''),
          h('td', null, sp.excCode ? '0x' + sp.excCode.toString(16).toUpperCase().padStart(2, '0') : '—'),
          h('td', null, String(sp.count || 0)),
        );
      });
      box.append(h('table', null,
        h('thead', null, h('tr', null,
          h('th', null, allCb),
          makeSortHeader('站号', 'slave'),
          makeSortHeader('区域', 'area'),
          makeSortHeader('区间', 'addr'),
          makeSortHeader('状态', 'note'),
          makeSortHeader('异常码', 'hex'),
          makeSortHeader('数量', 'value'),
        )),
        h('tbody', null, rows),
      ));
      return;
    }

    const cands = data.candidates || [];
    const entries = data.entries || [];
    const useCands = cands.length > 0;
    const list = useCands ? cands : entries;
    const kind = useCands ? 'c' : 'e';
    const liveKeys = new Set(list.map((it) => rowKeyOf(kind, it)));
    for (const k of Array.from(selectedKeys)) if (!liveKeys.has(k)) selectedKeys.delete(k);
    updateSelBadge(list.length);
    if (!list.length) {
      box.append(h('p', { class: 'muted' }, '当前筛选条件下没有匹配项。'));
      return;
    }

    const allCb = h('input', {
      type: 'checkbox',
      checked: list.length > 0 && selectedKeys.size === list.length,
      onchange: () => {
        if (allCb.checked) list.forEach((it) => selectedKeys.add(rowKeyOf(kind, it)));
        else selectedKeys.clear();
        renderResults(data);
      },
    });

    const rows = list.map((item) => {
      const k = rowKeyOf(kind, item);
      const type = useCands ? (item.type || 'UINT16') : (item.areaName === '0x' || item.areaName === '1x' ? 'BOOL' : 'UINT16');
      const order = useCands ? (item.order || '') : '';
      const valText = useCands ? (item.valueText || '') : String(item.raw);
      const hexText = useCands ? (item.hex || '') : Number(item.raw || 0).toString(16).toUpperCase().padStart(4, '0');
      const bits = Array.from({length:16}, (_,i) => i).filter(i => item.toggleMask & (1 << i));
      const note = bits.length ? 'Bit ' + bits.join(',') : item.changed
        ? (item.prevValueText ? `变化 (${item.prevValueText}→${valText})` : (item.prevRaw != null ? item.prevRaw + '→' + valText : '变化'))
        : (item.batchOnly && item.zero ? '批量全0' : '');
      const cb = h('input', {
        type: 'checkbox',
        checked: selectedKeys.has(k),
        onclick: (ev) => ev.stopPropagation(),
        onchange: () => {
          if (cb.checked) selectedKeys.add(k); else selectedKeys.delete(k);
          updateSelBadge(list.length);
        },
      });
      const btn = h('button', {
        type: 'button',
        class: 'ghost',
        onclick: (ev) => {
          ev.stopPropagation();
          createReadTable(item.slave, item.areaName, item.offset, type, order, hexText, useCands ? item.scale : 1);
        },
      }, '新建窗口');
      const tr = h('tr', {
        class: activeRowKey === k ? 'rs-active' : '',
        onclick: () => {
          activeRowKey = k;
          box.querySelectorAll('tbody tr.rs-active').forEach((el) => el.classList.remove('rs-active'));
          tr.classList.add('rs-active');
          fetchDecodePreview(item.slave, item.areaName, item.offset);
        },
      },
        h('td', null, cb),
        h('td', null, String(item.slave)),
        h('td', null, item.areaName || ''),
        h('td', null, item.ref || String(item.offset)),
        h('td', null, type + (order ? ' ' + order : '')),
        h('td', null, valText),
        h('td', null, hexText),
        h('td', null, note),
        h('td', null, btn),
      );
      return tr;
    });

    box.append(h('table', null,
      h('thead', null, h('tr', null,
        h('th', null, allCb),
        makeSortHeader('站号', 'slave'),
        makeSortHeader('区域', 'area'),
        makeSortHeader('地址', 'addr'),
        makeSortHeader('类型', 'type'),
        makeSortHeader('值', 'value'),
        makeSortHeader('Hex', 'hex'),
        makeSortHeader('标记', 'note'),
        h('th', null, '操作'),
      )),
      h('tbody', null, rows),
    ));
  }

  window.onRegSearchState = (brief) => {
    const prevRunning = lastBrief && lastBrief.running;
    const prevID = lastBrief && lastBrief.id;
    lastBrief = brief || null;
    if (!brief) {
      syncControls(false, false, false);
      return;
    }
    syncControls(brief.running, brief.hasSnap, brief.canResume);
    renderSummary(brief);
    if (brief.progress) setStatus(brief.progress);
    setError(brief.error || '');
    if (!brief.running && !brief.error && !brief.stopped && (prevRunning || prevID !== brief.id)
        && (brief.mode === 'refine' || brief.mode === 'undo')) {
      $('rs-filter').value = 'usable';
      for (const id of ['rs-min','rs-max','rs-text']) $(id).value = '';
    }
    if (dlg.open && brief.hasSnap && (!brief.running && (prevRunning || prevID !== brief.id))) {
      selectedKeys.clear();
      fetchResults();
    }
  };

  async function startSearch(slavesOnly) {
    setError('');
    savePrefs();
    const autoSlave = $('rs-auto-slave').checked;
    const fromRaw = $('rs-from').value.trim();
    const toRaw = $('rs-to').value.trim();
    const tolRaw = $('rs-tol').value.trim();
    const payload = {
      autoScanSlaves: slavesOnly ? true : autoSlave,
      slavesOnly: !!slavesOnly,
      from: fromRaw === '' ? 1 : Number(fromRaw),
      to: toRaw === '' ? 247 : Number(toRaw),
      probeAddress: $('rs-probe-addr') ? $('rs-probe-addr').value.trim() : '',
      slaves: (slavesOnly || autoSlave) ? [] : parseSlaves($('rs-slaves').value),
      mode: $('rs-mode').value,
      range: $('rs-range').value.trim(),
      strategy: $('rs-strategy').value,
      areas: $('rs-areas').value.trim() || '3,4',
      value: $('rs-value').value.trim(),
      tolerance: tolRaw === '' ? 0 : Number(tolRaw),
      tryCommonScales: $('rs-scales').checked,
      hex: $('rs-hex') ? $('rs-hex').value.trim() : '',
      needle: $('rs-needle').value.trim(),
      chunkRegs: $('rs-chunk') && $('rs-chunk').value.trim() !== '' ? Number($('rs-chunk').value) : 0,
      requestDelayMs: $('rs-delay') && $('rs-delay').value.trim() !== '' ? Number($('rs-delay').value) : 0,
    };
    try {
      const brief = await api('POST', '/api/regsearch', payload);
      window.onRegSearchState(brief);
    } catch (err) {
      setError(err.message);
    }
  }

  loadPrefs();
  $('rs-auto-slave').addEventListener('change', syncFormFields);
  $('rs-mode').addEventListener('change', syncFormFields);
  dlg.querySelectorAll('[data-rs-preset]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const p = btn.getAttribute('data-rs-preset');
      if (p === 'full' || p === 'fast') {
        $('rs-mode').value = 'full';
        $('rs-strategy').value = p === 'fast' ? 'fast' : 'exact';
        $('rs-areas').value = '1,2,3,4';
        $('rs-filter').value = 'usable';
        for (const id of ['rs-text','rs-min','rs-max','rs-filter-area','rs-filter-slave','rs-value','rs-hex','rs-needle']) $(id).value = '';
        if (lastBrief?.hasSnap) fetchResults();
      } else {
        $('rs-mode').value = 'segmented';
        $('rs-range').value = p;
      }
      syncFormFields();
    });
  });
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
    await startSearch(false);
  });

  if ($('rs-scan-slaves')) {
    $('rs-scan-slaves').addEventListener('click', async () => {
      await startSearch(true);
    });
  }

  $('rs-stop').addEventListener('click', async () => {
    try { await api('POST', '/api/regsearch/stop', {}); } catch (err) { setError(err.message); }
  });

  if ($('rs-resume')) {
    $('rs-resume').addEventListener('click', async () => {
      setError('');
      try {
        const brief = await api('POST', '/api/regsearch/resume', {});
        window.onRegSearchState(brief);
      } catch (err) {
        setError(err.message);
      }
    });
  }

  async function refine(delta) {
    setError('');
    if (!$('rs-wait').reportValidity() || !$('rs-timeout').reportValidity()) return;
    if (delta === 'eq' && !$('rs-value').value.trim()) {
      setError('请先填写目标值');
      return;
    }
    try {
      const brief = await api('POST', '/api/regsearch/refine?' + currentFilterParams(), {
        filter: $('rs-filter').value, delta,
        waitMs: Number($('rs-wait').value), timeoutMs: Number($('rs-timeout').value),
        target: Number($('rs-value').value) || 0,
        tolerance: Number($('rs-tol').value) || 0,
      });
      window.onRegSearchState(brief);
    } catch (err) {
      setError(err.message);
    }
  }
  for (const btn of dlg.querySelectorAll('[data-rs-delta]')) {
    btn.addEventListener('click', () => refine(btn.dataset.rsDelta));
  }
  $('rs-quick-changed').addEventListener('click', () => refine('changed'));
  $('rs-refine').addEventListener('click', () => refine($('rs-delta').value));
  $('rs-undo').addEventListener('click', async () => {
    try {
      window.onRegSearchState(await api('POST', '/api/regsearch/undo', {id: lastBrief.id}));
    } catch (err) {
      setError(err.message);
    }
  });

  const scheduleFetch = () => {
    if (!lastBrief || !lastBrief.hasSnap) return;
    clearTimeout(filterTimer);
    filterTimer = setTimeout(fetchResults, 150);
  };
  $('rs-filter').addEventListener('change', () => { if (lastBrief && lastBrief.hasSnap) fetchResults(); });
  if ($('rs-filter-slave')) $('rs-filter-slave').addEventListener('change', () => { if (lastBrief && lastBrief.hasSnap) fetchResults(); });
  if ($('rs-filter-area')) $('rs-filter-area').addEventListener('change', () => { if (lastBrief && lastBrief.hasSnap) fetchResults(); });
  if ($('rs-min')) $('rs-min').addEventListener('input', scheduleFetch);
  if ($('rs-max')) $('rs-max').addEventListener('input', scheduleFetch);
  $('rs-text').addEventListener('input', scheduleFetch);

  if ($('rs-batch-tables')) {
    $('rs-batch-tables').addEventListener('click', async () => {
      setError('');
      try {
        const res = await api('POST', '/api/regsearch/batch-tables', currentActionPayload());
        setStatus(`已按连续可读区间批量新建 ${res.created || 0} 个读取表` + (res.skipped ? `（跳过 ${res.skipped} 个）` : ''));
      } catch (err) {
        setError(err.message);
      }
    });
  }

  if ($('rs-import-points')) {
    $('rs-import-points').addEventListener('click', async () => {
      setError('');
      try {
        const res = await api('POST', '/api/regsearch/import-points', currentActionPayload());
        setStatus(`已导入点表：共 ${res.points || 0} 个测点，生成 ${res.tables || 0} 个读取表（Slave ${res.slave || 1}）`);
      } catch (err) {
        setError(err.message);
      }
    });
  }

  function exportUrl(format) {
    const qs = currentFilterParams();
    qs.set('format', format);
    if (selectedKeys.size > 0) {
      qs.set('keys', Array.from(selectedKeys).join(','));
    }
    return '/api/regsearch/export?' + qs.toString();
  }

  $('rs-csv').addEventListener('click', () => { window.location.href = exportUrl('csv'); });
  if ($('rs-md')) $('rs-md').addEventListener('click', () => { window.location.href = exportUrl('md'); });
  $('rs-json').addEventListener('click', () => { window.location.href = '/api/regsearch/export?format=json'; });

  if ($('rs-copy')) {
    $('rs-copy').addEventListener('click', async () => {
      if (!lastData || !lastData.hasSnap) return;
      const filter = $('rs-filter').value || 'nonzero';
      const lines = [];
      const hasSel = selectedKeys.size > 0;
      if (filter === 'error') {
        lines.push('站号\t区域\t区间\t数量\t状态\t异常码');
        for (const sp of lastData.spans || []) {
          if (hasSel && !selectedKeys.has(rowKeyOf('sp', sp))) continue;
          const exc = sp.excCode ? '0x' + sp.excCode.toString(16).toUpperCase().padStart(2, '0') : '';
          lines.push([sp.slave, sp.areaName || '', sp.refSpan || '', sp.count || 0, sp.state || '', exc].join('\t'));
        }
      } else {
        const cands = lastData.candidates || [];
        const entries = lastData.entries || [];
        const useCands = cands.length > 0;
        const kind = useCands ? 'c' : 'e';
        const list = useCands ? cands : entries;
        lines.push('站号\t区域\t地址\t类型\t值\tHex');
        for (const item of list) {
          if (hasSel && !selectedKeys.has(rowKeyOf(kind, item))) continue;
          const typ = useCands ? ((item.type || 'UINT16') + (item.order ? ' ' + item.order : '')) : (item.areaName === '0x' || item.areaName === '1x' ? 'BOOL' : 'UINT16');
          const val = useCands ? (item.valueText || '') : String(item.raw);
          const hex = useCands ? (item.hex || '') : Number(item.raw || 0).toString(16).toUpperCase().padStart(4, '0');
          lines.push([item.slave, item.areaName || '', item.ref || item.offset, typ, val, hex].join('\t'));
        }
      }
      try {
        await navigator.clipboard.writeText(lines.join('\n') + '\n');
        setStatus(`已复制 ${Math.max(0, lines.length - 1)} 条结果到剪贴板。`);
      } catch (err) {
        setError('复制失败：' + (err && err.message ? err.message : '浏览器未授权剪贴板'));
      }
    });
  }
})();
