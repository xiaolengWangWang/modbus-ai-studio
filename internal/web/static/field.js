'use strict';

(() => {
  const dialog = $('field');
  const tabs = dialog.querySelectorAll('[data-field]');
  const scope = $('field-table');
  const field = key => $('export-' + key);
  let active, revision = 0, checklist, config, page = 0;

  function message(text = '', error = false) {
    $('field-message').textContent = text;
    $('field-message').className = error ? 'error' : 'muted';
  }

  // Ignore slow responses after a tab, window or profile change.
  function invalidate() {
    revision++;
    checklist = config = null;
    $('health-result').replaceChildren();
    $('check-result').hidden = true;
    $('check-grid').replaceChildren();
    field('result').hidden = true;
    field('preview').textContent = '';
    field('issues').replaceChildren();
    message();
  }

  async function request(path, body, renderResult) {
    invalidate();
    const current = revision;
    message('正在读取…');
    try {
      const data = await api(body ? 'POST' : 'GET', '/api/' + path, body);
      if (current !== revision || !dialog.open) return;
      message();
      renderResult(data);
    } catch (err) {
      if (current === revision) message(err.message, true);
    }
  }

  function download(filename, data) {
    const url = URL.createObjectURL(new Blob([data], {type: 'application/octet-stream'}));
    const link = h('a', {download: filename, href: url});
    link.click();
    setTimeout(() => URL.revokeObjectURL(url), 30000);
  }

  function grid(headers, rows) {
    return h('table', {}, h('thead', {}, h('tr', {}, headers.map(x => h('th', {scope: 'col'}, x)))),
      h('tbody', {}, rows.map(cells => h('tr', {}, cells.map(x => h('td', {}, x))))));
  }

  function health() {
    request('health', null, ({report, text}) => {
      const profiles = report.Profiles || [];
      const count = profiles.reduce((n, p) => n + p.Attempts, 0);
      const ms = n => n > 0 ? (n / 1e6).toFixed(2) : '—';
      const percent = n => (100 * n).toFixed(1) + '%';
      const detail = p => Object.entries(p.ExceptionCodes || {}).map(([k, v]) =>
        '0x' + Number(k).toString(16).padStart(2, '0') + ' × ' + v).join('，');
      const box = $('health-result');
      box.append(h('p', {}, h('strong', {class: 'field-grade', 'data-status': report.Grade}, report.Grade),
        ' · ' + count + ' 次请求 · 晚到 ' + report.Late + ' · 不匹配 ' + report.Unexpected));
      if (report.Findings?.length) box.append(h('ul', {}, report.Findings.map(f => h('li', {}, f))));
      if (!profiles.length) {
        box.append(h('p', {class: 'muted'}, '暂无请求样本，等待轮询后刷新。'));
        return;
      }
      box.append(h('div', {class: 'field-scroll'}, grid(
        ['站号', '功能码', '次数', '成功率', '超时率', '校验错误', 'P50 ms', 'P95 ms', 'P99 ms', '非标准', '连接错误', '异常及代码'],
        profiles.map(p => [p.Slave, 'FC ' + p.FC.toString(16).toUpperCase().padStart(2, '0'), p.Attempts,
          percent(p.SuccessRate), percent(p.TimeoutRate), p.ChecksumErrors, ms(p.P50), ms(p.P95), ms(p.P99),
          p.Nonstandard, p.ConnectionErrors, [p.Exceptions, detail(p)].join(' ')]))));
      box.append(h('button', {onclick: () => download('link-health.txt', text)}, '下载完整统计'));
    });
  }

  function showRows() {
    if (!checklist) return;
    const status = $('check-filter').value;
    const search = $('check-search').value.trim().toLowerCase();
    const rows = checklist.report.Rows.filter(row => (!status || row.Status === status) &&
      (!search || [row.Window, row.Key.SlaveID, row.Key.Name, row.Reason].join(' ').toLowerCase().includes(search)));
    const pages = Math.ceil(rows.length / 100);
    page = Math.max(0, Math.min(page, pages - 1));
    $('check-pages').hidden = pages <= 1;
    $('check-prev').disabled = page === 0;
    $('check-next').disabled = page + 1 >= pages;
    $('check-page').textContent = (page + 1) + ' / ' + pages;
    const box = $('check-grid');
    box.replaceChildren(rows.length ? grid(['状态', '窗口', '站号', '点位', '读数', '最近成功', '说明'],
      rows.slice(page * 100, page * 100 + 100).map(r => [
        h('strong', {'data-status': r.Status}, r.Status), r.Window, r.Key.SlaveID, r.Key.Name,
        r.Status === '失败' ? '—' : r.Value + r.Unit,
        r.LastOK.startsWith('0001-') ? '—' : new Date(r.LastOK).toLocaleString(), r.Reason || '—',
      ])) : h('p', {class: 'muted'}, '当前筛选条件下没有点位。'));
    box.scrollTop = 0;
  }

  function check() {
    request('checklist', {table: +scope.value, options: {
      warnZero: $('check-zero').checked, warnUnchanged: $('check-stuck').checked,
    }}, result => {
      checklist = result;
      page = 0;
      $('check-total').textContent = result.summary;
      $('check-digest').textContent = new Date(result.report.GeneratedAt).toLocaleString() + ' · SHA-256 ' + result.report.PayloadSHA256;
      $('check-result').hidden = false;
      showRows();
    });
  }

  function targetFields() {
    const csv = field('target').value === 'viscada';
    const serial = field('mode').value === 'rtu';
    for (const key of ['device', 'slave', 'poll', 'mode', 'address']) field(key).disabled = csv;
    for (const key of ['baud', 'frame']) field(key).disabled = csv || !serial;
    field('address').placeholder = serial ? '/dev/ttyUSB0' : '192.168.1.10:502';
    field('tip').textContent = csv ? '14 列，零基偏移，UTF-8 BOM。'
      : !field('mode').value ? '请选择 TCP 或 RTU，并核对目标地址。'
      : field('target').value === 'nodered' ? '需要 node-red-contrib-modbus。' : '仅生成配置，不连接目标。';
  }

  function setAddress() {
    const mode = field('mode').value;
    let address = '';
    if (mode === 'rtu') address = $('c-port').value;
    if (mode === 'tcp' && !$('c-sim').checked) {
      try { address = networkTarget(); } catch { /* User supplies the endpoint. */ }
    }
    field('address').value = address;
  }

  function setStation() {
    const tables = state?.tables || [];
    const t = +scope.value ? tables.find(t => t.id === +scope.value) : tables[0];
    field('slave').value = t?.config.slave ?? 1;
    field('device').value = +scope.value && t?.config.name || 'modbus_device';
  }

  function generate(e) {
    e.preventDefault();
    const target = field('target').value;
    const profile = target === 'viscada' ? {} : {
      deviceName: field('device').value.trim(), slaveID: +field('slave').value,
      pollInterval: field('poll').value.trim(), mode: field('mode').value, address: field('address').value.trim(),
      baudRate: field('baud').disabled ? 0 : +field('baud').value, frameFormat: field('frame').value.trim().toUpperCase(),
    };
    request('export', {table: +scope.value, target, profile}, result => {
      const issues = result.issues || [];
      field('result').hidden = false;
      field('summary').textContent = [result.count + ' 个点', result.blocks + ' 个连续块',
        result.blocked ? '请先修正预检错误' : issues.length ? issues.length + ' 条预警' : '预检通过'].join(' · ');
      field('issues').replaceChildren(...issues.map(x => h('li', {'data-status': x.Severity}, x.Message)));
      field('actions').hidden = field('preview').hidden = result.blocked;
      if (result.blocked) return;
      config = {target, content: result.content, mapping: result.mappingCSV};
      field('map').disabled = !config.mapping;
      field('preview').textContent = config.content;
    });
  }

  function choose(name) {
    invalidate();
    active = name;
    for (const tab of tabs) {
      const selected = tab.dataset.field === name;
      tab.setAttribute('aria-pressed', String(selected));
      $('field-' + tab.dataset.field).hidden = !selected;
    }
    $('field-scope').hidden = name === 'health';
    if (name === 'health') health();
    if (name === 'checklist') check();
    if (name === 'export') targetFields();
  }

  $('field-open').onclick = () => {
    scope.replaceChildren(h('option', {value: '0'}, '全部读取窗口'),
      ...(state?.tables || []).map(t => h('option', {value: t.id}, t.id + ' · ' + (t.config.name || t.title) + ' · 站号 ' + t.config.slave)));
    setStation();
    field('mode').value = ['tcp', 'rtu'].includes($('c-mode').value) ? $('c-mode').value : '';
    field('baud').value = $('c-baud').value;
    field('frame').value = $('c-databits').value + $('c-parity').value + $('c-stop').value;
    setAddress();
    $('check-search').value = $('check-filter').value = '';
    dialog.showModal();
    choose('health');
  };
  $('field-close').onclick = () => dialog.close();
  dialog.onclose = invalidate;
  for (const tab of tabs) tab.onclick = () => choose(tab.dataset.field);
  scope.onchange = () => { setStation(); choose(active); };
  $('health-refresh').onclick = health;
  $('check-zero').onchange = $('check-stuck').onchange = $('check-run').onclick = check;
  $('check-search').oninput = $('check-filter').onchange = () => { page = 0; showRows(); };
  $('check-snapshot').onclick = () => {
    if (checklist?.snapshot) download('snapshot.json', checklist.snapshot);
  };
  $('scan-save').onclick = () => {
    const s = state?.scan;
    if (s && !s.running && !s.stopped && !s.error && s.found?.length) download('scan.json', JSON.stringify(s));
  };
  $('check-prev').onclick = () => { page--; showRows(); };
  $('check-next').onclick = () => { page++; showRows(); };
  for (const btn of dialog.querySelectorAll('[data-report]')) {
    btn.onclick = () => {
      const ext = btn.dataset.report;
      if (checklist) download('checklist-' + checklist.report.PayloadSHA256.slice(0, 12) + '.' + ext, checklist.files[ext]);
    };
  }
  field('form').onsubmit = generate;
  field('form').oninput = invalidate;
  field('form').onchange = e => {
    invalidate();
    if (e.target === field('mode')) setAddress();
    targetFields();
  };
  field('map').onclick = () => {
    if (config?.mapping) download('modbus-' + config.target + '-mapping.csv', config.mapping);
  };
  field('save').onclick = () => {
    if (!config) return;
    const ext = {telegraf: 'conf', viscada: 'csv', nodered: 'json'}[config.target];
    download('modbus-' + config.target + '.' + ext, config.content);
  };
  field('copy').onclick = async () => {
    if (!config) return;
    try { await navigator.clipboard.writeText(config.content); message('已复制配置。'); }
    catch { message('浏览器未允许复制，请保存配置文件。', true); }
  };
})();
