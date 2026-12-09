import React, { useMemo, useState } from 'react';
import { useI18n } from '../../services/i18n.jsx';

const PALETTE = [
  '#2563eb', '#0ea5e9', '#10b981', '#f59e0b',
  '#ef4444', '#8b5cf6', '#ec4899', '#14b8a6',
];

function isNumericValue(v) {
  return typeof v === 'number' || (typeof v === 'string' && v.trim() !== '' && !Number.isNaN(Number(v)));
}

function toNumber(v) {
  const n = Number(v);
  return Number.isFinite(n) ? n : 0;
}

function formatNumber(v) {
  if (!isNumericValue(v)) return String(v ?? '');
  return new Intl.NumberFormat(undefined, { maximumFractionDigits: 2 }).format(toNumber(v));
}

function formatAxisTick(v) {
  const n = toNumber(v);
  const abs = Math.abs(n);
  if (abs === 0) return '0';
  if (abs >= 1e9) return `${(n / 1e9).toFixed(abs >= 1e10 ? 0 : 1).replace(/\.0$/, '')}B`;
  if (abs >= 1e6) return `${(n / 1e6).toFixed(abs >= 1e7 ? 0 : 1).replace(/\.0$/, '')}M`;
  if (abs >= 1e4) return `${(n / 1e3).toFixed(abs >= 1e5 ? 0 : 1).replace(/\.0$/, '')}K`;
  return new Intl.NumberFormat(undefined, { maximumFractionDigits: 2 }).format(n);
}

function humanizeCol(col) {
  return String(col || '')
    .replace(/_/g, ' ')
    .replace(/([a-z])([A-Z])/g, '$1 $2')
    .replace(/\b\w/g, (c) => c.toUpperCase())
    .trim();
}

/**
 * Computes clean, human-readable scale ticks covering [rawMin, rawMax].
 */
function computeNiceScale(rawMin, rawMax, targetTicks = 5) {
  let minVal = Number.isFinite(rawMin) ? rawMin : 0;
  let maxVal = Number.isFinite(rawMax) ? rawMax : 1;
  if (minVal > maxVal) [minVal, maxVal] = [maxVal, minVal];
  if (minVal === maxVal) {
    if (minVal === 0) {
      maxVal = 1;
    } else if (minVal > 0) {
      minVal = 0;
    } else {
      maxVal = 0;
    }
  }

  const range = maxVal - minVal;
  const roughStep = range / Math.max(2, targetTicks - 1);
  const mag = Math.pow(10, Math.floor(Math.log10(roughStep)));
  const norm = roughStep / mag;
  let niceNorm = 1;
  if (norm <= 1) niceNorm = 1;
  else if (norm <= 2) niceNorm = 2;
  else if (norm <= 2.5) niceNorm = 2.5;
  else if (norm <= 5) niceNorm = 5;
  else niceNorm = 10;

  const step = niceNorm * mag;
  const niceMin = Math.floor(minVal / step) * step;
  const niceMax = Math.ceil(maxVal / step) * step;

  const ticks = [];
  const count = Math.min(10, Math.round((niceMax - niceMin) / step));
  for (let i = 0; i <= count; i++) {
    const val = niceMin + i * step;
    ticks.push(Math.abs(val) < 1e-12 ? 0 : Number(val.toPrecision(12)));
  }

  return {
    min: niceMin,
    max: niceMax === niceMin ? niceMin + 1 : niceMax,
    ticks,
  };
}

function downloadCSV(columns, rows, filename) {
  const escape = (val) => {
    const s = val == null ? '' : String(val);
    return /[",\n]/.test(s) ? `"${s.replace(/"/g, '""')}"` : s;
  };
  const lines = [
    columns.map(escape).join(','),
    ...rows.map((r) => columns.map((c) => escape(r[c])).join(',')),
  ];
  const blob = new Blob([lines.join('\n')], { type: 'text/csv;charset=utf-8;' });
  const url = URL.createObjectURL(blob);
  const a = document.createElement('a');
  a.href = url;
  a.download = `${filename || 'olap_result'}.csv`;
  a.click();
  URL.revokeObjectURL(url);
}

/**
 * Shared SVG axes, gridlines, numeric scale ticks, and axis titles for all Cartesian charts.
 */
function CartesianAxes({
  width,
  height,
  pad,
  plotW,
  plotH,
  yScale,
  xScale = null,
  xTitle = '',
  yTitle = '',
}) {
  const ySpan = Math.max(yScale.max - yScale.min, 1e-9);
  const xSpan = xScale ? Math.max(xScale.max - xScale.min, 1e-9) : 1;

  return (
    <g className="olap-axes-layer">
      {/* Y-axis horizontal gridlines, ticks, and scale labels */}
      {yScale.ticks.map((tick, idx) => {
        const y = pad.top + plotH - ((tick - yScale.min) / ySpan) * plotH;
        const isBaseline = idx === 0;
        return (
          <g key={`yt-${idx}`}>
            {!isBaseline && (
              <line
                x1={pad.left}
                y1={y}
                x2={width - pad.right}
                y2={y}
                className="olap-grid-line"
              />
            )}
            <line
              x1={pad.left - 4}
              y1={y}
              x2={pad.left}
              y2={y}
              className="olap-axis-line"
            />
            <text
              x={pad.left - 8}
              y={y + 3.5}
              textAnchor="end"
              className="olap-axis-tick"
            >
              {formatAxisTick(tick)}
            </text>
          </g>
        );
      })}

      {/* Optional numeric X-axis vertical gridlines, ticks, and scale labels (e.g. scatter) */}
      {xScale && xScale.ticks.map((tick, idx) => {
        const x = pad.left + ((tick - xScale.min) / xSpan) * plotW;
        const isOrigin = idx === 0;
        return (
          <g key={`xt-${idx}`}>
            {!isOrigin && (
              <line
                x1={x}
                y1={pad.top}
                x2={x}
                y2={pad.top + plotH}
                className="olap-grid-line"
              />
            )}
            <line
              x1={x}
              y1={pad.top + plotH}
              x2={x}
              y2={pad.top + plotH + 4}
              className="olap-axis-line"
            />
            <text
              x={x}
              y={pad.top + plotH + 17}
              textAnchor="middle"
              className="olap-axis-tick"
            >
              {formatAxisTick(tick)}
            </text>
          </g>
        );
      })}

      {/* Primary X & Y axis lines */}
      <line x1={pad.left} y1={pad.top + plotH} x2={width - pad.right} y2={pad.top + plotH} className="olap-axis-line" />
      <line x1={pad.left} y1={pad.top} x2={pad.left} y2={pad.top + plotH} className="olap-axis-line" />

      {/* Y-axis title (rotated) */}
      {yTitle && (
        <text
          x={14}
          y={pad.top + plotH / 2}
          textAnchor="middle"
          transform={`rotate(-90 14 ${pad.top + plotH / 2})`}
          className="olap-axis-title"
        >
          {yTitle}
        </text>
      )}

      {/* X-axis title */}
      {xTitle && (
        <text
          x={pad.left + plotW / 2}
          y={height - 6}
          textAnchor="middle"
          className="olap-axis-title"
        >
          {xTitle}
        </text>
      )}
    </g>
  );
}

export default function OlapChartRenderer({ artifact }) {
  const { t, resolveGridLabel, formatGridValue } = useI18n();
  const [viewMode, setViewMode] = useState(
    artifact?.ui_representation === 'grid' ? 'grid' : 'chart'
  );
  const [showParams, setShowParams] = useState(false);

  const {
    columns = [],
    column_meta = [],
    rows = [],
    ui_representation = 'grid',
    ui_config = {},
    display = null,
    tool_name,
    applied_params,
    row_count,
    duration_ms,
  } = artifact || {};

  const colMetaMap = useMemo(() => {
    const map = new Map();
    if (Array.isArray(column_meta)) {
      column_meta.forEach((m) => {
        if (m && m.field) map.set(m.field, m);
      });
    }
    return map;
  }, [column_meta]);

  const getColLabel = (col) => {
    const meta = colMetaMap.get(col);
    if (meta?.i18n_key) {
      return resolveGridLabel(meta.i18n_key, col);
    }
    if (tool_name) {
      return resolveGridLabel(`olap.${String(tool_name).toLowerCase()}.${col}`, col);
    }
    return resolveGridLabel(col, col);
  };

  const formatCellVal = (col, val) => {
    const meta = colMetaMap.get(col);
    if (meta?.go_type) {
      return formatGridValue(val, meta.go_type);
    }
    return isNumericValue(val) ? formatNumber(val) : String(val ?? '');
  };

  const { labelCol, numericCols, xCol, yCol, gridCols } = useMemo(() => {
    if (!columns.length || !rows.length) {
      return { labelCol: '', numericCols: [], xCol: '', yCol: '', gridCols: columns };
    }
    if (display && (display.label_field || display.series_fields?.length || display.columns?.length)) {
      const dLabel = display.label_field || display.x_field || columns[0];
      const dSeries = Array.isArray(display.series_fields) && display.series_fields.length
        ? display.series_fields
        : (display.value_field ? [display.value_field] : columns.slice(1));
      return {
        labelCol: dLabel,
        numericCols: dSeries,
        xCol: display.x_field || dSeries[0] || dLabel,
        yCol: display.y_field || dSeries[1] || dSeries[0] || '',
        gridCols: Array.isArray(display.columns) && display.columns.length ? display.columns : columns,
      };
    }
    const isColNumeric = (col) => {
      const sample = rows.find((r) => r[col] !== null && r[col] !== undefined && r[col] !== '');
      return sample ? isNumericValue(sample[col]) : false;
    };
    const nums = columns.filter(isColNumeric);
    const nonNums = columns.filter((c) => !nums.includes(c));
    const preferredX = ui_config?.x && columns.includes(ui_config.x) ? ui_config.x : '';
    const preferredY = ui_config?.y && nums.includes(ui_config.y) ? ui_config.y : '';
    const orderedNums = preferredY
      ? [preferredY, ...nums.filter((c) => c !== preferredY)]
      : nums;
    const resolvedNums = orderedNums.length ? orderedNums : columns.slice(1);
    return {
      labelCol: preferredX || nonNums[0] || columns[0],
      numericCols: resolvedNums,
      xCol: resolvedNums[0] || '',
      yCol: resolvedNums[1] || resolvedNums[0] || '',
      gridCols: columns,
    };
  }, [columns, rows, ui_config, display]);

  if (!artifact || !rows.length) {
    return (
      <div className="olap-viz-card olap-viz-empty">
        {t('olap.noRowsReturned')} <strong>{tool_name}</strong>.
      </div>
    );
  }

  const normalizedRep = String(ui_representation || 'grid').toLowerCase();
  const effectiveMode =
    viewMode === 'grid' || normalizedRep === 'grid' || !numericCols.length
      ? 'grid'
      : normalizedRep;

  const isBarMode = effectiveMode === 'bar' || effectiveMode === 'stacked_bar' || effectiveMode === 'grouped_bar';
  const isLineMode = effectiveMode === 'line' || effectiveMode === 'multi_line' || effectiveMode === 'stacked_line' || effectiveMode === 'area';
  const isPieMode = effectiveMode === 'pie' || effectiveMode === 'donut';

  return (
    <div className="olap-viz-card">
      <div className="olap-viz-toolbar">
        <div className="olap-viz-meta">
          <span className="olap-badge">{tool_name}</span>
          {display?.title && <span className="olap-meta-text" style={{ fontWeight: 600 }}>{display.title}</span>}
          <span className="olap-meta-text">
            {row_count === 1 ? t('olap.rowCountSingle') : t('olap.rowsCount', { count: row_count })} • {duration_ms}ms
          </span>
        </div>
        <div className="olap-viz-actions">
          {normalizedRep !== 'grid' && (
            <button
              type="button"
              className="olap-btn-ghost"
              onClick={() => setViewMode((m) => (m === 'grid' ? 'chart' : 'grid'))}
              title={viewMode === 'grid' ? 'Switch to Chart View' : 'Switch to Table View'}
            >
              {viewMode === 'grid' ? (
                <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
                  <line x1="18" y1="20" x2="18" y2="10" />
                  <line x1="12" y1="20" x2="12" y2="4" />
                  <line x1="6" y1="20" x2="6" y2="14" />
                </svg>
              ) : (
                <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
                  <rect x="3" y="3" width="18" height="18" rx="2" />
                  <line x1="3" y1="9" x2="21" y2="9" />
                  <line x1="9" y1="21" x2="9" y2="9" />
                </svg>
              )}
              <span>{viewMode === 'grid' ? t('olap.chartBtn') : t('olap.tableBtn')}</span>
            </button>
          )}
          <button
            type="button"
            className="olap-btn-ghost"
            onClick={() => setShowParams((s) => !s)}
            title={t('olap.paramsBtn')}
          >
            <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
              <line x1="4" y1="21" x2="4" y2="14" />
              <line x1="4" y1="10" x2="4" y2="3" />
              <line x1="12" y1="21" x2="12" y2="12" />
              <line x1="12" y1="8" x2="12" y2="3" />
              <line x1="20" y1="21" x2="20" y2="16" />
              <line x1="20" y1="12" x2="20" y2="3" />
              <line x1="1" y1="14" x2="7" y2="14" />
              <line x1="9" y1="8" x2="15" y2="8" />
              <line x1="17" y1="16" x2="23" y2="16" />
            </svg>
            <span>{t('olap.paramsBtn')}</span>
          </button>
          <button
            type="button"
            className="olap-btn-ghost"
            onClick={() => downloadCSV(columns, rows, tool_name)}
            title={t('olap.csvBtn')}
          >
            <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
              <path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4" />
              <polyline points="7 10 12 15 17 10" />
              <line x1="12" y1="15" x2="12" y2="3" />
            </svg>
            <span>{t('olap.csvBtn')}</span>
          </button>
        </div>
      </div>

      {showParams && (
        <div className="olap-params-panel">
          <strong>{t('olap.appliedParams')}:</strong>{' '}
          <code>{JSON.stringify(applied_params || {})}</code>
        </div>
      )}

      <div className="olap-viz-body">
        {effectiveMode === 'grid' && <GridView columns={gridCols} rows={rows} getColLabel={getColLabel} formatCellVal={formatCellVal} />}
        {effectiveMode === 'kpi' && <KpiView columns={numericCols.length ? numericCols : gridCols} rows={rows} getColLabel={getColLabel} formatCellVal={formatCellVal} />}
        {isBarMode && (
          <BarChartView
            rows={rows}
            labelCol={labelCol}
            numericCols={effectiveMode === 'bar' ? [numericCols[0]] : numericCols}
            stacked={effectiveMode === 'stacked_bar'}
            getColLabel={getColLabel}
          />
        )}
        {isPieMode && (
          <PieChartView rows={rows} labelCol={labelCol} valueCol={numericCols[0]} getColLabel={getColLabel} />
        )}
        {isLineMode && (
          <LineChartView
            rows={rows}
            labelCol={labelCol}
            numericCols={effectiveMode === 'line' && numericCols.length === 1 ? numericCols : (effectiveMode === 'line' ? [numericCols[0]] : numericCols)}
            stacked={effectiveMode === 'stacked_line' || effectiveMode === 'area'}
            getColLabel={getColLabel}
          />
        )}
        {effectiveMode === 'scatter' && (
          <ScatterPlotView
            rows={rows}
            labelCol={labelCol}
            xCol={xCol}
            yCol={yCol}
            getColLabel={getColLabel}
          />
        )}
      </div>
    </div>
  );
}

function GridView({ columns, rows, getColLabel = humanizeCol, formatCellVal }) {
  return (
    <div className="olap-table-wrap">
      <table className="olap-table">
        <thead>
          <tr>
            {columns.map((col) => (
              <th key={col}>{getColLabel(col)}</th>
            ))}
          </tr>
        </thead>
        <tbody>
          {rows.map((r, idx) => (
            <tr key={idx}>
              {columns.map((col) => (
                <td key={col}>
                  {formatCellVal ? formatCellVal(col, r[col]) : (isNumericValue(r[col]) ? formatNumber(r[col]) : String(r[col] ?? ''))}
                </td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

function KpiView({ columns, rows, getColLabel = humanizeCol, formatCellVal }) {
  const first = rows[0] || {};
  return (
    <div className="olap-kpi-grid">
      {columns.map((col) => (
        <div key={col} className="olap-kpi-tile">
          <div className="olap-kpi-label">{getColLabel(col)}</div>
          <div className="olap-kpi-value">{formatCellVal ? formatCellVal(col, first[col]) : formatNumber(first[col])}</div>
        </div>
      ))}
    </div>
  );
}

function BarChartView({ rows, labelCol, numericCols, stacked, getColLabel = humanizeCol }) {
  const width = 660;
  const height = 280;
  const pad = { top: 20, right: 20, bottom: 56, left: 78 };
  const plotW = width - pad.left - pad.right;
  const plotH = height - pad.top - pad.bottom;

  const totals = rows.map((r) =>
    stacked
      ? numericCols.reduce((sum, c) => sum + Math.max(0, toNumber(r[c])), 0)
      : Math.max(...numericCols.map((c) => Math.max(0, toNumber(r[c]))))
  );
  const yScale = computeNiceScale(0, Math.max(...totals, 1), 5);
  const ySpan = Math.max(yScale.max - yScale.min, 1);

  const barSlot = plotW / rows.length;
  const groupW = Math.max(12, Math.min(54, barSlot * 0.7));
  const seriesCount = Math.max(1, numericCols.length);
  const singleBarW = stacked ? groupW : Math.max(6, (groupW - (seriesCount - 1) * 3) / seriesCount);
  const labelStep = Math.max(1, Math.ceil(rows.length / 10));
  const yTitle = numericCols.length === 1 ? getColLabel(numericCols[0]) : 'Value';

  return (
    <div>
      <svg viewBox={`0 0 ${width} ${height}`} className="olap-svg">
        <CartesianAxes
          width={width}
          height={height}
          pad={pad}
          plotW={plotW}
          plotH={plotH}
          yScale={yScale}
          xTitle={getColLabel(labelCol)}
          yTitle={yTitle}
        />
        {rows.map((r, i) => {
          const groupX = pad.left + i * barSlot + (barSlot - groupW) / 2;
          let accH = 0;
          return (
            <g key={i}>
              {numericCols.map((col, ci) => {
                const v = Math.max(0, toNumber(r[col]));
                const h = ((v - yScale.min) / ySpan) * plotH;
                const y = pad.top + plotH - accH - h;
                const x = stacked ? groupX : groupX + ci * (singleBarW + 3);
                if (stacked) accH += h;
                return (
                  <rect
                    key={col}
                    x={x}
                    y={y}
                    width={singleBarW}
                    height={Math.max(0, h)}
                    rx="3"
                    fill={PALETTE[ci % PALETTE.length]}
                  >
                    <title>{`${r[labelCol]} • ${getColLabel(col)}: ${formatNumber(v)}`}</title>
                  </rect>
                );
              })}
              {i % labelStep === 0 && (
                <text
                  x={groupX + groupW / 2}
                  y={pad.top + plotH + 17}
                  textAnchor="middle"
                  className="olap-axis-tick"
                >
                  <title>{String(r[labelCol] ?? '')}</title>
                  {String(r[labelCol] ?? '').slice(0, 14)}
                </text>
              )}
            </g>
          );
        })}
      </svg>
      <div className="olap-legend">
        {numericCols.map((col, ci) => (
          <span key={col} className="olap-legend-item">
            <span className={`olap-swatch olap-swatch-${ci % 8}`} />
            {getColLabel(col)}
          </span>
        ))}
      </div>
    </div>
  );
}

function PieChartView({ rows, labelCol, valueCol, getColLabel = humanizeCol }) {
  const sliced = rows.slice(0, 12);
  const total = sliced.reduce((s, r) => s + Math.max(0, toNumber(r[valueCol])), 0) || 1;
  let cumulative = 0;
  const cx = 115;
  const cy = 115;
  const radius = 92;

  return (
    <div className="olap-pie-wrap">
      <svg viewBox="0 0 230 230" width="220" height="220">
        {sliced.map((r, i) => {
          const val = Math.max(0, toNumber(r[valueCol]));
          if (val <= 0) return null;
          const pct = (val / total) * 100;
          if (val / total >= 0.9999) {
            return (
              <g key={i}>
                <circle cx={cx} cy={cy} r={radius} fill={PALETTE[i % PALETTE.length]}>
                  <title>{`${r[labelCol]}: ${formatNumber(val)} (100.0%)`}</title>
                </circle>
                <text x={cx} y={cy + 4} textAnchor="middle" fontSize="12" fontWeight="700" fill="#ffffff">
                  100%
                </text>
              </g>
            );
          }
          const startAngle = (cumulative / total) * 2 * Math.PI - Math.PI / 2;
          cumulative += val;
          const endAngle = (cumulative / total) * 2 * Math.PI - Math.PI / 2;
          const midAngle = (startAngle + endAngle) / 2;
          const x1 = cx + radius * Math.cos(startAngle);
          const y1 = cy + radius * Math.sin(startAngle);
          const x2 = cx + radius * Math.cos(endAngle);
          const y2 = cy + radius * Math.sin(endAngle);
          const largeArc = endAngle - startAngle > Math.PI ? 1 : 0;
          const d = `M ${cx} ${cy} L ${x1} ${y1} A ${radius} ${radius} 0 ${largeArc} 1 ${x2} ${y2} Z`;
          const lx = cx + radius * 0.62 * Math.cos(midAngle);
          const ly = cy + radius * 0.62 * Math.sin(midAngle);
          return (
            <g key={i}>
              <path d={d} fill={PALETTE[i % PALETTE.length]}>
                <title>{`${r[labelCol]}: ${formatNumber(val)} (${pct.toFixed(1)}%)`}</title>
              </path>
              {pct >= 7 && (
                <text x={lx} y={ly + 3.5} textAnchor="middle" fontSize="10.5" fontWeight="700" fill="#ffffff" pointerEvents="none">
                  {`${Math.round(pct)}%`}
                </text>
              )}
            </g>
          );
        })}
      </svg>
      <div className="olap-pie-legend">
        <div className="olap-meta-text" style={{ width: '100%', fontWeight: 700, marginBottom: '2px' }}>
          {getColLabel(valueCol)} • Total: {formatNumber(total)}
        </div>
        {sliced.map((r, i) => {
          const val = Math.max(0, toNumber(r[valueCol]));
          const pct = ((val / total) * 100).toFixed(1);
          return (
            <div key={i} className="olap-legend-item">
              <span className={`olap-swatch olap-swatch-${i % 8}`} />
              <span>
                {String(r[labelCol] ?? '')}: <strong>{formatNumber(val)}</strong>{' '}
                <span className="olap-meta-text">({pct}%)</span>
              </span>
            </div>
          );
        })}
      </div>
    </div>
  );
}

function LineChartView({ rows, labelCol, numericCols, stacked = false, getColLabel = humanizeCol }) {
  const width = 660;
  const height = 270;
  const pad = { top: 20, right: 20, bottom: 54, left: 78 };
  const plotW = width - pad.left - pad.right;
  const plotH = height - pad.top - pad.bottom;

  // Build series values (cumulative when stacked)
  const seriesValues = numericCols.map((col, ci) =>
    rows.map((r, ri) => {
      const raw = toNumber(r[col]);
      if (!stacked) return { raw, yVal: raw };
      let acc = 0;
      for (let k = 0; k <= ci; k++) {
        acc += Math.max(0, toNumber(rows[ri][numericCols[k]]));
      }
      return { raw, yVal: acc };
    })
  );

  const allY = seriesValues.flatMap((s) => s.map((p) => p.yVal));
  const rawMin = stacked ? 0 : Math.min(0, ...allY);
  const rawMax = Math.max(...allY, rawMin + 1);
  const yScale = computeNiceScale(rawMin, rawMax, 5);
  const ySpan = Math.max(yScale.max - yScale.min, 1);
  const labelStep = Math.max(1, Math.ceil(rows.length / 10));
  const yTitle = numericCols.length === 1 ? getColLabel(numericCols[0]) : 'Value';

  const getX = (i) => pad.left + (rows.length === 1 ? plotW / 2 : (i / (rows.length - 1)) * plotW);
  const getY = (val) => pad.top + plotH - ((val - yScale.min) / ySpan) * plotH;

  return (
    <div>
      <svg viewBox={`0 0 ${width} ${height}`} className="olap-svg">
        <CartesianAxes
          width={width}
          height={height}
          pad={pad}
          plotW={plotW}
          plotH={plotH}
          yScale={yScale}
          xTitle={getColLabel(labelCol)}
          yTitle={yTitle}
        />

        {/* Render stacked areas from top series down so lower series stay cleanly visible */}
        {stacked && [...numericCols].reverse().map((col, revIdx) => {
          const ci = numericCols.length - 1 - revIdx;
          const pts = seriesValues[ci].map((p, i) => `${getX(i)},${getY(p.yVal)}`);
          const baselineY = pad.top + plotH;
          const areaPts = `${getX(0)},${baselineY} ${pts.join(' ')} ${getX(rows.length - 1)},${baselineY}`;
          return (
            <polygon
              key={`area-${col}`}
              points={areaPts}
              fill={PALETTE[ci % PALETTE.length]}
              fillOpacity="0.16"
            />
          );
        })}

        {numericCols.map((col, ci) => {
          const pts = seriesValues[ci].map((p, i) => ({
            x: getX(i),
            y: getY(p.yVal),
            label: rows[i][labelCol],
            raw: p.raw,
          }));
          const polyline = pts.map((p) => `${p.x},${p.y}`).join(' ');
          const color = PALETTE[ci % PALETTE.length];
          return (
            <g key={col}>
              <polyline fill="none" stroke={color} strokeWidth="2.5" points={polyline} />
              {pts.map((p, i) => (
                <circle key={i} cx={p.x} cy={p.y} r="3.8" fill={color}>
                  <title>{`${p.label} • ${getColLabel(col)}: ${formatNumber(p.raw)}`}</title>
                </circle>
              ))}
            </g>
          );
        })}

        {/* X-axis category / date labels */}
        {rows.map((r, i) => (
          i % labelStep === 0 ? (
            <text
              key={`xl-${i}`}
              x={getX(i)}
              y={pad.top + plotH + 17}
              textAnchor="middle"
              className="olap-axis-tick"
            >
              <title>{String(r[labelCol] ?? '')}</title>
              {String(r[labelCol] ?? '').slice(0, 12)}
            </text>
          ) : null
        ))}
      </svg>
      <div className="olap-legend">
        {numericCols.map((col, ci) => (
          <span key={col} className="olap-legend-item">
            <span className={`olap-swatch olap-swatch-${ci % 8}`} />
            {getColLabel(col)}
          </span>
        ))}
      </div>
    </div>
  );
}

function ScatterPlotView({ rows, xCol, yCol, labelCol, getColLabel = humanizeCol }) {
  const width = 660;
  const height = 270;
  const pad = { top: 20, right: 24, bottom: 52, left: 78 };
  const plotW = width - pad.left - pad.right;
  const plotH = height - pad.top - pad.bottom;

  const xVals = rows.map((r) => toNumber(r[xCol]));
  const yVals = rows.map((r) => toNumber(r[yCol]));
  const xScale = computeNiceScale(Math.min(0, ...xVals), Math.max(...xVals, 1), 5);
  const yScale = computeNiceScale(Math.min(0, ...yVals), Math.max(...yVals, 1), 5);
  const xSpan = Math.max(xScale.max - xScale.min, 1);
  const ySpan = Math.max(yScale.max - yScale.min, 1);

  return (
    <div>
      <svg viewBox={`0 0 ${width} ${height}`} className="olap-svg">
        <CartesianAxes
          width={width}
          height={height}
          pad={pad}
          plotW={plotW}
          plotH={plotH}
          xScale={xScale}
          yScale={yScale}
          xTitle={getColLabel(xCol)}
          yTitle={getColLabel(yCol)}
        />
        {rows.map((r, i) => {
          const xv = toNumber(r[xCol]);
          const yv = toNumber(r[yCol]);
          const cx = pad.left + ((xv - xScale.min) / xSpan) * plotW;
          const cy = pad.top + plotH - ((yv - yScale.min) / ySpan) * plotH;
          return (
            <circle key={i} cx={cx} cy={cy} r="5" fill={PALETTE[0]} fillOpacity="0.82">
              <title>{`${r[labelCol] ? `${r[labelCol]} • ` : ''}${getColLabel(xCol)}: ${formatNumber(xv)}, ${getColLabel(yCol)}: ${formatNumber(yv)}`}</title>
            </circle>
          );
        })}
      </svg>
    </div>
  );
}
