import React, { useState, useEffect } from 'react';
import { useI18n } from '../services/i18n.jsx';
import { selfApi, getSelfAttachmentUrl } from '../services/selfApi.js';
import { ArrowLeftIcon, ArrowRightIcon, DownloadIcon, ChatIcon, PlusIcon } from './Icons.jsx';

export default function RecordsStage({
  entity,
  selectedId,
  onSelectId,
  onNavigateEntity,
  onOpenSR,
  onRaiseSR,
  onBackToChat
}) {
  const { t, resolveGridLabel, formatGridValue } = useI18n();
  const [listData, setListData] = useState(null);
  const [detailData, setDetailData] = useState(null);
  const [search, setSearch] = useState('');
  const [page, setPage] = useState(1);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState('');

  useEffect(() => {
    setSearch('');
    setPage(1);
  }, [entity]);

  useEffect(() => {
    if (!entity || selectedId) return;
    let cancelled = false;
    setBusy(true);
    setErr('');
    selfApi
      .listRecords(entity, { page, page_size: 15, search })
      .then((res) => {
        if (!cancelled) setListData(res);
      })
      .catch((e) => {
        if (!cancelled) setErr(e.message || t('common.error'));
      })
      .finally(() => {
        if (!cancelled) setBusy(false);
      });
    return () => {
      cancelled = true;
    };
  }, [entity, selectedId, page, search]);

  useEffect(() => {
    if (!entity || !selectedId) {
      setDetailData(null);
      return;
    }
    let cancelled = false;
    setBusy(true);
    setErr('');
    selfApi
      .getRecord(entity, selectedId)
      .then((res) => {
        if (!cancelled) setDetailData(res);
      })
      .catch((e) => {
        if (!cancelled) setErr(e.message || t('common.error'));
      })
      .finally(() => {
        if (!cancelled) setBusy(false);
      });
    return () => {
      cancelled = true;
    };
  }, [entity, selectedId]);

  if (!entity) return null;

  const entityLabel = resolveGridLabel(
    detailData?.i18nKey || listData?.i18nKey || `${entity}._label`,
    entity
  );

  // Detail Mode
  if (selectedId) {
    const rec = detailData?.record || {};
    const scalarEntries = Object.entries(rec).filter(
      ([k, v]) => !k.startsWith('_') && (v === null || typeof v !== 'object')
    );
    const refEntries = Object.entries(rec).filter(
      ([k, v]) => !k.startsWith('_') && v && typeof v === 'object' && !Array.isArray(v)
    );

    return (
      <div className="sc-stage-scroll">
        <div className="sc-stage-container">
          <div className="sc-card-header">
            <div style={{ display: 'flex', alignItems: 'center', gap: '0.45rem', flexWrap: 'wrap' }}>
              {onBackToChat && (
                <button type="button" className="sc-btn sc-btn-ghost sc-btn-sm" onClick={onBackToChat}>
                  <ArrowLeftIcon size={14} />
                  <ChatIcon size={14} />
                  <span>{t('nav.backToChat')}</span>
                </button>
              )}
              <button type="button" className="sc-btn sc-btn-ghost sc-btn-sm" onClick={() => onSelectId(null)}>
                <ArrowLeftIcon size={14} />
                <span>{t('records.backToList', { label: entityLabel })}</span>
              </button>
            </div>
            {detailData?.isTier1 && (
              <button
                type="button"
                className="sc-btn sc-btn-primary sc-btn-sm"
                onClick={() => onRaiseSR?.(entity, selectedId)}
              >
                <PlusIcon size={14} />
                <span>{t('records.raiseAboutThis')}</span>
              </button>
            )}
          </div>

          {err && <div className="sc-alert sc-alert-danger">{err}</div>}
          {busy && !detailData && <p className="sc-muted">{t('records.loading')}</p>}

          {detailData && (
            <>
              <div className="sc-card">
                <div className="sc-card-header">
                  <h2>{rec._displayLabel || `${entityLabel} #${selectedId}`}</h2>
                  <span className="sc-badge">{entityLabel}</span>
                </div>
                <div className="sc-kv-grid">
                  {scalarEntries.map(([k, v]) => (
                    <div key={k} className="sc-kv-item">
                      <span className="sc-kv-label">{resolveGridLabel(`${detailData.module}.${entity}.${k}`, k)}</span>
                      <span className="sc-kv-val">{formatGridValue(v)}</span>
                    </div>
                  ))}
                </div>
              </div>

              {refEntries.length > 0 && (
                <div className="sc-card">
                  <div className="sc-card-header">
                    <h3>{t('records.relatedItems')}</h3>
                  </div>
                  <div className="sc-kv-grid">
                    {refEntries.map(([k, v]) => (
                      <div key={k} className="sc-kv-item">
                        <span className="sc-kv-label">{resolveGridLabel(`${detailData.module}.${entity}.${k}`, k)}</span>
                        <span className="sc-kv-val">
                          {v._displayLabel || v.Name || v.PlanName || v.PolicyNumber || v.Code || `#${v.Id || ''}`}
                        </span>
                      </div>
                    ))}
                  </div>
                </div>
              )}

              {Array.isArray(detailData.childCollections) && detailData.childCollections.length > 0 && (
                <div className="sc-card">
                  <div className="sc-card-header">
                    <h3>{t('records.relatedItems')}</h3>
                  </div>
                  <div style={{ display: 'flex', gap: '0.5rem', flexWrap: 'wrap' }}>
                    {detailData.childCollections.map((ch) => (
                      <button
                        key={ch.entity}
                        type="button"
                        className="sc-btn sc-btn-sm"
                        onClick={() => onNavigateEntity?.(ch.entity)}
                      >
                        {resolveGridLabel(ch.i18nKey, ch.entity)}
                        <ArrowRightIcon size={13} />
                      </button>
                    ))}
                  </div>
                </div>
              )}

              {Array.isArray(detailData.attachments) && detailData.attachments.length > 0 && (
                <div className="sc-card">
                  <div className="sc-card-header">
                    <h3>{t('records.attachments')}</h3>
                  </div>
                  <div className="sc-form-stack">
                    {detailData.attachments.map((att) => (
                      <div key={att.Id} style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: '0.5rem' }}>
                        <span>{att.Name} <span className="sc-muted">({att.MimeType})</span></span>
                        <a
                          className="sc-icon-btn"
                          href={getSelfAttachmentUrl(att.Id, true)}
                          target="_blank"
                          rel="noreferrer"
                          title={t('records.download')}
                          aria-label={t('records.download')}
                        >
                          <DownloadIcon size={15} />
                        </a>
                      </div>
                    ))}
                  </div>
                </div>
              )}

              {Array.isArray(detailData.serviceRequests) && detailData.serviceRequests.length > 0 && (
                <div className="sc-card">
                  <div className="sc-card-header">
                    <h3>{t('records.serviceRequests')}</h3>
                  </div>
                  <div className="sc-form-stack">
                    {detailData.serviceRequests.map((sr) => (
                      <button
                        key={sr.Id}
                        type="button"
                        className="sc-rail-item"
                        onClick={() => onOpenSR?.(sr.Id)}
                      >
                        <span className="sc-rail-item-label">{sr.RequestNumber} · {sr.Title}</span>
                        <span className="sc-badge">{sr.Status}</span>
                      </button>
                    ))}
                  </div>
                </div>
              )}
            </>
          )}
        </div>
      </div>
    );
  }

  // List Mode
  const records = Array.isArray(listData?.records) ? listData.records : [];
  const rawCols = Array.isArray(listData?.columns) ? listData.columns : [];
  const cols = rawCols.filter((c) => c.field !== 'Id').slice(0, 6);
  const total = Number(listData?.total_records || 0);
  const pageSize = Number(listData?.page_size || 15);
  const totalPages = Math.max(1, Math.ceil(total / pageSize));

  return (
    <div className="sc-stage-scroll">
      <div className="sc-stage-container">
        <div className="sc-card-header">
          <div>
            {onBackToChat && (
              <div style={{ marginBottom: '0.4rem' }}>
                <button type="button" className="sc-btn sc-btn-ghost sc-btn-sm" onClick={onBackToChat} style={{ paddingLeft: 0 }}>
                  <ArrowLeftIcon size={14} />
                  <ChatIcon size={14} />
                  <span>{t('nav.backToChat')}</span>
                </button>
              </div>
            )}
            <h2 style={{ margin: 0 }}>{entityLabel}</h2>
            <span className="sc-muted">
              {t('records.totalCount', { count: total })}
              {listData?.tier === 'tier2' ? ` · ${t('records.readOnlyRef')}` : ''}
            </span>
          </div>
          <input
            type="search"
            value={search}
            onChange={(e) => { setSearch(e.target.value); setPage(1); }}
            placeholder={t('records.searchPlaceholder')}
            style={{ minHeight: 38, padding: '0.4rem 0.75rem', borderRadius: 10, border: '1px solid var(--border-color)', background: 'var(--bg-primary)' }}
          />
        </div>

        {err && <div className="sc-alert sc-alert-danger">{err}</div>}
        {busy && !listData && <p className="sc-muted">{t('records.loading')}</p>}

        {!busy && records.length === 0 ? (
          <div className="sc-card">
            <p className="sc-muted" style={{ margin: 0 }}>{t('records.noRecords')}</p>
          </div>
        ) : (
          <>
            <div className="sc-table-wrap">
              <table className="sc-table">
                <thead>
                  <tr>
                    {cols.map((c) => (
                      <th key={c.field}>{resolveGridLabel(c.i18nKey, c.field)}</th>
                    ))}
                  </tr>
                </thead>
                <tbody>
                  {records.map((r) => (
                    <tr key={r.Id} className="clickable" onClick={() => onSelectId(r.Id)}>
                      {cols.map((c) => (
                        <td key={c.field}>{formatGridValue(r[c.field], c)}</td>
                      ))}
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>

            <div className="sc-mobile-cards">
              {records.map((r) => (
                <div key={r.Id} className="sc-card" onClick={() => onSelectId(r.Id)} style={{ cursor: 'pointer', marginBottom: 0 }}>
                  <div style={{ fontWeight: 600, marginBottom: '0.5rem' }}>{r._displayLabel || `#${r.Id}`}</div>
                  <div className="sc-kv-grid">
                    {cols.slice(0, 4).map((c) => (
                      <div key={c.field} className="sc-kv-item">
                        <span className="sc-kv-label">{resolveGridLabel(c.i18nKey, c.field)}</span>
                        <span className="sc-kv-val">{formatGridValue(r[c.field], c)}</span>
                      </div>
                    ))}
                  </div>
                </div>
              ))}
            </div>

            {totalPages > 1 && (
              <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginTop: '1rem' }}>
                <button type="button" className="sc-btn sc-btn-sm" disabled={page <= 1} onClick={() => setPage((p) => p - 1)}>
                  <ArrowLeftIcon size={14} />
                  <span>{t('records.prev')}</span>
                </button>
                <span className="sc-muted">{t('records.pageOf', { page, total: totalPages })}</span>
                <button type="button" className="sc-btn sc-btn-sm" disabled={page >= totalPages} onClick={() => setPage((p) => p + 1)}>
                  <span>{t('records.next')}</span>
                  <ArrowRightIcon size={14} />
                </button>
              </div>
            )}
          </>
        )}
      </div>
    </div>
  );
}
