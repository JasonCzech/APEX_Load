package api

const lightDashboardCSS = `
:root {
  --bg: #f6f8fb;
  --surface: #ffffff;
  --surface-alt: #f0f4f8;
  --border: #d8e1eb;
  --text: #0f172a;
  --muted: #475569;
  --accent: #1d4ed8;
  --accent-soft: #eff6ff;
  --good: #15803d;
  --good-bg: #dcfce7;
  --warn: #b45309;
  --warn-bg: #fef3c7;
  --bad: #b91c1c;
  --bad-bg: #fee2e2;
  --mono: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
}
* { box-sizing: border-box; }
body {
  margin: 0;
  font-family: system-ui, -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, sans-serif;
  background: var(--bg);
  color: var(--text);
  line-height: 1.45;
  font-size: 14px;
}
.light-shell { max-width: 1240px; margin: 0 auto; padding: 16px 20px 48px; }
.light-header {
  background: var(--surface);
  border: 1px solid var(--border);
  border-radius: 12px;
  padding: 16px 20px;
  display: flex;
  flex-wrap: wrap;
  justify-content: space-between;
  gap: 14px;
  align-items: center;
  box-shadow: 0 1px 2px rgba(15, 23, 42, 0.04);
}
.light-eyebrow {
  font-size: 11px;
  font-weight: 700;
  letter-spacing: 0.08em;
  text-transform: uppercase;
  color: var(--accent);
  margin-bottom: 4px;
}
.light-title { margin: 0; font-size: 20px; font-weight: 700; color: var(--text); }
.light-meta { margin-top: 6px; display: flex; flex-wrap: wrap; gap: 10px 16px; color: var(--muted); font-size: 12px; }
.light-actions { display: flex; flex-wrap: wrap; gap: 8px; align-items: center; }
.light-btn {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 7px 12px;
  border-radius: 8px;
  border: 1px solid var(--border);
  background: var(--surface);
  color: var(--text);
  font-size: 13px;
  font-weight: 600;
  cursor: pointer;
  text-decoration: none;
}
.light-btn:hover { background: var(--surface-alt); }
.light-btn-primary {
  background: var(--accent);
  border-color: var(--accent);
  color: #ffffff;
}
.light-btn-primary:hover { background: #1e40af; }
.light-remove-btn {
  padding: 4px 10px;
  border-radius: 6px;
  border: 1px solid #fca5a5;
  background: #fff1f2;
  color: var(--bad);
  font-size: 12px;
  font-weight: 600;
  cursor: pointer;
}
.light-remove-btn:hover { background: #ffe4e6; }
.light-badge {
  display: inline-flex;
  align-items: center;
  padding: 2px 8px;
  border-radius: 999px;
  font-size: 11px;
  font-weight: 700;
  text-transform: uppercase;
  letter-spacing: 0.03em;
  background: var(--surface-alt);
  color: var(--muted);
}
.light-badge.good, .light-badge.pass { background: var(--good-bg); color: var(--good); }
.light-badge.warn, .light-badge.conditional { background: var(--warn-bg); color: var(--warn); }
.light-badge.bad, .light-badge.fail { background: var(--bad-bg); color: var(--bad); }
.light-notice {
  margin-top: 12px;
  padding: 10px 14px;
  border-radius: 10px;
  background: var(--accent-soft);
  border: 1px solid #bfdbfe;
  color: #1e3a8a;
  font-size: 12px;
  display: flex;
  flex-wrap: wrap;
  justify-content: space-between;
  gap: 8px;
  align-items: center;
}
.light-tabs {
  margin-top: 14px;
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  border-bottom: 1px solid var(--border);
  padding-bottom: 8px;
}
.light-tab {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 8px 14px;
  border-radius: 8px;
  border: 1px solid transparent;
  background: transparent;
  color: var(--muted);
  font-size: 13px;
  font-weight: 600;
  cursor: pointer;
}
.light-tab:hover { background: var(--surface); color: var(--text); }
.light-tab[aria-selected="true"] {
  background: var(--surface);
  color: var(--accent);
  border-color: var(--border);
  box-shadow: 0 1px 2px rgba(15, 23, 42, 0.06);
}
.light-tabpanel { margin-top: 14px; display: flex; flex-direction: column; gap: 14px; }
.light-tabpanel[hidden] { display: none; }
.light-card {
  background: var(--surface);
  border: 1px solid var(--border);
  border-radius: 12px;
  padding: 16px 18px;
  box-shadow: 0 1px 2px rgba(15, 23, 42, 0.03);
}
.light-card-header {
  display: flex;
  justify-content: space-between;
  align-items: flex-start;
  gap: 12px;
  margin-bottom: 10px;
}
.light-card-title { margin: 0; font-size: 16px; font-weight: 700; }
.light-note {
  margin: 6px 0 10px;
  padding: 8px 12px;
  border-left: 3px solid var(--accent);
  background: var(--surface-alt);
  border-radius: 0 6px 6px 0;
  font-size: 13px;
}
.light-muted { color: var(--muted); font-size: 12px; }
.light-kpi-toolbar {
  display: flex;
  flex-wrap: wrap;
  justify-content: space-between;
  gap: 8px;
  align-items: center;
  margin-bottom: 12px;
}
.light-seg { display: inline-flex; border: 1px solid var(--border); border-radius: 8px; overflow: hidden; }
.light-seg button {
  border: 0;
  background: var(--surface);
  color: var(--muted);
  padding: 5px 11px;
  font-size: 12px;
  font-weight: 600;
  cursor: pointer;
}
.light-seg button + button { border-left: 1px solid var(--border); }
.light-seg button[aria-pressed="true"] { background: var(--accent); color: #ffffff; }
.light-kpi-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(165px, 1fr));
  gap: 10px;
}
.light-kpi-tile {
  border: 1px solid var(--border);
  border-radius: 10px;
  padding: 10px 12px;
  background: var(--bg);
}
.light-kpi-tile.good { border-color: #86efac; background: #f0fdf4; }
.light-kpi-tile.warn { border-color: #fcd34d; background: #fffbeb; }
.light-kpi-tile.bad { border-color: #fca5a5; background: #fef2f2; }
.light-kpi-label { font-size: 11px; font-weight: 600; color: var(--muted); text-transform: uppercase; letter-spacing: 0.03em; }
.light-kpi-val { font-size: 20px; font-weight: 700; margin-top: 3px; font-variant-numeric: tabular-nums; }
.light-kpi-sub { font-size: 11px; color: var(--muted); margin-top: 2px; }
.light-controls-row {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  align-items: center;
  margin-bottom: 10px;
}
.light-input, .light-select {
  padding: 6px 10px;
  border-radius: 7px;
  border: 1px solid var(--border);
  background: var(--surface);
  color: var(--text);
  font-size: 12px;
}
.light-table-wrap { overflow-x: auto; }
table.light-table { width: 100%; border-collapse: collapse; font-size: 12px; }
table.light-table th, table.light-table td {
  text-align: left;
  padding: 7px 10px;
  border-bottom: 1px solid var(--border);
  vertical-align: top;
}
table.light-table th {
  font-weight: 700;
  color: var(--muted);
  background: var(--surface-alt);
  white-space: nowrap;
}
table.light-table th.num, table.light-table td.num { text-align: right; font-variant-numeric: tabular-nums; }
table.light-table th button.sort-btn {
  background: none;
  border: 0;
  padding: 0;
  font: inherit;
  color: inherit;
  cursor: pointer;
  display: inline-flex;
  align-items: center;
  gap: 4px;
}
table.light-table tr.rollup-row td { background: var(--surface-alt); font-style: italic; font-weight: 600; }
.light-lanes { display: flex; flex-direction: column; gap: 14px; }
.light-lane {
  border: 1px solid var(--border);
  border-radius: 10px;
  padding: 10px 12px;
  background: var(--bg);
}
.light-lane-top { display: flex; justify-content: space-between; align-items: center; gap: 8px; margin-bottom: 6px; font-size: 12px; font-weight: 700; }
.light-svg { width: 100%; height: 150px; display: block; cursor: crosshair; user-select: none; touch-action: none; }
.light-hover-readout { font-family: var(--mono); font-size: 11px; color: var(--muted); }
.light-snap-fig img { max-width: 100%; height: auto; border: 1px solid var(--border); border-radius: 8px; background: #fff; }
.light-list { margin: 0; padding-left: 18px; }
.light-list li + li { margin-top: 4px; }
.light-mono { font-family: var(--mono); font-size: 11px; word-break: break-word; }
.light-phase-bar { display: flex; height: 10px; border-radius: 6px; overflow: hidden; min-width: 110px; background: var(--border); }
@media print {
  body { background: #fff; }
  .light-tabs, .light-remove-btn, .light-btn, .light-table-controls, .light-zoom-bar, .light-kpi-toolbar select { display: none !important; }
  .light-tabpanel[hidden] { display: flex !important; }
  .light-table-wrap { overflow: visible !important; }
  .light-card { box-shadow: none; }
  .light-lane, .light-kpi-tile { break-inside: avoid; }
}
`

const lightDashboardScript = `(function () {
  'use strict';

  function el(tag, className, text) {
    var node = document.createElement(tag);
    if (className) node.className = className;
    if (text !== undefined && text !== null) node.textContent = String(text);
    return node;
  }

  function svgEl(tag, attrs) {
    var node = document.createElementNS('http://www.w3.org/2000/svg', tag);
    if (attrs) {
      var keys = Object.keys(attrs);
      for (var i = 0; i < keys.length; i++) {
        node.setAttribute(keys[i], String(attrs[keys[i]]));
      }
    }
    return node;
  }

  function safeReportHref(raw) {
    if (!raw || typeof raw !== 'string') return '';
    var trimmed = raw.trim();
    if (trimmed.indexOf('https://') === 0 || trimmed.indexOf('http://') === 0) {
      return trimmed;
    }
    return '';
  }

  function fmtNum(v, decimals) {
    if (typeof v !== 'number' || !isFinite(v)) return '0';
    return v.toLocaleString(undefined, { maximumFractionDigits: decimals || 0, minimumFractionDigits: 0 });
  }

  function fmtMs(v) {
    if (typeof v !== 'number' || !isFinite(v)) return '0 ms';
    return fmtNum(v, v >= 100 ? 0 : 1) + ' ms';
  }

  function fmtPct(v) {
    if (typeof v !== 'number' || !isFinite(v)) return '0.00%';
    return v.toFixed(2) + '%';
  }

  function fmtKPIValue(val, unit, approx) {
    if (val === undefined || val === null || typeof val !== 'number' || !isFinite(val)) return '—';
    var base;
    if (unit === 'ms') base = fmtMs(val);
    else if (unit === '%') base = fmtPct(val);
    else if (unit === '/s') base = fmtNum(val, 1) + '/s';
    else if (!unit) base = fmtNum(val, 0);
    else base = fmtNum(val, 1) + ' ' + unit;
    return approx ? base + ' *' : base;
  }

  function makeBadge(text, tone) {
    return el('span', 'light-badge ' + (tone || 'neutral'), text);
  }

  function buildSortableTable(columns, rows, options) {
    options = options || {};
    var wrap = el('div', '');
    var searchVal = '';
    var statusFilter = 'all';
    var sortKey = options.defaultSortKey || '';
    var sortDir = options.defaultSortDir || 'desc';

    var controls = el('div', 'light-controls-row light-table-controls');
    var searchInput = el('input', 'light-input');
    searchInput.type = 'search';
    searchInput.placeholder = options.searchPlaceholder || 'Filter rows…';
    searchInput.setAttribute('aria-label', options.searchPlaceholder || 'Filter rows');
    controls.appendChild(searchInput);

    var statusSelect = null;
    if (options.statusFilterKey) {
      statusSelect = el('select', 'light-select');
      statusSelect.setAttribute('aria-label', 'Filter status');
      var opts = [
        ['all', 'All statuses'],
        ['fail', 'Failed'],
        ['warn', 'Warning'],
        ['pass', 'Passed']
      ];
      for (var s = 0; s < opts.length; s++) {
        var op = el('option', '', opts[s][1]);
        op.value = opts[s][0];
        statusSelect.appendChild(op);
      }
      controls.appendChild(statusSelect);
    }

    var countLabel = el('span', 'light-muted');
    controls.appendChild(countLabel);
    wrap.appendChild(controls);

    var tableWrap = el('div', 'light-table-wrap');
    var table = el('table', 'light-table');
    var thead = el('thead');
    var headerRow = el('tr');
    var thSortButtons = [];

    for (var c = 0; c < columns.length; c++) {
      (function (col) {
        var th = el('th', col.numeric ? 'num' : '');
        if (col.sortable !== false) {
          var btn = el('button', 'sort-btn', col.label);
          btn.type = 'button';
          var arrow = el('span', '', '');
          btn.appendChild(arrow);
          btn.addEventListener('click', function () {
            if (sortKey === col.key) {
              sortDir = sortDir === 'asc' ? 'desc' : 'asc';
            } else {
              sortKey = col.key;
              sortDir = col.numeric ? 'desc' : 'asc';
            }
            renderBody();
          });
          th.appendChild(btn);
          thSortButtons.push({ key: col.key, th: th, arrow: arrow });
        } else {
          th.textContent = col.label;
        }
        headerRow.appendChild(th);
      })(columns[c]);
    }
    thead.appendChild(headerRow);
    table.appendChild(thead);

    var tbody = el('tbody');
    table.appendChild(tbody);
    tableWrap.appendChild(table);
    wrap.appendChild(tableWrap);

    function renderBody() {
      for (var h = 0; h < thSortButtons.length; h++) {
        var item = thSortButtons[h];
        if (item.key === sortKey) {
          item.th.setAttribute('aria-sort', sortDir === 'asc' ? 'ascending' : 'descending');
          item.arrow.textContent = sortDir === 'asc' ? '▲' : '▼';
        } else {
          item.th.removeAttribute('aria-sort');
          item.arrow.textContent = '';
        }
      }
      var regular = [];
      var rollups = [];
      var needle = searchVal.trim().toLowerCase();
      for (var i = 0; i < rows.length; i++) {
        var row = rows[i];
        if (row.is_rollup) {
          rollups.push(row);
          continue;
        }
        if (statusFilter !== 'all' && options.statusFilterKey && row[options.statusFilterKey] !== statusFilter) {
          continue;
        }
        if (needle) {
          var parts = [];
          for (var ci = 0; ci < columns.length; ci++) {
            var colSearch = columns[ci];
            if (colSearch.searchText) {
              var extraText = colSearch.searchText(row);
              if (extraText) parts.push(String(extraText));
            }
            var cellVal = row[colSearch.key];
            if (cellVal !== undefined && cellVal !== null) {
              parts.push(Array.isArray(cellVal) ? cellVal.join(' ') : String(cellVal));
            }
          }
          if (row.name) parts.push(String(row.name));
          if (row.signature) parts.push(String(row.signature));
          if (row.sample) parts.push(String(row.sample));
          if (row.actions && row.actions.length) parts.push(row.actions.join(' '));
          if (parts.join(' ').toLowerCase().indexOf(needle) === -1) continue;
        }
        regular.push(row);
      }
      if (sortKey) {
        var activeCol = null;
        for (var sci = 0; sci < columns.length; sci++) {
          if (columns[sci].key === sortKey) { activeCol = columns[sci]; break; }
        }
        regular.sort(function (a, b) {
          var av = (activeCol && activeCol.sortValue) ? activeCol.sortValue(a) : a[sortKey];
          var bv = (activeCol && activeCol.sortValue) ? activeCol.sortValue(b) : b[sortKey];
          var am = av === undefined || av === null || (typeof av === 'number' && !isFinite(av));
          var bm = bv === undefined || bv === null || (typeof bv === 'number' && !isFinite(bv));
          if (am && bm) return 0;
          if (am) return 1;
          if (bm) return -1;
          var cmp = 0;
          if ((activeCol && activeCol.numeric) || (typeof av === 'number' && typeof bv === 'number')) {
            cmp = Number(av) - Number(bv);
            if (!isFinite(cmp)) cmp = 0;
          } else {
            cmp = String(av).localeCompare(String(bv));
          }
          return sortDir === 'asc' ? cmp : -cmp;
        });
      }
      while (tbody.firstChild) tbody.removeChild(tbody.firstChild);
      var combined = regular.concat(needle ? [] : rollups);
      for (var r = 0; r < combined.length; r++) {
        var tr = el('tr', combined[r].is_rollup ? 'rollup-row' : '');
        for (var k = 0; k < columns.length; k++) {
          var colDef = columns[k];
          var td = el('td', colDef.numeric ? 'num' : '');
          if (colDef.render) {
            colDef.render(td, combined[r]);
          } else {
            var raw = combined[r][colDef.key];
            td.textContent = raw === undefined || raw === null ? '—' : String(raw);
          }
          tr.appendChild(td);
        }
        tbody.appendChild(tr);
      }
      countLabel.textContent = regular.length + ' shown';
    }

    searchInput.addEventListener('input', function () {
      searchVal = searchInput.value;
      renderBody();
    });
    if (statusSelect) {
      statusSelect.addEventListener('change', function () {
        statusFilter = statusSelect.value;
        renderBody();
      });
    }
    renderBody();
    return wrap;
  }

  function renderKPICard(payload, blk) {
    var root = el('div', '');
    var allKpiKeys = payload.kpis ? Object.keys(payload.kpis) : [];
    var populations = [];
    for (var kp = 0; kp < allKpiKeys.length; kp++) {
      var kKey = allKpiKeys[kp];
      if (payload.kpis[kKey] && payload.kpis[kKey].count > 0) {
        populations.push(kKey);
      }
    }
    if (!populations.length) {
      populations = allKpiKeys;
    }
    var rawTxKeys = payload.transactions ? Object.keys(payload.transactions) : [];
    var txKeys = [];
    for (var tk = 0; tk < rawTxKeys.length; tk++) {
      var txKey = rawTxKeys[tk];
      if (payload.transactions[txKey] && payload.transactions[txKey].rows && payload.transactions[txKey].rows.length > 0) {
        txKeys.push(txKey);
      }
    }
    var activePop = (payload.kpi_default && (populations.indexOf(payload.kpi_default) !== -1 || txKeys.indexOf(payload.kpi_default) !== -1))
      ? payload.kpi_default
      : (populations[0] || txKeys[0] || payload.kpi_default || '');
    var requestedMode = blk && blk.view && blk.view.mode;
    var mode = requestedMode === 'group' ? 'groups' : (requestedMode === 'transaction' ? 'transactions' : 'overall');

    var toolbar = el('div', 'light-kpi-toolbar');
    var modeGroup = el('div', 'light-seg');
    modeGroup.setAttribute('role', 'group');
    modeGroup.setAttribute('aria-label', 'KPI breakdown view');
    var modes = [
      ['overall', 'Overall'],
      ['groups', 'By group'],
      ['transactions', 'By top transactions']
    ];
    var modeButtons = [];
    var popSelect = null;
    if (populations.length > 1 || txKeys.length > 1) {
      var popWrap = el('label', 'light-muted');
      popWrap.textContent = 'Population ';
      popSelect = el('select', 'light-select');
      popSelect.setAttribute('aria-label', 'Metric population');
      var seenPop = {};
      var allPop = populations.concat(txKeys);
      for (var p = 0; p < allPop.length; p++) {
        if (seenPop[allPop[p]]) continue;
        seenPop[allPop[p]] = true;
        var label = (payload.kpis && payload.kpis[allPop[p]] && payload.kpis[allPop[p]].label) || (payload.transactions && payload.transactions[allPop[p]] && payload.transactions[allPop[p]].label) || allPop[p];
        var opt = el('option', '', label);
        opt.value = allPop[p];
        popSelect.appendChild(opt);
      }
      popSelect.value = activePop;
      popSelect.addEventListener('change', function () {
        activePop = popSelect.value;
        draw();
      });
      popWrap.appendChild(popSelect);
      toolbar.appendChild(popWrap);
    }

    for (var m = 0; m < modes.length; m++) {
      (function (id, title) {
        var btn = el('button', '', title);
        btn.type = 'button';
        btn.setAttribute('aria-pressed', id === mode ? 'true' : 'false');
        btn.addEventListener('click', function () {
          mode = id;
          for (var b = 0; b < modeButtons.length; b++) {
            modeButtons[b].btn.setAttribute('aria-pressed', modeButtons[b].id === mode ? 'true' : 'false');
          }
          draw();
        });
        modeButtons.push({ id: id, btn: btn });
        modeGroup.appendChild(btn);
      })(modes[m][0], modes[m][1]);
    }
    toolbar.appendChild(modeGroup);
    root.appendChild(toolbar);

    var body = el('div', '');
    root.appendChild(body);

    function draw() {
      while (body.firstChild) body.removeChild(body.firstChild);
      if (mode === 'overall') {
        var set = payload.kpis && (payload.kpis[activePop] || payload.kpis[payload.kpi_default]);
        var grid = el('div', 'light-kpi-grid');
        var hasApproxKPI = false;
        if (set && set.kpis && set.kpis.length) {
          var seenKPI = {};
          for (var si0 = 0; si0 < set.kpis.length; si0++) seenKPI[set.kpis[si0].id] = true;
          if (!seenKPI.transactions && !seenKPI.total && typeof set.count === 'number') {
            var cTile = el('div', 'light-kpi-tile');
            cTile.appendChild(el('div', 'light-kpi-label', 'Transactions'));
            cTile.appendChild(el('div', 'light-kpi-val', fmtNum(set.count)));
            grid.appendChild(cTile);
          }
          if (!seenKPI.errors && typeof set.errors === 'number') {
            var eTile = el('div', 'light-kpi-tile ' + (set.errors > 0 ? 'bad' : 'good'));
            eTile.appendChild(el('div', 'light-kpi-label', 'Errors'));
            eTile.appendChild(el('div', 'light-kpi-val', fmtNum(set.errors)));
            grid.appendChild(eTile);
          }
          for (var i = 0; i < set.kpis.length; i++) {
            var k = set.kpis[i];
            var kUnavail = String(k.percentile_source || '').toLowerCase() === 'unavailable';
            if (k.approximate && !kUnavail) hasApproxKPI = true;
            var tone = k.tone || '';
            if (!tone && k.unit === '%' && String(k.id || '').indexOf('error') !== -1 && typeof k.value === 'number' && k.value > 0) {
              tone = 'warn';
            }
            var tile = el('div', 'light-kpi-tile ' + tone);
            tile.appendChild(el('div', 'light-kpi-label', k.label));
            tile.appendChild(el('div', 'light-kpi-val', kUnavail ? '—' : fmtKPIValue(k.value, k.unit, k.approximate)));
            if (k.target !== undefined && k.target !== null) {
              tile.appendChild(el('div', 'light-kpi-sub', 'Target: ' + fmtKPIValue(k.target, k.unit, false)));
            }
            grid.appendChild(tile);
          }
        } else {
          var ov = payload.overview || {};
          var ovUnavail = !ov.transactions || String(ov.percentile_quality || '').toLowerCase() === 'unavailable';
          var ovApprox = !ovUnavail && Boolean(ov.percentile_quality && ov.percentile_quality !== 'exact' && ov.percentile_quality !== 'single_sketch');
          if (ovApprox) hasApproxKPI = true;
          var fallbackTiles = [
            ['Transactions', fmtNum(ov.transactions), ''],
            ['Errors', fmtNum(ov.errors) + ' (' + fmtPct(ov.error_pct) + ')', ov.errors > 0 ? 'warn' : 'good'],
            ['Avg response', fmtMs(ov.avg_response_ms), ''],
            ['P95 response', ovUnavail ? '—' : (fmtMs(ov.p95_ms) + (ovApprox ? ' *' : '')), ''],
            ['Peak TPS', fmtNum(ov.peak_tps, 1), ''],
            ['Peak VUsers', fmtNum(ov.peak_active_vusers), '']
          ];
          for (var ft = 0; ft < fallbackTiles.length; ft++) {
            var fTile = el('div', 'light-kpi-tile ' + fallbackTiles[ft][2]);
            fTile.appendChild(el('div', 'light-kpi-label', fallbackTiles[ft][0]));
            fTile.appendChild(el('div', 'light-kpi-val', fallbackTiles[ft][1]));
            grid.appendChild(fTile);
          }
        }
        body.appendChild(grid);
        if (hasApproxKPI) {
          body.appendChild(el('p', 'light-muted', '* Approximate sketch estimate (open full Run Results for exact distribution details).'));
        }
        return;
      }

      if (mode === 'groups') {
        var gMap = payload.groups || {};
        var gRows = gMap[activePop] || (activePop === 'script' ? gMap.transaction : null) || ((!gMap.transaction && !gMap.action) ? gMap.overall : null) || [];
        if (!gRows.length) {
          body.appendChild(el('p', 'light-muted', 'No group breakdown data was recorded for this run.'));
          return;
        }
        body.appendChild(buildSortableTable([
          { key: 'name', label: 'Group' },
          { key: 'transactions', label: 'Count', numeric: true, render: function (td, r) { td.textContent = fmtNum(r.transactions); } },
          { key: 'errors', label: 'Errors', numeric: true, render: function (td, r) { td.textContent = fmtNum(r.errors); } },
          { key: 'error_pct', label: 'Error %', numeric: true, render: function (td, r) { td.textContent = fmtPct(r.error_pct); } },
          { key: 'avg_response_ms', label: 'Avg', numeric: true, render: function (td, r) { td.textContent = fmtMs(r.avg_response_ms); } },
          { key: 'p95_ms', label: 'P95', numeric: true, sortValue: function (r) { return r.p95_unavailable ? null : r.p95_ms; }, render: function (td, r) { td.textContent = r.p95_unavailable ? '—' : (fmtMs(r.p95_ms) + (r.approximate ? ' *' : '')); } },
          { key: 'peak_tps', label: 'Peak TPS', numeric: true, render: function (td, r) { td.textContent = fmtNum(r.peak_tps, 1); } }
        ], gRows, { defaultSortKey: 'transactions', defaultSortDir: 'desc', searchPlaceholder: 'Filter groups…' }));
        return;
      }

      var tMap = payload.transactions || {};
      var txSummary = tMap[activePop] || (!payload.kpis ? tMap.action : null);
      if (!txSummary || !txSummary.rows || !txSummary.rows.length) {
        body.appendChild(el('p', 'light-muted', 'No transaction summary rows were recorded for this run.'));
        return;
      }
      if (txSummary.omitted_count > 0) {
        var note = el('p', 'light-muted', 'Showing Top ' + txSummary.shown_count + ' prioritized rows of ' + txSummary.total_count + ' total (prioritized by SLA breach, errors, P95, volume), plus 1 rollup row. ');
        var safeTxHref = safeReportHref(payload.full_report_url);
        if (safeTxHref) {
          var lnk = el('a', '', 'Open full table in APEX Load');
          lnk.href = safeTxHref;
          lnk.target = '_blank';
          lnk.rel = 'noopener noreferrer';
          note.appendChild(lnk);
        }
        body.appendChild(note);
      }
      body.appendChild(buildSortableTable([
        { key: 'name', label: 'Transaction' },
        { key: 'transactions', label: 'Count', numeric: true, render: function (td, r) { td.textContent = fmtNum(r.transactions); } },
        { key: 'errors', label: 'Errors', numeric: true, render: function (td, r) { td.textContent = fmtNum(r.errors); } },
        { key: 'error_pct', label: 'Error %', numeric: true, render: function (td, r) { td.textContent = fmtPct(r.error_pct); } },
        { key: 'avg_response_ms', label: 'Avg', numeric: true, render: function (td, r) { td.textContent = fmtMs(r.avg_response_ms); } },
        { key: 'p95_ms', label: 'P95', numeric: true, sortValue: function (r) { return r.p95_unavailable ? null : r.p95_ms; }, render: function (td, r) { td.textContent = r.p95_unavailable ? '—' : (fmtMs(r.p95_ms) + (r.approximate ? ' *' : '')); } },
        { key: 'max_response_ms', label: 'Max', numeric: true, render: function (td, r) { td.textContent = fmtMs(r.max_response_ms); } },
        { key: 'sla_result', label: 'SLA', render: function (td, r) { td.appendChild(r.sla_result ? makeBadge(r.sla_result, r.sla_result_kind) : el('span', 'light-muted', '—')); } }
      ], txSummary.rows, { searchPlaceholder: 'Filter top transactions…' }));
    }

    draw();
    return root;
  }

  function renderTimelineCard(payload, blk) {
    var points = payload.timeline || [];
    if (!points.length) {
      return el('p', 'light-muted', 'No interval summary timeline was captured for this run.');
    }
    var hasTargetTPS = points.some(function (pt) {
      return typeof pt.target_tps === 'number' && isFinite(pt.target_tps) && pt.target_tps > 0;
    });
    var throughputSeries = [{ key: 'tps', label: 'Achieved TPS', color: '#059669', unit: '/s', decimals: 1 }];
    if (hasTargetTPS) {
      throughputSeries.push({ key: 'target_tps', label: 'Target TPS', color: '#94a3b8', unit: '/s', decimals: 1, dashed: true });
    }
    var laneCatalog = {
      vusers: {
        id: 'vusers',
        title: 'Active VUsers',
        series: [{ key: 'vusers', label: 'Active VUsers', color: '#2563eb', unit: '', decimals: 0 }]
      },
      throughput: {
        id: 'throughput',
        title: 'Throughput (TPS)',
        series: throughputSeries
      },
      latency: {
        id: 'latency',
        title: 'Response Time P95 (ms)',
        slaLimit: payload.breach_windows && payload.breach_windows.p95_limit_ms,
        series: [{ key: 'p95_ms', label: 'P95 (ms)', color: '#d97706', unit: ' ms', decimals: 1 }]
      },
      errors: {
        id: 'errors',
        title: 'Error Rate (%)',
        slaLimit: payload.breach_windows && payload.breach_windows.max_error_pct,
        series: [{ key: 'error_pct', label: 'Error Rate (%)', color: '#dc2626', unit: '%', decimals: 2 }]
      }
    };

    var graphAliases = { tps: 'throughput', response_time: 'latency', p95: 'latency', error_rate: 'errors' };
    var selectedIds = ['vusers', 'throughput', 'latency', 'errors'];
    if (blk.view && blk.view.graphs && blk.view.graphs.length) {
      var mapped = [];
      for (var g = 0; g < blk.view.graphs.length; g++) {
        var rawId = blk.view.graphs[g];
        var gid = laneCatalog[rawId] ? rawId : (graphAliases[rawId] || rawId);
        if (laneCatalog[gid] && mapped.indexOf(gid) === -1) mapped.push(gid);
      }
      if (mapped.length) selectedIds = mapped;
    }

    var wrap = el('div', '');
    var toggleRow = el('div', 'light-controls-row');
    var hiddenLanes = {};
    var allLaneKeys = Object.keys(laneCatalog);
    for (var ak = 0; ak < allLaneKeys.length; ak++) {
      if (selectedIds.indexOf(allLaneKeys[ak]) === -1) hiddenLanes[allLaneKeys[ak]] = true;
    }
    var laneToggles = [];
    for (var tk = 0; tk < allLaneKeys.length; tk++) {
      (function (lid) {
        var tBtn = el('button', 'light-btn', laneCatalog[lid].title);
        tBtn.type = 'button';
        tBtn.setAttribute('aria-pressed', hiddenLanes[lid] ? 'false' : 'true');
        tBtn.style.padding = '4px 9px';
        tBtn.style.fontSize = '11px';
        tBtn.addEventListener('click', function () {
          hiddenLanes[lid] = !hiddenLanes[lid];
          tBtn.setAttribute('aria-pressed', hiddenLanes[lid] ? 'false' : 'true');
          renderAllLanes();
        });
        laneToggles.push(tBtn);
        toggleRow.appendChild(tBtn);
      })(allLaneKeys[tk]);
    }
    wrap.appendChild(toggleRow);

    var controls = el('div', 'light-controls-row light-zoom-bar');
    var zoomInfo = el('span', 'light-muted', 'Full run (' + points.length + ' samples) · drag across any chart to zoom');
    var resetBtn = el('button', 'light-btn', 'Reset zoom');
    resetBtn.type = 'button';
    resetBtn.hidden = true;
    var hoverInfo = el('span', 'light-hover-readout', '');

    controls.appendChild(zoomInfo);
    controls.appendChild(resetBtn);
    controls.appendChild(hoverInfo);
    wrap.appendChild(controls);

    var lanesHost = el('div', 'light-lanes');
    wrap.appendChild(lanesHost);

    var zoomStart = 0;
    var zoomEnd = points.length - 1;
    if (blk && blk.window_from_ms && blk.window_to_ms) {
      var firstWin = -1, lastWin = -1;
      for (var wi = 0; wi < points.length; wi++) {
        var wt = points[wi].t_ms;
        if (wt >= blk.window_from_ms && wt <= blk.window_to_ms) {
          if (firstWin === -1) firstWin = wi;
          lastWin = wi;
        }
      }
      if (firstWin !== -1 && lastWin >= firstWin) {
        zoomStart = firstWin;
        zoomEnd = lastWin;
        resetBtn.hidden = (zoomStart === 0 && zoomEnd === points.length - 1);
      }
    }
    var hoverIdx = -1;

    resetBtn.addEventListener('click', function () {
      zoomStart = 0;
      zoomEnd = points.length - 1;
      resetBtn.hidden = true;
      renderAllLanes();
    });

    var laneRefs = [];

    function drawLane(lane, slice) {
      var card = el('div', 'light-lane');
      var top = el('div', 'light-lane-top');
      top.appendChild(el('span', '', lane.title));
      var legend = el('div', '');
      for (var si = 0; si < lane.series.length; si++) {
        var s = lane.series[si];
        var item = el('span', 'light-muted', '■ ' + s.label + ' ');
        item.style.color = s.color;
        item.style.marginLeft = '8px';
        legend.appendChild(item);
      }
      top.appendChild(legend);
      card.appendChild(top);

      var W = 800, H = 140, padL = 48, padR = 14, padT = 10, padB = 22;
      var plotW = W - padL - padR;
      var plotH = H - padT - padB;
      function isMissingSample(pt, key) {
        return key === 'p95_ms' && pt && pt.has_p95 === false;
      }
      var maxVal = 0;
      for (var i = 0; i < slice.length; i++) {
        for (var j = 0; j < lane.series.length; j++) {
          var sKey = lane.series[j].key;
          if (isMissingSample(slice[i], sKey)) continue;
          var v = Number(slice[i][sKey] || 0);
          if (isFinite(v) && v > maxVal) maxVal = v;
        }
      }
      if (typeof lane.slaLimit === 'number' && lane.slaLimit > maxVal) maxVal = lane.slaLimit;
      if (maxVal <= 0) maxVal = 1;
      maxVal *= 1.1;

      var svg = svgEl('svg', { viewBox: '0 0 ' + W + ' ' + H, class: 'light-svg', role: 'img', 'aria-label': lane.title });
      for (var gridI = 0; gridI <= 4; gridI++) {
        var gy = padT + (plotH * gridI) / 4;
        var gVal = maxVal * (1 - gridI / 4);
        svg.appendChild(svgEl('line', { x1: padL, y1: gy, x2: W - padR, y2: gy, stroke: '#e2e8f0', 'stroke-width': 1 }));
        var lbl = svgEl('text', { x: padL - 6, y: gy + 3, 'text-anchor': 'end', fill: '#64748b', 'font-size': 10 });
        lbl.textContent = fmtNum(gVal, maxVal < 10 ? 1 : 0);
        svg.appendChild(lbl);
      }

      if (typeof lane.slaLimit === 'number' && isFinite(lane.slaLimit)) {
        var sy = padT + plotH * (1 - lane.slaLimit / maxVal);
        svg.appendChild(svgEl('line', { x1: padL, y1: sy, x2: W - padR, y2: sy, stroke: '#b91c1c', 'stroke-width': 1.2, 'stroke-dasharray': '4 3' }));
      }

      function xAt(idx) {
        if (slice.length <= 1) return padL + plotW / 2;
        return padL + (plotW * idx) / (slice.length - 1);
      }
      function yAt(val) {
        var v = Math.max(0, Number(val || 0));
        return padT + plotH * (1 - Math.min(1, v / maxVal));
      }

      for (var sj = 0; sj < lane.series.length; sj++) {
        var ser = lane.series[sj];
        var dParts = [];
        for (var pi = 0; pi < slice.length; pi++) {
          if (isMissingSample(slice[pi], ser.key)) continue;
          var prevValid = pi > 0 && !isMissingSample(slice[pi - 1], ser.key);
          var nextValid = pi + 1 < slice.length && !isMissingSample(slice[pi + 1], ser.key);
          if (!prevValid && !nextValid) {
            svg.appendChild(svgEl('circle', {
              cx: xAt(pi).toFixed(1),
              cy: yAt(slice[pi][ser.key]).toFixed(1),
              r: 3.5,
              fill: ser.color
            }));
          } else {
            var cmd = prevValid ? 'L' : 'M';
            dParts.push(cmd + xAt(pi).toFixed(1) + ' ' + yAt(slice[pi][ser.key]).toFixed(1));
          }
        }
        if (dParts.length) {
          var pathAttrs = { d: dParts.join(' '), fill: 'none', stroke: ser.color, 'stroke-width': 2 };
          if (ser.dashed) pathAttrs['stroke-dasharray'] = '5 3';
          svg.appendChild(svgEl('path', pathAttrs));
        }
      }

      var xTickIndices = slice.length > 2 ? [0, Math.floor(slice.length / 2), slice.length - 1] : [0];
      for (var xi = 0; xi < xTickIndices.length; xi++) {
        var tidx = xTickIndices[xi];
        var xLbl = svgEl('text', { x: xAt(tidx), y: H - 5, 'text-anchor': xi === 0 ? 'start' : (xi === xTickIndices.length - 1 ? 'end' : 'middle'), fill: '#64748b', 'font-size': 10 });
        xLbl.textContent = slice[tidx].label;
        svg.appendChild(xLbl);
      }

      var crosshair = svgEl('line', { x1: 0, y1: padT, x2: 0, y2: padT + plotH, stroke: '#0f172a', 'stroke-width': 1, 'stroke-dasharray': '3 2', visibility: 'hidden' });
      var brushRect = svgEl('rect', { x: 0, y: padT, width: 0, height: plotH, fill: 'rgba(37,99,235,0.18)', stroke: '#2563eb', visibility: 'hidden' });
      svg.appendChild(brushRect);
      svg.appendChild(crosshair);

      var dragStartIdx = -1;
      function clientXToIdx(clientX) {
        var rect = svg.getBoundingClientRect();
        var relX = ((clientX - rect.left) / Math.max(rect.width, 1)) * W;
        var frac = Math.max(0, Math.min(1, (relX - padL) / Math.max(plotW, 1)));
        return Math.round(frac * Math.max(slice.length - 1, 0));
      }

      svg.addEventListener('pointerdown', function (ev) {
        dragStartIdx = clientXToIdx(ev.clientX);
        svg.setPointerCapture && svg.setPointerCapture(ev.pointerId);
      });
      svg.addEventListener('pointermove', function (ev) {
        var idx = clientXToIdx(ev.clientX);
        hoverIdx = idx;
        updateCrosshairs(slice);
        if (dragStartIdx >= 0 && slice.length > 1) {
          var x1 = xAt(Math.min(dragStartIdx, idx));
          var x2 = xAt(Math.max(dragStartIdx, idx));
          brushRect.setAttribute('x', x1.toFixed(1));
          brushRect.setAttribute('width', Math.max(2, x2 - x1).toFixed(1));
          brushRect.setAttribute('visibility', 'visible');
        }
      });
      svg.addEventListener('pointerup', function (ev) {
        if (dragStartIdx < 0) return;
        var endIdx = clientXToIdx(ev.clientX);
        var lo = Math.min(dragStartIdx, endIdx);
        var hi = Math.max(dragStartIdx, endIdx);
        dragStartIdx = -1;
        brushRect.setAttribute('visibility', 'hidden');
        if (hi - lo >= 2) {
          zoomEnd = zoomStart + hi;
          zoomStart = zoomStart + lo;
          resetBtn.hidden = false;
          renderAllLanes();
        }
      });
      svg.addEventListener('pointerleave', function () {
        if (dragStartIdx >= 0) return;
        hoverIdx = -1;
        updateCrosshairs(slice);
      });
      svg.addEventListener('pointercancel', function () {
        dragStartIdx = -1;
        brushRect.setAttribute('visibility', 'hidden');
      });

      card.appendChild(svg);

      // Per-chart summary stats table directly below the SVG chart (matches zoomed window).
      var statsTable = el('table', 'light-table');
      var stHead = el('thead');
      var stTr = el('tr');
      var stCols = ['Series', 'Min', 'Mean', 'Max', 'Latest', 'Samples'];
      for (var c = 0; c < stCols.length; c++) {
        stTr.appendChild(el('th', c === 0 ? '' : 'num', stCols[c]));
      }
      stHead.appendChild(stTr);
      statsTable.appendChild(stHead);
      var stBody = el('tbody');
      for (var sk = 0; sk < lane.series.length; sk++) {
        var sr = lane.series[sk];
        var minV = Infinity, maxV = -Infinity, sumV = 0, lastV = 0, validCount = 0;
        for (var vi = 0; vi < slice.length; vi++) {
          if (isMissingSample(slice[vi], sr.key)) continue;
          var val = Number(slice[vi][sr.key] || 0);
          if (!isFinite(val)) continue;
          if (val < minV) minV = val;
          if (val > maxV) maxV = val;
          sumV += val;
          lastV = val;
          validCount++;
        }
        var rowTr = el('tr');
        rowTr.appendChild(el('td', '', sr.label));
        rowTr.appendChild(el('td', 'num', validCount ? fmtNum(minV, sr.decimals) + sr.unit : '—'));
        rowTr.appendChild(el('td', 'num', validCount ? fmtNum(sumV / validCount, sr.decimals) + sr.unit : '—'));
        rowTr.appendChild(el('td', 'num', validCount ? fmtNum(maxV, sr.decimals) + sr.unit : '—'));
        rowTr.appendChild(el('td', 'num', validCount ? fmtNum(lastV, sr.decimals) + sr.unit : '—'));
        rowTr.appendChild(el('td', 'num', fmtNum(validCount)));
        stBody.appendChild(rowTr);
      }
      statsTable.appendChild(stBody);
      card.appendChild(statsTable);

      laneRefs.push({ crosshair: crosshair, xAt: xAt });
      return card;
    }

    function updateCrosshairs(slice) {
      if (hoverIdx < 0 || hoverIdx >= slice.length) {
        hoverInfo.textContent = '';
        for (var i = 0; i < laneRefs.length; i++) {
          laneRefs[i].crosshair.setAttribute('visibility', 'hidden');
        }
        return;
      }
      var pt = slice[hoverIdx];
      hoverInfo.textContent = pt.label + ' | VUsers: ' + pt.vusers + ' | TPS: ' + fmtNum(pt.tps, 1) + ' | P95: ' + (pt.has_p95 === false ? '—' : fmtMs(pt.p95_ms)) + ' | Err: ' + fmtPct(pt.error_pct);
      for (var j = 0; j < laneRefs.length; j++) {
        var cx = laneRefs[j].xAt(hoverIdx).toFixed(1);
        laneRefs[j].crosshair.setAttribute('x1', cx);
        laneRefs[j].crosshair.setAttribute('x2', cx);
        laneRefs[j].crosshair.setAttribute('visibility', 'visible');
      }
    }

    function renderAllLanes() {
      while (lanesHost.firstChild) lanesHost.removeChild(lanesHost.firstChild);
      laneRefs = [];
      hoverIdx = -1;
      hoverInfo.textContent = '';
      var slice = points.slice(zoomStart, zoomEnd + 1);
      zoomInfo.textContent = (zoomStart === 0 && zoomEnd === points.length - 1 ? 'Full run' : 'Zoomed window') + ' (' + slice[0].label + ' – ' + slice[slice.length - 1].label + ', ' + slice.length + ' samples)';
      var renderedCount = 0;
      for (var i = 0; i < allLaneKeys.length; i++) {
        var lk = allLaneKeys[i];
        if (!hiddenLanes[lk] && laneCatalog[lk]) {
          lanesHost.appendChild(drawLane(laneCatalog[lk], slice));
          renderedCount++;
        }
      }
      if (renderedCount === 0) {
        lanesHost.appendChild(el('p', 'light-muted', 'Select one or more metric lanes above to display charts.'));
      }
    }

    renderAllLanes();
    return wrap;
  }

  function parsePipeCells(line) {
    if (!line || line.length < 3 || line.charAt(0) !== '|' || line.charAt(line.length - 1) !== '|') return null;
    var parts = line.slice(1, -1).split('|');
    if (parts.length < 2) return null;
    var out = [];
    for (var i = 0; i < parts.length; i++) out.push(parts[i].trim());
    return out;
  }

  function renderSectionLines(box, lines) {
    var kvRows = [];
    var bullets = [];
    var pipeRows = [];
    function flushKV() {
      if (!kvRows.length) return;
      var tbl = el('table', 'light-table');
      var tb = el('tbody');
      for (var ri = 0; ri < kvRows.length; ri++) {
        var tr = el('tr');
        var th = el('th', '', kvRows[ri][0]);
        th.style.width = '220px';
        tr.appendChild(th);
        tr.appendChild(el('td', '', kvRows[ri][1]));
        tb.appendChild(tr);
      }
      tbl.appendChild(tb);
      box.appendChild(tbl);
      kvRows = [];
    }
    function flushBullets() {
      if (!bullets.length) return;
      var ul = el('ul', 'light-list');
      for (var bi = 0; bi < bullets.length; bi++) {
        ul.appendChild(el('li', '', bullets[bi]));
      }
      box.appendChild(ul);
      bullets = [];
    }
    function flushPipeTable() {
      if (!pipeRows.length) return;
      var tbl = el('table', 'light-table');
      var thd = el('thead');
      var htr = el('tr');
      for (var hi = 0; hi < pipeRows[0].length; hi++) {
        htr.appendChild(el('th', '', pipeRows[0][hi]));
      }
      thd.appendChild(htr);
      tbl.appendChild(thd);
      if (pipeRows.length > 1) {
        var tb = el('tbody');
        for (var ri = 1; ri < pipeRows.length; ri++) {
          var tr = el('tr');
          for (var ci = 0; ci < pipeRows[ri].length; ci++) {
            tr.appendChild(el('td', '', pipeRows[ri][ci]));
          }
          tb.appendChild(tr);
        }
        tbl.appendChild(tb);
      }
      box.appendChild(tbl);
      pipeRows = [];
    }
    for (var i = 0; i < lines.length; i++) {
      var line = String(lines[i] || '').trim();
      if (!line) continue;
      var pipeCells = parsePipeCells(line);
      if (pipeCells) {
        flushKV();
        flushBullets();
        pipeRows.push(pipeCells);
        continue;
      }
      if (line.indexOf('- ') === 0) {
        flushKV();
        flushPipeTable();
        bullets.push(line.slice(2).trim());
        continue;
      }
      var colonIdx = line.indexOf(': ');
      if (colonIdx > 0 && colonIdx <= 40 && line.indexOf('http://') !== 0 && line.indexOf('https://') !== 0) {
        flushBullets();
        flushPipeTable();
        kvRows.push([line.slice(0, colonIdx), line.slice(colonIdx + 2)]);
      } else {
        flushKV();
        flushPipeTable();
        bullets.push(line);
      }
    }
    flushKV();
    flushPipeTable();
    flushBullets();
  }

  function renderBlockBody(payload, blk) {
    var box = el('div', '');
    if (blk.snapshot) {
      var snap = blk.snapshot;
      if (snap.facts && snap.facts.length) {
        var fg = el('div', 'light-kpi-grid');
        for (var fi = 0; fi < snap.facts.length; fi++) {
          var f = snap.facts[fi];
          var ft = el('div', 'light-kpi-tile ' + (f.tone || ''));
          ft.appendChild(el('div', 'light-kpi-label', f.label));
          ft.appendChild(el('div', 'light-kpi-val', f.value));
          fg.appendChild(ft);
        }
        box.appendChild(fg);
      }
      if (snap.figures && snap.figures.length) {
        for (var gi = 0; gi < snap.figures.length; gi++) {
          var fig = snap.figures[gi];
          if (typeof fig.data_uri === 'string' && fig.data_uri.indexOf('data:image/png;base64,') === 0) {
            var figWrap = el('figure', 'light-snap-fig');
            var img = el('img', '');
            img.src = fig.data_uri;
            img.alt = fig.alt || fig.title || 'Captured figure';
            figWrap.appendChild(img);
            if (fig.title) figWrap.appendChild(el('figcaption', 'light-muted', fig.title));
            box.appendChild(figWrap);
          }
        }
      }
      if (snap.tables && snap.tables.length) {
        for (var ti = 0; ti < snap.tables.length; ti++) {
          var tblData = snap.tables[ti];
          var tw = el('div', 'light-table-wrap');
          var t = el('table', 'light-table');
          if (tblData.caption) t.appendChild(el('caption', 'light-muted', tblData.caption));
          var thd = el('thead');
          var thr = el('tr');
          var cols = tblData.columns || [];
          for (var ci = 0; ci < cols.length; ci++) {
            thr.appendChild(el('th', cols[ci].numeric ? 'num' : '', cols[ci].label));
          }
          thd.appendChild(thr);
          t.appendChild(thd);
          var tbd = el('tbody');
          var trows = tblData.rows || [];
          for (var ri = 0; ri < trows.length; ri++) {
            var tr = el('tr');
            for (var rci = 0; rci < trows[ri].length; rci++) {
              tr.appendChild(el('td', (cols[rci] && cols[rci].numeric) ? 'num' : '', trows[ri][rci]));
            }
            tbd.appendChild(tr);
          }
          t.appendChild(tbd);
          tw.appendChild(t);
          box.appendChild(tw);
        }
      }
      if (snap.notes && snap.notes.length) {
        var ul = el('ul', 'light-list');
        for (var ni = 0; ni < snap.notes.length; ni++) ul.appendChild(el('li', '', snap.notes[ni]));
        box.appendChild(ul);
      }
      if (blk.provenance) box.appendChild(el('p', 'light-muted', blk.provenance));
      return box;
    }

    var k = blk.target_key;
    if (k === 'verdict' || k === 'official_outcome') {
      var v = payload.verdict || {};
      var row = el('div', 'light-controls-row');
      var vTone = !payload.verdict || !v.status ? 'neutral' : (v.failed ? 'fail' : (v.conditional ? 'warn' : 'pass'));
      row.appendChild(makeBadge(v.status || 'UNKNOWN', vTone));
      row.appendChild(el('span', '', v.explanation || (!payload.verdict ? 'Verdict was not evaluated for this view.' : '')));
      box.appendChild(row);
      if (payload.annotations && payload.annotations.verdict_override) {
        var ovLine = 'Analyst assessment: ' + payload.annotations.verdict_override;
        if (payload.annotations.verdict_explanation) ovLine += ' — ' + payload.annotations.verdict_explanation;
        box.appendChild(el('p', 'light-muted', ovLine));
      }
      if (payload.annotations && payload.annotations.executive_narrative) {
        box.appendChild(el('p', 'light-note', payload.annotations.executive_narrative));
      }
      return box;
    }
    if (k === 'kpi_scorecard' || k === 'executive_overview' || k === 'technical_overview') {
      box.appendChild(renderKPICard(payload, blk));
      return box;
    }
    if (k === 'graphs' || k === 'timeline') {
      box.appendChild(renderTimelineCard(payload, blk));
      return box;
    }
    if (k === 'summary_timeline') {
      var stPoints = payload.timeline || [];
      if (!stPoints.length) {
        box.appendChild(el('p', 'light-muted', 'No interval summary timeline was captured for this run.'));
        return box;
      }
      var hasStTarget = stPoints.some(function (pt) {
        return typeof pt.target_tps === 'number' && isFinite(pt.target_tps) && pt.target_tps > 0;
      });
      var stCols = [
        { key: 't_ms', label: 'Interval', numeric: true, searchText: function (r) { return r.label || ''; }, render: function (td, r) { td.textContent = r.label || '—'; } },
        { key: 'vusers', label: 'VUsers', numeric: true, render: function (td, r) { td.textContent = fmtNum(r.vusers); } },
        { key: 'tps', label: 'TPS', numeric: true, render: function (td, r) { td.textContent = fmtNum(r.tps, 1); } }
      ];
      if (hasStTarget) {
        stCols.push({ key: 'target_tps', label: 'Target TPS', numeric: true, render: function (td, r) { td.textContent = fmtNum(r.target_tps || 0, 1); } });
      }
      stCols.push(
        { key: 'p95_ms', label: 'P95', numeric: true, sortValue: function (r) { return r.has_p95 === false ? null : r.p95_ms; }, render: function (td, r) { td.textContent = r.has_p95 === false ? '—' : fmtMs(r.p95_ms); } },
        { key: 'error_pct', label: 'Error %', numeric: true, render: function (td, r) { td.textContent = fmtPct(r.error_pct); } },
        { key: 'total_tx', label: 'Transactions', numeric: true, render: function (td, r) { td.textContent = fmtNum(r.total_tx || 0); } },
        { key: 'total_errors', label: 'Errors', numeric: true, render: function (td, r) { td.textContent = fmtNum(r.total_errors || 0); } }
      );
      box.appendChild(buildSortableTable(stCols, stPoints, { defaultSortKey: 't_ms', defaultSortDir: 'asc', searchPlaceholder: 'Filter intervals…' }));
      return box;
    }
    if (k === 'goal_attainment') {
      var ga = payload.overview && payload.overview.goal_attainment;
      if (ga) {
        var gaGrid = el('div', 'light-kpi-grid');
        var gaMetrics = [
          ['Target TPS', fmtNum(ga.target_average_tps, 1)],
          ['Achieved TPS', fmtNum(ga.achieved_average_tps, 1)],
          ['Windows On Target', fmtNum(ga.within_windows) + ' / ' + fmtNum(ga.windows)],
          ['Over / Under', fmtNum(ga.over_windows) + ' / ' + fmtNum(ga.under_windows)]
        ];
        for (var gi2 = 0; gi2 < gaMetrics.length; gi2++) {
          var gt = el('div', 'light-kpi-tile');
          gt.appendChild(el('div', 'light-kpi-label', gaMetrics[gi2][0]));
          gt.appendChild(el('div', 'light-kpi-val', gaMetrics[gi2][1]));
          gaGrid.appendChild(gt);
        }
        box.appendChild(gaGrid);
      } else {
        box.appendChild(el('p', 'light-muted', 'No goal attainment summary was recorded for this run.'));
      }
      return box;
    }
    if (k === 'sla_rollup' || k === 'sla_detail' || k === 'sla_scoreboard') {
      if (payload.sla_rows && payload.sla_rows.length) {
        if (payload.sla_truncated > 0) {
          box.appendChild(el('p', 'light-muted', 'Showing Top ' + payload.sla_rows.length + ' SLA rules (' + payload.sla_truncated + ' additional rules omitted).'));
        }
        box.appendChild(buildSortableTable([
          { key: 'name', label: 'Transaction' },
          { key: 'volume', label: 'Volume', numeric: true, render: function (td, r) { td.textContent = fmtNum(r.volume); } },
          { key: 'p95_ms', label: 'P95', numeric: true, sortValue: function (r) { return r.p95_unavailable ? null : r.p95_ms; }, render: function (td, r) { td.textContent = r.p95_unavailable ? '—' : (fmtMs(r.p95_ms) + (r.approximate ? ' *' : '')); } },
          { key: 'sla_ms', label: 'SLA limit', numeric: true, render: function (td, r) { td.textContent = r.has_sla ? fmtMs(r.sla_ms) : '—'; } },
          { key: 'error_pct', label: 'Error %', numeric: true, render: function (td, r) { td.textContent = fmtPct(r.error_pct); } },
          { key: 'result', label: 'Status', render: function (td, r) { td.appendChild(makeBadge(r.result, r.result_kind)); } }
        ], payload.sla_rows, { statusFilterKey: 'result_kind', searchPlaceholder: 'Filter SLAs…' }));
      } else if (blk.section_lines && blk.section_lines.length) {
        renderSectionLines(box, blk.section_lines);
      } else {
        box.appendChild(el('p', 'light-muted', 'No SLA compliance rows recorded.'));
      }
      return box;
    }
    if (k === 'actions' || k === 'group_breakdown') {
      var actPop = payload.population || payload.kpi_default || 'transaction';
      var gAll = payload.groups || {};
      var grpRows = gAll[actPop] || (actPop === 'script' ? gAll.transaction : null) || ((!gAll.transaction && !gAll.action) ? gAll.overall : null);
      var hasGrpRows = !!(grpRows && grpRows.length > 0);
      if (hasGrpRows) {
        box.appendChild(buildSortableTable([
          { key: 'name', label: 'Group' },
          { key: 'transactions', label: 'Count', numeric: true, render: function (td, r) { td.textContent = fmtNum(r.transactions); } },
          { key: 'errors', label: 'Errors', numeric: true, render: function (td, r) { td.textContent = fmtNum(r.errors); } },
          { key: 'error_pct', label: 'Error %', numeric: true, render: function (td, r) { td.textContent = fmtPct(r.error_pct); } },
          { key: 'avg_response_ms', label: 'Avg', numeric: true, render: function (td, r) { td.textContent = fmtMs(r.avg_response_ms); } },
          { key: 'p95_ms', label: 'P95', numeric: true, sortValue: function (r) { return r.p95_unavailable ? null : r.p95_ms; }, render: function (td, r) { td.textContent = r.p95_unavailable ? '—' : (fmtMs(r.p95_ms) + (r.approximate ? ' *' : '')); } },
          { key: 'peak_tps', label: 'Peak TPS', numeric: true, render: function (td, r) { td.textContent = fmtNum(r.peak_tps, 1); } }
        ], grpRows, { defaultSortKey: 'transactions', defaultSortDir: 'desc', searchPlaceholder: 'Filter groups…' }));
      }
      var tAll = payload.transactions || {};
      var txSet = tAll[actPop] || (!payload.kpis ? tAll.action : null);
      var hasTxRows = !!(txSet && txSet.rows && txSet.rows.length > 0);
      if (hasTxRows) {
        if (txSet.omitted_count > 0) {
          box.appendChild(el('p', 'light-muted', 'Showing Top ' + txSet.rows.length + ' items (' + txSet.omitted_count + ' additional items omitted).'));
        }
        box.appendChild(buildSortableTable([
          { key: 'name', label: 'Name' },
          { key: 'transactions', label: 'Count', numeric: true, render: function (td, r) { td.textContent = fmtNum(r.transactions); } },
          { key: 'errors', label: 'Errors', numeric: true, render: function (td, r) { td.textContent = fmtNum(r.errors); } },
          { key: 'error_pct', label: 'Error %', numeric: true, render: function (td, r) { td.textContent = fmtPct(r.error_pct); } },
          { key: 'avg_response_ms', label: 'Avg', numeric: true, render: function (td, r) { td.textContent = fmtMs(r.avg_response_ms); } },
          { key: 'p95_ms', label: 'P95', numeric: true, sortValue: function (r) { return r.p95_unavailable ? null : r.p95_ms; }, render: function (td, r) { td.textContent = r.p95_unavailable ? '—' : (fmtMs(r.p95_ms) + (r.approximate ? ' *' : '')); } },
          { key: 'peak_tps', label: 'Peak TPS', numeric: true, render: function (td, r) { td.textContent = fmtNum(r.peak_tps, 1); } }
        ], txSet.rows, { defaultSortKey: 'transactions', defaultSortDir: 'desc', searchPlaceholder: 'Filter top actions…' }));
      }
      if (!hasGrpRows && !hasTxRows) {
        if (blk.section_lines && blk.section_lines.length) {
          renderSectionLines(box, blk.section_lines);
        } else {
          box.appendChild(el('p', 'light-muted', blk.caveat || 'No action or group summary rows were recorded for this run.'));
        }
      }
      return box;
    }
    if (k === 'errors' || k === 'error_patterns' || k === 'errors_state') {
      if (payload.error_patterns && payload.error_patterns.length) {
        if (payload.errors_truncated > 0) {
          box.appendChild(el('p', 'light-muted', 'Showing Top ' + payload.error_patterns.length + ' patterns (' + payload.errors_truncated + ' additional patterns omitted; raw payload snapshots omitted).'));
        }
        box.appendChild(buildSortableTable([
          { key: 'signature', label: 'Error signature', render: function (td, r) { td.className = 'light-mono'; td.textContent = r.signature; } },
          { key: 'count', label: 'Count', numeric: true, render: function (td, r) { td.textContent = fmtNum(r.count); } },
          { key: 'actions', label: 'Actions', sortable: false, render: function (td, r) { td.textContent = (r.actions || []).join(', ') || '—'; } },
          { key: 'sample', label: 'Sample', sortable: false, render: function (td, r) { td.className = 'light-mono'; td.textContent = r.sample || '—'; } }
        ], payload.error_patterns, { defaultSortKey: 'count', defaultSortDir: 'desc', searchPlaceholder: 'Search error patterns…' }));
      } else {
        var errPopSet = payload.kpis && payload.kpis[payload.kpi_default || payload.population];
        var effErrs = (errPopSet && typeof errPopSet.errors === 'number') ? errPopSet.errors : (payload.overview ? payload.overview.errors : 0);
        var effErrPct = (errPopSet && typeof errPopSet.count === 'number' && errPopSet.count > 0 && typeof errPopSet.errors === 'number')
          ? (errPopSet.errors * 100 / errPopSet.count)
          : (payload.overview ? payload.overview.error_pct : 0);
        if (effErrs > 0) {
          box.appendChild(el('p', 'light-muted', fmtNum(effErrs) + ' errors recorded (' + fmtPct(effErrPct) + '); no grouped error signatures were captured.'));
          if (blk.section_lines && blk.section_lines.length) {
            renderSectionLines(box, blk.section_lines);
          }
        } else {
          box.appendChild(el('p', 'light-muted', 'No errors were recorded.'));
        }
      }
      return box;
    }
    if ((k === 'time_anatomy' || k === 'anatomy_stack') && payload.time_anatomy && payload.time_anatomy.length) {
      box.appendChild(buildSortableTable([
        { key: 'name', label: 'Transaction' },
        { key: 'instances', label: 'Instances', numeric: true, render: function (td, r) { td.textContent = fmtNum(r.instances); } },
        { key: 'avg_ms', label: 'Avg duration', numeric: true, render: function (td, r) { td.textContent = fmtMs(r.avg_ms); } },
        { key: 'p95_ms', label: 'P95 duration', numeric: true, render: function (td, r) { td.textContent = fmtMs(r.p95_ms); } },
        { key: 'dns_ms', label: 'DNS', numeric: true, render: function (td, r) { td.textContent = fmtMs(r.dns_ms); } },
        { key: 'connect_ms', label: 'Connect', numeric: true, render: function (td, r) { td.textContent = fmtMs(r.connect_ms); } },
        { key: 'tls_ms', label: 'TLS', numeric: true, render: function (td, r) { td.textContent = fmtMs(r.tls_ms); } },
        { key: 'server_ms', label: 'Server/TTFB', numeric: true, render: function (td, r) { td.textContent = fmtMs(r.server_ms); } },
        { key: 'download_ms', label: 'Download', numeric: true, render: function (td, r) { td.textContent = fmtMs(r.download_ms); } }
      ], payload.time_anatomy, { defaultSortKey: 'p95_ms', defaultSortDir: 'desc', searchPlaceholder: 'Filter time anatomy…' }));
      return box;
    }
    if (k === 'insights' && payload.insights && payload.insights.length) {
      var iul = el('ul', 'light-list');
      for (var ii2 = 0; ii2 < payload.insights.length; ii2++) {
        var insItem = payload.insights[ii2];
        var ili = el('li');
        ili.appendChild(makeBadge(insItem.severity || 'info', insItem.severity === 'major' || insItem.severity === 'high' ? 'fail' : (insItem.severity === 'minor' || insItem.severity === 'medium' ? 'warn' : 'neutral')));
        ili.appendChild(el('span', '', ' ' + (insItem.title ? insItem.title + ': ' : '') + insItem.summary));
        iul.appendChild(ili);
      }
      box.appendChild(iul);
      return box;
    }
    if ((k === 'findings' || k === 'risk_summary') && payload.findings && payload.findings.length) {
      var ful = el('ul', 'light-list');
      for (var fi2 = 0; fi2 < payload.findings.length; fi2++) {
        var item = payload.findings[fi2];
        var li = el('li');
        li.appendChild(makeBadge(item.severity || 'info', item.severity === 'major' || item.severity === 'high' ? 'fail' : (item.severity === 'minor' || item.severity === 'medium' ? 'warn' : 'neutral')));
        li.appendChild(el('span', '', ' ' + (item.title ? item.title + ': ' : '') + item.summary));
        ful.appendChild(li);
      }
      box.appendChild(ful);
      return box;
    }
    if (k === 'rca' && payload.root_cause) {
      var rc = payload.root_cause;
      var rcLines = function (parent, lines) {
        if (!lines || !lines.length) return;
        var lul = el('ul', 'light-list');
        for (var li2 = 0; li2 < lines.length; li2++) lul.appendChild(el('li', '', lines[li2]));
        parent.appendChild(lul);
      };
      var rcRows = function (parent, rows) {
        for (var ri = 0; rows && ri < rows.length; ri++) {
          var label = rows[ri].label ? rows[ri].label + ': ' : '';
          if (rows[ri].values.length === 1) { parent.appendChild(el('div', '', label + rows[ri].values[0])); continue; }
          var many = el('div', '', label);
          rcLines(many, rows[ri].values);
          parent.appendChild(many);
        }
      };
      var rcChart = function (parent, src, alt) {
        if (typeof src !== 'string' || src.indexOf('data:image/svg+xml;base64,') !== 0) return;
        var fig = el('figure', 'light-snap-fig');
        var img = el('img', '');
        img.src = src;
        img.alt = alt;
        fig.appendChild(img);
        parent.appendChild(fig);
      };
      rcRows(box, rc.facts);
      if (rc.hypotheses && rc.hypotheses.length) {
        var hul = el('ul', 'light-list');
        for (var hi = 0; hi < rc.hypotheses.length; hi++) {
          var hy = rc.hypotheses[hi];
          var hli = el('li');
          hli.appendChild(el('strong', '', '#' + hy.rank + ' ' + hy.title + (hy.strength ? ' (' + hy.strength + ')' : '')));
          rcRows(hli, hy.rows);
          rcChart(hli, hy.chart, 'Cause against symptom: ' + hy.title);
          hul.appendChild(hli);
        }
        box.appendChild(hul);
      }
      rcChart(box, rc.chart, 'Not explained: what changed');
      for (var gi = 0; rc.groups && gi < rc.groups.length; gi++) {
        var group = rc.groups[gi];
        if (group.title) box.appendChild(el('h4', '', group.title));
        var gul = group.title ? el('ul', 'light-list') : box;
        for (var ii3 = 0; ii3 < group.items.length; ii3++) {
          var gli = el(group.title ? 'li' : 'p', group.title ? '' : 'light-muted', group.items[ii3].text);
          rcLines(gli, group.items[ii3].details);
          gul.appendChild(gli);
        }
        if (gul !== box) box.appendChild(gul);
      }
      return box;
    }
    if (k === 'scalability' && (payload.scalability || (payload.load_stages && payload.load_stages.length))) {
      if (payload.scalability) {
        var sc = payload.scalability;
        var info = [];
        if (sc.knee_at_vusers) info.push('Throughput knee ' + (sc.knee_last_good_vusers ? 'between ' + sc.knee_last_good_vusers + ' and ' : 'at ') + sc.knee_at_vusers + ' VUsers');
        if (sc.sla_crossed_at_vusers) info.push('SLA crossed at ' + sc.sla_crossed_at_vusers + ' VUsers');
        if (info.length) box.appendChild(el('p', '', info.join(' · ')));
        if (sc.points && sc.points.length) {
          box.appendChild(buildSortableTable([
            { key: 'stage_index', label: 'Stage', numeric: true },
            { key: 'vusers', label: 'VUsers', numeric: true },
            { key: 'throughput', label: 'TPS', numeric: true, render: function (td, r) { td.textContent = fmtNum(r.throughput, 1); } },
            { key: 'p95_ms', label: 'P95', numeric: true, render: function (td, r) { td.textContent = fmtMs(r.p95_ms); } }
          ], sc.points, { defaultSortKey: 'stage_index', defaultSortDir: 'asc' }));
        }
      }
      if (payload.load_stages && payload.load_stages.length) {
        box.appendChild(buildSortableTable([
          { key: 'name', label: 'Stage', searchText: function (r) { return r.name || ('Stage ' + r.stage_index); }, render: function (td, r) { td.textContent = r.name || ('Stage ' + r.stage_index); } },
          { key: 'target_vusers', label: 'Target VUsers', numeric: true, render: function (td, r) { td.textContent = fmtNum(r.target_vusers); } },
          { key: 'requests', label: 'Requests', numeric: true, render: function (td, r) { td.textContent = fmtNum(r.requests); } },
          { key: 'error_rate_pct', label: 'Error %', numeric: true, render: function (td, r) { td.textContent = fmtPct(r.error_rate_pct); } },
          { key: 'throughput', label: 'TPS', numeric: true, render: function (td, r) { td.textContent = fmtNum(r.throughput, 1); } },
          { key: 'p95_ms', label: 'P95', numeric: true, sortValue: function (r) { return (!r.requests || String(r.percentile_quality || '').toLowerCase() === 'unavailable') ? null : r.p95_ms; }, render: function (td, r) { td.textContent = (!r.requests || String(r.percentile_quality || '').toLowerCase() === 'unavailable') ? '—' : fmtMs(r.p95_ms); } }
        ], payload.load_stages, { defaultSortKey: 'stage_index', defaultSortDir: 'asc', searchPlaceholder: 'Filter load stages…' }));
      }
      return box;
    }
    if ((k === 'network_phases' || k === 'connection') && payload.network_phases) {
      var np = payload.network_phases;
      var npRows = [];
      if (np.overall && np.overall.count) {
        npRows.push({ scope: 'Overall HTTP', count: np.overall.count, dns: np.overall.avg_dns_ms, conn: np.overall.avg_connect_ms, tls: np.overall.avg_tls_ms, ttfb: np.overall.avg_ttfb_ms, max_ttfb: np.overall.max_ttfb_ms });
      }
      if (np.by_http_version) {
        var vers = Object.keys(np.by_http_version).sort();
        for (var vi = 0; vi < vers.length; vi++) {
          var vp = np.by_http_version[vers[vi]];
          if (vp && vp.count) {
            npRows.push({ scope: 'HTTP/' + vers[vi], count: vp.count, dns: vp.avg_dns_ms, conn: vp.avg_connect_ms, tls: vp.avg_tls_ms, ttfb: vp.avg_ttfb_ms, max_ttfb: vp.max_ttfb_ms });
          }
        }
      }
      if (npRows.length) {
        box.appendChild(buildSortableTable([
          { key: 'scope', label: 'Protocol slice' },
          { key: 'count', label: 'Samples', numeric: true, render: function (td, r) { td.textContent = fmtNum(r.count); } },
          { key: 'dns', label: 'Avg DNS', numeric: true, render: function (td, r) { td.textContent = fmtMs(r.dns); } },
          { key: 'conn', label: 'Avg Connect', numeric: true, render: function (td, r) { td.textContent = fmtMs(r.conn); } },
          { key: 'tls', label: 'Avg TLS', numeric: true, render: function (td, r) { td.textContent = fmtMs(r.tls); } },
          { key: 'ttfb', label: 'Avg TTFB', numeric: true, render: function (td, r) { td.textContent = fmtMs(r.ttfb); } },
          { key: 'max_ttfb', label: 'Max TTFB', numeric: true, render: function (td, r) { td.textContent = fmtMs(r.max_ttfb); } }
        ], npRows, { defaultSortKey: 'count', defaultSortDir: 'desc', searchPlaceholder: 'Filter HTTP versions…' }));
      }
      return box;
    }
    if ((k === 'dashboard_panels' || k === 'imported_dashboards' || k === 'system_under_test') && payload.dashboards && payload.dashboards.dashboards && payload.dashboards.dashboards.length) {
      var dbs = payload.dashboards.dashboards;
      var panelRows = [];
      for (var di = 0; di < dbs.length; di++) {
        var db = dbs[di];
        var plist = db.panels || [];
        for (var pi = 0; pi < plist.length; pi++) {
          var pn = plist[pi];
          panelRows.push({
            dashboard: db.title || 'Dashboard',
            title: pn.title || pn.kind || 'Panel',
            kind: pn.kind || '—',
            unit: pn.unit || '',
            avg: pn.avg,
            max: pn.max,
            last: typeof pn.last === 'number' ? pn.last : (typeof pn.value === 'number' ? pn.value : null),
            error: pn.error || ''
          });
        }
      }
      if (panelRows.length) {
        box.appendChild(buildSortableTable([
          { key: 'dashboard', label: 'Dashboard' },
          { key: 'title', label: 'Panel' },
          { key: 'kind', label: 'Kind' },
          { key: 'avg', label: 'Avg', numeric: true, render: function (td, r) { td.textContent = typeof r.avg === 'number' ? fmtNum(r.avg, 1) + (r.unit ? ' ' + r.unit : '') : '—'; } },
          { key: 'max', label: 'Max', numeric: true, render: function (td, r) { td.textContent = typeof r.max === 'number' ? fmtNum(r.max, 1) + (r.unit ? ' ' + r.unit : '') : '—'; } },
          { key: 'last', label: 'Latest', numeric: true, sortValue: function (r) { return (!r.error && typeof r.last === 'number') ? r.last : null; }, searchText: function (r) { return r.error || ''; }, render: function (td, r) { td.textContent = r.error ? ('Error: ' + r.error) : (typeof r.last === 'number' ? fmtNum(r.last, 1) + (r.unit ? ' ' + r.unit : '') : '—'); } }
        ], panelRows, { defaultSortKey: 'dashboard', defaultSortDir: 'asc', searchPlaceholder: 'Filter panels…' }));
      } else {
        box.appendChild(el('p', 'light-muted', 'No dashboard panels were captured for this run.'));
      }
      return box;
    }
    if (k === 'release_trend' && payload.release_trend) {
      var rt = payload.release_trend;
      var rtRow = el('div', 'light-controls-row');
      rtRow.appendChild(makeBadge(rt.regressed ? 'REGRESSED' : 'STABLE', rt.regressed ? 'fail' : 'pass'));
      rtRow.appendChild(el('span', '', (rt.release_name || rt.release_id || 'Release') + ' · ' + fmtNum(rt.run_count) + ' runs'));
      box.appendChild(rtRow);
      if (rt.note) box.appendChild(el('p', 'light-muted', rt.note));
      if (rt.regressions && rt.regressions.length) {
        var rUl = el('ul', 'light-list');
        for (var rgI = 0; rgI < rt.regressions.length; rgI++) rUl.appendChild(el('li', '', rt.regressions[rgI]));
        box.appendChild(rUl);
      }
      var trendPoints = [];
      if (rt.current && rt.current.run_id) trendPoints.push({ role: 'Current', name: rt.current.run_name || rt.current.run_id, avg_response_ms: rt.current.avg_response_ms, error_pct: rt.current.error_pct, peak_tps: rt.current.peak_tps });
      if (rt.baseline && rt.baseline.run_id) trendPoints.push({ role: 'Prior baseline', name: rt.baseline.run_name || rt.baseline.run_id, avg_response_ms: rt.baseline.avg_response_ms, error_pct: rt.baseline.error_pct, peak_tps: rt.baseline.peak_tps });
      if (trendPoints.length) {
        box.appendChild(buildSortableTable([
          { key: 'role', label: 'Point' },
          { key: 'name', label: 'Run' },
          { key: 'avg_response_ms', label: 'Avg ms', numeric: true, render: function (td, r) { td.textContent = fmtMs(r.avg_response_ms); } },
          { key: 'error_pct', label: 'Error %', numeric: true, render: function (td, r) { td.textContent = fmtPct(r.error_pct); } },
          { key: 'peak_tps', label: 'Peak TPS', numeric: true, render: function (td, r) { td.textContent = fmtNum(r.peak_tps, 1); } }
        ], trendPoints, { defaultSortKey: 'role', defaultSortDir: 'asc' }));
      }
      return box;
    }
    if (k === 'browser' && payload.browser) {
      if (payload.browser.documents) {
        var bg = el('div', 'light-kpi-grid');
        var bd = payload.browser.documents || {};
        var bMetrics = [
          ['Document Loads', fmtNum(bd.document_loads || 0)],
          ['Avg LCP', fmtMs(bd.avg_lcp_ms)],
          ['Avg FCP', fmtMs(bd.avg_fcp_ms)],
          ['Avg INP', fmtMs(bd.avg_inp_ms)],
          ['Avg TTFB', fmtMs(bd.avg_ttfb_ms)]
        ];
        for (var bi = 0; bi < bMetrics.length; bi++) {
          var bTile = el('div', 'light-kpi-tile');
          bTile.appendChild(el('div', 'light-kpi-label', bMetrics[bi][0]));
          bTile.appendChild(el('div', 'light-kpi-val', bMetrics[bi][1]));
          bg.appendChild(bTile);
        }
        box.appendChild(bg);
      }
      if (payload.browser.soft_navigation) {
        box.appendChild(el('p', 'light-muted', 'Soft navigation: ' + payload.browser.soft_navigation));
      }
      if (blk.section_lines && blk.section_lines.length) {
        renderSectionLines(box, blk.section_lines);
      }
      return box;
    }
    if (k === 'targets' && payload.setup && payload.setup.targets && payload.setup.targets.length) {
      box.appendChild(buildSortableTable([
        { key: 'host', label: 'Target host' },
        { key: 'protocol', label: 'Protocol' },
        { key: 'requests', label: 'Requests', numeric: true, render: function (td, r) { td.textContent = fmtNum(r.requests); } },
        { key: 'share_pct', label: 'Share %', numeric: true, render: function (td, r) { td.textContent = fmtPct(r.share_pct); } }
      ], payload.setup.targets, { defaultSortKey: 'requests', defaultSortDir: 'desc' }));
      return box;
    }
    if (k === 'test_setup' || k === 'planned_observed_load' || k === 'setup') {
      var sp = payload.setup || {};
      if (blk.section_lines && blk.section_lines.length) {
        renderSectionLines(box, blk.section_lines);
      } else {
        if (sp.termination_reason) box.appendChild(el('p', '', 'Termination reason: ' + sp.termination_reason));
        if (sp.vuser_groups && sp.vuser_groups.length) {
          box.appendChild(el('p', '', 'VUser groups: ' + sp.vuser_groups.join(', ')));
        }
      }
      if (sp.targets && sp.targets.length) {
        box.appendChild(buildSortableTable([
          { key: 'host', label: 'Target host' },
          { key: 'protocol', label: 'Protocol' },
          { key: 'requests', label: 'Requests', numeric: true, render: function (td, r) { td.textContent = fmtNum(r.requests); } },
          { key: 'share_pct', label: 'Share %', numeric: true, render: function (td, r) { td.textContent = fmtPct(r.share_pct); } }
        ], sp.targets, { defaultSortKey: 'requests', defaultSortDir: 'desc' }));
      }
      return box;
    }
    if ((k === 'resources' || k === 'resource_peaks') && payload.resource_peaks) {
      var rp = payload.resource_peaks;
      var rg = el('div', 'light-kpi-grid');
      var rMetrics = [
        ['Peak CPU %', fmtPct(rp.cpu_process_pct)],
        ['Peak Memory MB', fmtNum(rp.mem_process_mb, 1)],
        ['Net Sent KB/s', fmtNum(rp.net_sent_kbps, 1)],
        ['Net Recv KB/s', fmtNum(rp.net_recv_kbps, 1)]
      ];
      if (rp.disk_read_kbps > 0 || rp.disk_write_kbps > 0) {
        rMetrics.push(['Disk Read KB/s', fmtNum(rp.disk_read_kbps, 1)], ['Disk Write KB/s', fmtNum(rp.disk_write_kbps, 1)]);
      }
      if (rp.container_cpu_usage_pct > 0 || rp.container_memory_usage_pct > 0) {
        rMetrics.push(['Container CPU %', fmtPct(rp.container_cpu_usage_pct)], ['Container Memory %', fmtPct(rp.container_memory_usage_pct)]);
      }
      for (var ri2 = 0; ri2 < rMetrics.length; ri2++) {
        var rTile = el('div', 'light-kpi-tile');
        rTile.appendChild(el('div', 'light-kpi-label', rMetrics[ri2][0]));
        rTile.appendChild(el('div', 'light-kpi-val', rMetrics[ri2][1]));
        rg.appendChild(rTile);
      }
      box.appendChild(rg);
      return box;
    }
    if (k === 'baseline_comparison' && payload.baseline) {
      var bs = payload.baseline;
      if (bs.verdict || bs.summary) {
        var bsHdr = el('div', 'light-controls-row');
        if (bs.verdict) {
          var bsTone = bs.verdict === 'regressed' || bs.verdict === 'fail' ? 'fail' : (bs.verdict === 'improved' || bs.verdict === 'pass' ? 'pass' : 'warn');
          bsHdr.appendChild(makeBadge(bs.verdict.toUpperCase(), bsTone));
        }
        if (bs.summary) bsHdr.appendChild(el('span', '', bs.summary));
        box.appendChild(bsHdr);
      }
      if (bs.warnings && bs.warnings.length) {
        var bsWarn = el('ul', 'light-list');
        for (var bwi = 0; bwi < bs.warnings.length; bwi++) bsWarn.appendChild(el('li', '', bs.warnings[bwi]));
        box.appendChild(bsWarn);
      }
      if (bs.omitted_rows > 0) {
        box.appendChild(el('p', 'light-muted', 'Showing Top ' + (bs.rows ? bs.rows.length : 0) + ' comparison deltas (' + bs.omitted_rows + ' additional rows omitted).'));
      }
      if (bs.rows && bs.rows.length) {
        var hasBsGroup = bs.rows.some(function (row) { return Boolean(row.group); });
        var bsCols = [{ key: 'name', label: 'Transaction' }];
        if (hasBsGroup) bsCols.push({ key: 'group', label: 'Group' });
        bsCols.push(
          { key: 'current_p95', label: 'Current P95', numeric: true, sortValue: function (r) { return r.current_p95_unavailable ? null : r.current_p95; }, render: function (td, r) { td.textContent = r.current_p95_unavailable ? '—' : fmtMs(r.current_p95); } },
          { key: 'baseline_p95', label: 'Baseline P95', numeric: true, sortValue: function (r) { return r.baseline_p95_unavailable ? null : r.baseline_p95; }, render: function (td, r) { td.textContent = r.baseline_p95_unavailable ? '—' : fmtMs(r.baseline_p95); } },
          { key: 'delta_pct', label: 'Delta %', numeric: true, sortValue: function (r) { return typeof r.delta_pct === 'number' && isFinite(r.delta_pct) ? r.delta_pct : null; }, render: function (td, r) { td.textContent = typeof r.delta_pct === 'number' && isFinite(r.delta_pct) ? r.delta_pct.toFixed(1) + '%' : '—'; } }
        );
        box.appendChild(buildSortableTable(bsCols, bs.rows, { defaultSortKey: 'delta_pct', defaultSortDir: 'desc', searchPlaceholder: 'Filter baseline comparison…' }));
      }
      return box;
    }
    if (blk.section_lines && blk.section_lines.length) {
      renderSectionLines(box, blk.section_lines);
      return box;
    }
    if (blk.caveat) {
      box.appendChild(el('p', 'light-muted', blk.caveat));
      return box;
    }
    box.appendChild(el('p', 'light-muted', 'Summary section included in this Light Dashboard. Open full Run Results for granular event logs.'));
    return box;
  }

  function init() {
    var dataNode = document.getElementById('apexload-light-data');
    var app = document.getElementById('app');
    if (!dataNode || !app) return;
    var payload = JSON.parse(dataNode.textContent || '{}');
    while (app.firstChild) app.removeChild(app.firstChild);

    var header = el('header', 'light-header');
    var left = el('div', '');
    left.appendChild(el('div', 'light-eyebrow', 'APEX Load · ' + (payload.header_unit ? payload.header_unit + ' · ' : '') + 'Interactive Light Dashboard'));
    var titleRow = el('div', 'light-controls-row');
    titleRow.style.marginBottom = '0';
    titleRow.appendChild(el('h1', 'light-title', payload.test_name || payload.test_id || 'Run Report'));
    if (payload.verdict && payload.verdict.status) {
      titleRow.appendChild(makeBadge(payload.verdict.status, payload.verdict.failed ? 'fail' : (payload.verdict.conditional ? 'warn' : 'pass')));
    }
    left.appendChild(titleRow);

    if (payload.annotations && payload.annotations.title) {
      left.appendChild(el('p', 'light-muted', payload.annotations.title));
    }

    var meta = el('div', 'light-meta');
    meta.appendChild(el('span', '', 'Run ID: ' + (payload.test_id || '—')));
    if (payload.profile_label) meta.appendChild(el('span', '', 'Profile: ' + payload.profile_label));
    if (payload.started_at) meta.appendChild(el('span', '', 'Started: ' + payload.started_at));
    if (payload.duration_label) meta.appendChild(el('span', '', 'Duration: ' + payload.duration_label));
    if (payload.annotations && payload.annotations.prepared_by) meta.appendChild(el('span', '', 'Prepared by: ' + payload.annotations.prepared_by));
    left.appendChild(meta);
    header.appendChild(left);

    var actions = el('div', 'light-actions');
    var printBtn = el('button', 'light-btn', 'Print');
    printBtn.type = 'button';
    printBtn.addEventListener('click', function () { window.print(); });
    actions.appendChild(printBtn);

    var safeFullHref = safeReportHref(payload.full_report_url);
    if (safeFullHref) {
      var fullLink = el('a', 'light-btn light-btn-primary', 'Open Full Run Results in APEX Load →');
      fullLink.href = safeFullHref;
      fullLink.target = '_blank';
      fullLink.rel = 'noopener noreferrer';
      actions.appendChild(fullLink);
    }
    header.appendChild(actions);
    app.appendChild(header);

    var notice = el('div', 'light-notice');
    notice.appendChild(el('span', '', 'Self-contained Light Dashboard: shows Top 25 prioritized transactions, downsampled interval timeline, and top 20 error signatures without raw request logs.'));
    if (payload.not_captured && payload.not_captured.length) {
      notice.appendChild(el('span', 'light-muted', 'Not captured in this export: ' + payload.not_captured.join(', ')));
    }
    app.appendChild(notice);

    var tabs = payload.tabs || [];
    if (!tabs.length) {
      app.appendChild(el('p', 'light-muted', payload.preview_editable ? 'All sections have been removed from this preview.' : 'No sections were selected for this report.'));
      return;
    }

    var blockById = {};
    var blocks = payload.blocks || [];
    for (var bi = 0; bi < blocks.length; bi++) blockById[blocks[bi].id] = blocks[bi];

    var tablist = el('div', 'light-tabs');
    tablist.setAttribute('role', 'tablist');
    tablist.setAttribute('aria-label', 'Run results sections');

    var panelsHost = el('div', '');
    var activeTabId = tabs[0].id;
    var tabButtons = [];
    var tabPanels = [];

    function selectTab(nextId, moveFocus) {
      activeTabId = nextId;
      for (var i = 0; i < tabButtons.length; i++) {
        var active = tabButtons[i].id === activeTabId;
        tabButtons[i].btn.setAttribute('aria-selected', active ? 'true' : 'false');
        tabButtons[i].btn.tabIndex = active ? 0 : -1;
        tabPanels[i].panel.hidden = !active;
        if (active && moveFocus) tabButtons[i].btn.focus();
      }
    }

    for (var ti = 0; ti < tabs.length; ti++) {
      (function (tab, idx) {
        var btn = el('button', 'light-tab', '');
        btn.type = 'button';
        btn.id = 'light-tab-' + tab.id;
        btn.setAttribute('role', 'tab');
        btn.setAttribute('aria-controls', 'light-panel-' + tab.id);
        btn.setAttribute('aria-selected', idx === 0 ? 'true' : 'false');
        btn.tabIndex = idx === 0 ? 0 : -1;
        btn.appendChild(el('span', '', tab.label));
        if (tab.badge) {
          var bUpper = String(tab.badge).toUpperCase();
          var bTone = (bUpper === 'FAIL' || bUpper === 'FAILED' || bUpper === 'REGRESSED') ? 'fail' : ((bUpper === 'PASS' || bUpper === 'PASSED') ? 'pass' : ((bUpper === 'INCONCLUSIVE' || bUpper === 'CONDITIONAL PASS') ? 'warn' : 'neutral'));
          btn.appendChild(makeBadge(tab.badge, bTone));
        }

        btn.addEventListener('click', function () { selectTab(tab.id, false); });
        btn.addEventListener('keydown', function (ev) {
          var nextIdx = -1;
          if (ev.key === 'ArrowRight') nextIdx = (idx + 1) % tabs.length;
          else if (ev.key === 'ArrowLeft') nextIdx = (idx - 1 + tabs.length) % tabs.length;
          else if (ev.key === 'Home') nextIdx = 0;
          else if (ev.key === 'End') nextIdx = tabs.length - 1;
          if (nextIdx >= 0) {
            ev.preventDefault();
            selectTab(tabs[nextIdx].id, true);
          }
        });
        tablist.appendChild(btn);
        tabButtons.push({ id: tab.id, btn: btn });

        var panel = el('section', 'light-tabpanel');
        panel.id = 'light-panel-' + tab.id;
        panel.setAttribute('role', 'tabpanel');
        panel.setAttribute('aria-labelledby', btn.id);
        panel.hidden = idx !== 0;

        for (var bki = 0; bki < tab.block_ids.length; bki++) {
          var blk = blockById[tab.block_ids[bki]];
          if (!blk) continue;
          var card = el('article', 'light-card');
          card.setAttribute('data-block-id', blk.id);
          var cHead = el('div', 'light-card-header');
          cHead.appendChild(el('h2', 'light-card-title', blk.title));
          if (payload.preview_editable) {
            (function (blockRef) {
              var rmBtn = el('button', 'light-remove-btn', 'Remove section');
              rmBtn.type = 'button';
              rmBtn.setAttribute('data-block-id', blockRef.id);
              rmBtn.setAttribute('aria-label', 'Remove ' + blockRef.title);
              rmBtn.addEventListener('click', function () {
                rmBtn.disabled = true;
                rmBtn.textContent = 'Removing…';
                if (window.parent && window.parent !== window) {
                  window.parent.postMessage({ type: 'apexload:remove-block', blockId: blockRef.id }, '*');
                }
              });
              cHead.appendChild(rmBtn);
            })(blk);
          }
          card.appendChild(cHead);
          if (blk.note) card.appendChild(el('p', 'light-note', blk.note));
          if (blk.comment) card.appendChild(el('p', 'light-muted', 'Commentary: ' + blk.comment));
          card.appendChild(renderBlockBody(payload, blk));
          panel.appendChild(card);
        }
        panelsHost.appendChild(panel);
        tabPanels.push({ id: tab.id, panel: panel });
      })(tabs[ti], ti);
    }

    app.appendChild(tablist);
    app.appendChild(panelsHost);
  }

  window.addEventListener('message', function (ev) {
    if (!window.parent || window.parent === window || ev.source !== window.parent || !ev.data) return;
    if (ev.data.type === 'apexload:print') {
      window.print();
    } else if (ev.data.type === 'apexload:reset-remove-buttons') {
      var rmBtns = document.querySelectorAll('.light-remove-btn');
      for (var rbi = 0; rbi < rmBtns.length; rbi++) {
        rmBtns[rbi].disabled = false;
        rmBtns[rbi].textContent = 'Remove section';
      }
    }
  });

  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', init);
  } else {
    init();
  }
})();`
