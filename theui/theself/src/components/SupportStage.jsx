import React, { useState, useEffect, useMemo } from 'react';
import { useI18n } from '../services/i18n.jsx';
import { selfApi, getSelfAttachmentUrl } from '../services/selfApi.js';
import { ArrowLeftIcon, ChatIcon, PaperclipIcon, DownloadIcon, SendIcon, PlusIcon } from './Icons.jsx';

function statusBadgeClass(status) {
  const s = String(status || '').toUpperCase();
  if (s === 'OPEN' || s === 'IN_PROGRESS') return 'sc-badge sc-badge-accent';
  if (s === 'RESOLVED' || s === 'CLOSED') return 'sc-badge sc-badge-success';
  if (s === 'CANCELLED') return 'sc-badge sc-badge-danger';
  return 'sc-badge sc-badge-warning';
}

function buildRefOptions(refRows, catNames, fallbackCodes, i18nPrefix, t) {
  const upperCats = catNames.map((c) => c.toUpperCase());
  const matched = (Array.isArray(refRows) ? refRows : [])
    .filter((r) => r && upperCats.includes(String(r.Category || '').toUpperCase()))
    .slice()
    .sort((a, b) => Number(a.DisplaySeq || 0) - Number(b.DisplaySeq || 0))
    .map((r) => ({ code: String(r.Code || ''), label: String(r.Label || r.Code || '') }))
    .filter((o) => o.code);

  if (matched.length > 0) return matched;
  return fallbackCodes.map((code) => ({
    code,
    label: t(`${i18nPrefix}.${code}`)
  }));
}

function stripEntityPackage(raw) {
  const s = String(raw || '').trim();
  const dot = s.lastIndexOf('.');
  return dot >= 0 ? s.slice(dot + 1) : s;
}

export default function SupportStage({
  me,
  selectedSrId,
  initialCompose,
  prelinkedTarget,
  onSelectSrId,
  onSrChanged,
  onBackToChat
}) {
  const { t, formatDate, resolveGridLabel } = useI18n();
  const [filter, setFilter] = useState('');
  const [items, setItems] = useState([]);
  const [detail, setDetail] = useState(null);
  const [lookups, setLookups] = useState({ categories: [], referenceData: [] });
  const [showCreate, setShowCreate] = useState(Boolean(initialCompose));
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState('');

  // Create form state
  const [title, setTitle] = useState('');
  const [description, setDescription] = useState('');
  const [kind, setKind] = useState('REQUEST');
  const [priority, setPriority] = useState('P3');
  const [severity, setSeverity] = useState('MEDIUM');
  const [categoryId, setCategoryId] = useState('');
  const [subCategoryId, setSubCategoryId] = useState('');
  const [linkedKey, setLinkedKey] = useState('');

  // Reply & upload state
  const [noteText, setNoteText] = useState('');
  const [uploading, setUploading] = useState(false);

  const selectables = Array.isArray(me?.selectables) ? me.selectables : [];

  const kindOptions = useMemo(
    () => buildRefOptions(lookups.referenceData, ['KIND', 'SR_KIND'], ['REQUEST', 'INQUIRY', 'INCIDENT', 'COMPLAINT'], 'support.kinds', t),
    [lookups.referenceData, t]
  );
  const priorityOptions = useMemo(
    () => buildRefOptions(lookups.referenceData, ['PRIORITY', 'SR_PRIORITY'], ['P1', 'P2', 'P3', 'P4'], 'support.priorities', t),
    [lookups.referenceData, t]
  );
  const severityOptions = useMemo(
    () => buildRefOptions(lookups.referenceData, ['SEVERITY', 'SR_SEVERITY'], ['CRITICAL', 'HIGH', 'MEDIUM', 'LOW'], 'support.severities', t),
    [lookups.referenceData, t]
  );

  const selectedCategory = useMemo(
    () => (Array.isArray(lookups.categories) ? lookups.categories.find((c) => String(c.Id) === String(categoryId)) : null),
    [lookups.categories, categoryId]
  );
  const subCategories = useMemo(
    () => (Array.isArray(selectedCategory?.SubCategories) ? selectedCategory.SubCategories : []),
    [selectedCategory]
  );

  const formatLinkedTarget = (sr) => {
    const cleanEnt = stripEntityPackage(sr?.EntityTypeName);
    if (!cleanEnt) return sr?.EntityId ? `#${sr.EntityId}` : '—';
    const rootMod = me?.root?.module || '';
    const entLabel = resolveGridLabel(
      rootMod ? `${rootMod}.${cleanEnt}._label` : `core.${cleanEnt}._label`,
      cleanEnt
    );
    const match = selectables.find(
      (s) => stripEntityPackage(s.entityType).toLowerCase() === cleanEnt.toLowerCase() && Number(s.entityId) === Number(sr?.EntityId)
    );
    if (match?.label) {
      return `${entLabel} · ${match.label}`;
    }
    return sr?.EntityId ? `${entLabel} #${sr.EntityId}` : entLabel;
  };

  useEffect(() => {
    if (initialCompose) setShowCreate(true);
  }, [initialCompose]);

  useEffect(() => {
    if (prelinkedTarget?.entity && prelinkedTarget?.id) {
      setLinkedKey(`${prelinkedTarget.entity}:${prelinkedTarget.id}`);
    } else if (me?.root?.entity && me?.root?.id) {
      setLinkedKey(`${me.root.entity}:${me.root.id}`);
    }
  }, [prelinkedTarget, me]);

  const loadList = () => {
    setBusy(true);
    setErr('');
    selfApi
      .listSR(filter)
      .then((res) => setItems(Array.isArray(res?.records) ? res.records : []))
      .catch((e) => setErr(e.message || t('common.error')))
      .finally(() => setBusy(false));
  };

  useEffect(() => {
    if (!selectedSrId && !showCreate) loadList();
  }, [filter, selectedSrId, showCreate]);

  useEffect(() => {
    if (showCreate) {
      selfApi
        .getLookups()
        .then((d) => setLookups(d || { categories: [], referenceData: [] }))
        .catch(() => {});
    }
  }, [showCreate]);

  useEffect(() => {
    if (kindOptions.length > 0 && !kindOptions.some((o) => o.code === kind)) {
      setKind(kindOptions[0].code);
    }
  }, [kindOptions, kind]);

  useEffect(() => {
    if (priorityOptions.length > 0 && !priorityOptions.some((o) => o.code === priority)) {
      setPriority(priorityOptions[0].code);
    }
  }, [priorityOptions, priority]);

  useEffect(() => {
    if (severityOptions.length > 0 && !severityOptions.some((o) => o.code === severity)) {
      setSeverity(severityOptions[0].code);
    }
  }, [severityOptions, severity]);

  const loadDetail = (id) => {
    setBusy(true);
    setErr('');
    selfApi
      .getSR(id)
      .then((res) => setDetail(res))
      .catch((e) => setErr(e.message || t('common.error')))
      .finally(() => setBusy(false));
  };

  useEffect(() => {
    if (selectedSrId) loadDetail(selectedSrId);
    else setDetail(null);
  }, [selectedSrId]);

  const handleCreate = async (e) => {
    e.preventDefault();
    if (!title.trim()) return;
    setBusy(true);
    setErr('');
    try {
      const [linkedEntityType, rawId] = String(linkedKey || '').split(':');
      const created = await selfApi.createSR({
        title: title.trim(),
        description: description.trim(),
        kind,
        priority,
        severity,
        categoryId: categoryId ? Number(categoryId) : 0,
        subCategoryId: subCategoryId ? Number(subCategoryId) : 0,
        linkedEntityType: linkedEntityType || '',
        linkedEntityId: rawId ? Number(rawId) : 0
      });
      setTitle('');
      setDescription('');
      setCategoryId('');
      setSubCategoryId('');
      setShowCreate(false);
      onSrChanged?.();
      if (created?.Id) onSelectSrId?.(created.Id);
      else loadList();
    } catch (error) {
      setErr(error.message || t('common.error'));
    } finally {
      setBusy(false);
    }
  };

  const handleAddNote = async (e) => {
    e.preventDefault();
    if (!noteText.trim() || !selectedSrId) return;
    setBusy(true);
    setErr('');
    try {
      await selfApi.addSRNote(selectedSrId, noteText.trim());
      setNoteText('');
      loadDetail(selectedSrId);
    } catch (error) {
      setErr(error.message || t('common.error'));
    } finally {
      setBusy(false);
    }
  };

  const handleFileChange = async (e) => {
    const file = e.target.files?.[0];
    if (!file || !selectedSrId) return;
    setUploading(true);
    setErr('');
    try {
      await selfApi.uploadSRAttachment(selectedSrId, file);
      loadDetail(selectedSrId);
    } catch (error) {
      setErr(error.message || t('common.error'));
    } finally {
      setUploading(false);
      e.target.value = '';
    }
  };

  // Detail View
  if (selectedSrId) {
    const st = String(detail?.Status || '').toUpperCase();
    const isClosed = st === 'CLOSED' || st === 'CANCELLED';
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
              <button type="button" className="sc-btn sc-btn-ghost sc-btn-sm" onClick={() => onSelectSrId?.(null)}>
                <ArrowLeftIcon size={14} />
                <span>{t('support.backToList')}</span>
              </button>
            </div>
          </div>
          {err && <div className="sc-alert sc-alert-danger">{err}</div>}
          {busy && !detail && <p className="sc-muted">{t('common.loading')}</p>}

          {detail && (
            <>
              <div className="sc-card">
                <div className="sc-card-header">
                  <div>
                    <div className="sc-muted" style={{ fontSize: '0.8rem' }}>{detail.RequestNumber}</div>
                    <h2>{detail.Title}</h2>
                  </div>
                  <div style={{ display: 'flex', gap: '0.4rem', flexWrap: 'wrap' }}>
                    <span className={statusBadgeClass(detail.Status)}>{detail.Status}</span>
                    <span className="sc-badge">{detail.Priority}</span>
                    <span className="sc-badge">{detail.Kind}</span>
                  </div>
                </div>
                {detail.Description && <p style={{ whiteSpace: 'pre-wrap' }}>{detail.Description}</p>}
                <div className="sc-kv-grid" style={{ marginTop: '0.85rem' }}>
                  <div className="sc-kv-item">
                    <span className="sc-kv-label">{t('support.relatedRecord')}</span>
                    <span className="sc-kv-val">{formatLinkedTarget(detail)}</span>
                  </div>
                  {detail.OpeningDate && (
                    <div className="sc-kv-item">
                      <span className="sc-kv-label">{resolveGridLabel('core.ServiceRequest.OpeningDate', 'OpeningDate')}</span>
                      <span className="sc-kv-val">{formatDate(detail.OpeningDate)}</span>
                    </div>
                  )}
                </div>
              </div>

              <div className="sc-card">
                <div className="sc-card-header">
                  <h3>{t('records.attachments')}</h3>
                  {!isClosed && (
                    <label className="sc-btn sc-btn-sm" style={{ cursor: 'pointer' }}>
                      <PaperclipIcon size={14} />
                      <span>{uploading ? t('support.uploading') : t('support.attachFile')}</span>
                      <input type="file" hidden disabled={uploading} onChange={handleFileChange} />
                    </label>
                  )}
                </div>
                {(!detail.Attachments || detail.Attachments.length === 0) ? (
                  <p className="sc-muted" style={{ margin: 0 }}>{t('common.none')}</p>
                ) : (
                  <div className="sc-form-stack">
                    {detail.Attachments.map((att) => (
                      <div key={att.Id} style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
                        <span>{att.Name}</span>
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
                )}
              </div>

              <div className="sc-card">
                <div className="sc-card-header">
                  <h3>{t('support.notesTitle')}</h3>
                </div>
                {(!detail.Notes || detail.Notes.length === 0) ? (
                  <p className="sc-muted">{t('support.noNotes')}</p>
                ) : (
                  <div className="sc-form-stack" style={{ marginBottom: '1rem' }}>
                    {detail.Notes.map((n) => (
                      <div key={n.Id} style={{ padding: '0.75rem', borderRadius: 10, background: 'var(--bg-primary)', border: '1px solid var(--border-subtle)' }}>
                        <div className="sc-muted" style={{ fontSize: '0.75rem', marginBottom: '0.3rem' }}>
                          {n.CreatedBy || ''} · {formatDate(n.CreatedAt, { year: 'numeric', month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' })}
                        </div>
                        <div style={{ whiteSpace: 'pre-wrap' }}>{n.NoteText}</div>
                      </div>
                    ))}
                  </div>
                )}

                {isClosed ? (
                  <div className="sc-alert sc-alert-warning" style={{ marginBottom: 0 }}>
                    {t('support.closedBanner', { status: detail.Status })}
                  </div>
                ) : (
                  <form onSubmit={handleAddNote} className="sc-reply-box">
                    <textarea
                      rows={2}
                      value={noteText}
                      onChange={(e) => setNoteText(e.target.value)}
                      placeholder={t('support.notePlaceholder')}
                      required
                    />
                    <button
                      type="submit"
                      className="sc-send-btn"
                      disabled={busy || !noteText.trim()}
                      title={t('support.sendReply')}
                      aria-label={t('support.sendReply')}
                    >
                      <SendIcon size={17} />
                    </button>
                  </form>
                )}
              </div>
            </>
          )}
        </div>
      </div>
    );
  }

  // Create Form
  if (showCreate) {
    return (
      <div className="sc-stage-scroll">
        <div className="sc-stage-container">
          <div className="sc-card-header">
            <div style={{ display: 'flex', alignItems: 'center', gap: '0.5rem', flexWrap: 'wrap' }}>
              {onBackToChat && (
                <button type="button" className="sc-btn sc-btn-ghost sc-btn-sm" onClick={onBackToChat}>
                  <ArrowLeftIcon size={14} />
                  <ChatIcon size={14} />
                  <span>{t('nav.backToChat')}</span>
                </button>
              )}
              <h2>{t('support.newRequest')}</h2>
            </div>
            <button type="button" className="sc-btn sc-btn-ghost sc-btn-sm" onClick={() => setShowCreate(false)}>
              {t('support.cancel')}
            </button>
          </div>
          {err && <div className="sc-alert sc-alert-danger">{err}</div>}
          <div className="sc-card">
            <form onSubmit={handleCreate} className="sc-form-stack">
              <div className="sc-field">
                <label htmlFor="sr-title">{t('support.subject')}</label>
                <input id="sr-title" type="text" value={title} onChange={(e) => setTitle(e.target.value)} required />
              </div>

              {selectables.length > 0 && (
                <div className="sc-field">
                  <label htmlFor="sr-linked">{t('support.relatedRecord')}</label>
                  <select id="sr-linked" value={linkedKey} onChange={(e) => setLinkedKey(e.target.value)}>
                    {selectables.map((item) => {
                      const val = `${item.entityType}:${item.entityId}`;
                      return (
                        <option key={val} value={val}>
                          {resolveGridLabel(item.i18nKey, item.entityType)}: {item.label}
                        </option>
                      );
                    })}
                  </select>
                </div>
              )}

              <div className="sc-form-grid">
                <div className="sc-field">
                  <label htmlFor="sr-kind">{t('support.kind')}</label>
                  <select id="sr-kind" value={kind} onChange={(e) => setKind(e.target.value)}>
                    {kindOptions.map((opt) => (
                      <option key={opt.code} value={opt.code}>{opt.label}</option>
                    ))}
                  </select>
                </div>
                <div className="sc-field">
                  <label htmlFor="sr-priority">{t('support.priority')}</label>
                  <select id="sr-priority" value={priority} onChange={(e) => setPriority(e.target.value)}>
                    {priorityOptions.map((opt) => (
                      <option key={opt.code} value={opt.code}>{opt.label}</option>
                    ))}
                  </select>
                </div>
                <div className="sc-field">
                  <label htmlFor="sr-sev">{t('support.severity')}</label>
                  <select id="sr-sev" value={severity} onChange={(e) => setSeverity(e.target.value)}>
                    {severityOptions.map((opt) => (
                      <option key={opt.code} value={opt.code}>{opt.label}</option>
                    ))}
                  </select>
                </div>
                {Array.isArray(lookups?.categories) && lookups.categories.length > 0 && (
                  <div className="sc-field">
                    <label htmlFor="sr-cat">{t('support.category')}</label>
                    <select
                      id="sr-cat"
                      value={categoryId}
                      onChange={(e) => {
                        setCategoryId(e.target.value);
                        setSubCategoryId('');
                      }}
                    >
                      <option value="">{t('common.none')}</option>
                      {lookups.categories.map((c) => (
                        <option key={c.Id} value={c.Id}>{c.Name || c.Code}</option>
                      ))}
                    </select>
                  </div>
                )}
                {subCategories.length > 0 && (
                  <div className="sc-field">
                    <label htmlFor="sr-subcat">{t('support.subCategory')}</label>
                    <select id="sr-subcat" value={subCategoryId} onChange={(e) => setSubCategoryId(e.target.value)}>
                      <option value="">{t('common.none')}</option>
                      {subCategories.map((sc) => (
                        <option key={sc.Id} value={sc.Id}>{sc.Name || sc.Code}</option>
                      ))}
                    </select>
                  </div>
                )}
              </div>

              <div className="sc-field">
                <label htmlFor="sr-desc">{t('support.description')}</label>
                <textarea
                  id="sr-desc"
                  value={description}
                  onChange={(e) => setDescription(e.target.value)}
                  placeholder={t('support.descriptionPlaceholder')}
                />
              </div>

              <div style={{ display: 'flex', justifyContent: 'flex-end', gap: '0.6rem' }}>
                <button type="button" className="sc-btn sc-btn-ghost" onClick={() => setShowCreate(false)}>
                  {t('support.cancel')}
                </button>
                <button type="submit" className="sc-btn sc-btn-primary" disabled={busy || !title.trim()}>
                  {busy ? t('support.submitting') : t('support.submitRequest')}
                </button>
              </div>
            </form>
          </div>
        </div>
      </div>
    );
  }

  // List View
  return (
    <div className="sc-stage-scroll">
      <div className="sc-stage-container">
        <div className="sc-card-header">
          <div>
            {onBackToChat && (
              <div style={{ marginBottom: '0.35rem' }}>
                <button type="button" className="sc-btn sc-btn-ghost sc-btn-sm" onClick={onBackToChat} style={{ paddingLeft: 0 }}>
                  <ArrowLeftIcon size={14} />
                  <ChatIcon size={14} />
                  <span>{t('nav.backToChat')}</span>
                </button>
              </div>
            )}
            <h2>{t('support.title')}</h2>
            <p className="sc-muted" style={{ margin: '0.2rem 0 0' }}>{t('support.subtitle')}</p>
          </div>
          <button type="button" className="sc-btn sc-btn-primary" onClick={() => setShowCreate(true)}>
            <PlusIcon size={15} />
            <span>{t('support.newRequest')}</span>
          </button>
        </div>

        <div style={{ display: 'flex', gap: '0.4rem', marginBottom: '1rem', flexWrap: 'wrap' }}>
          {[
            { id: '', label: t('support.filterAll') },
            { id: 'OPEN', label: t('support.filterOpen') },
            { id: 'RESOLVED', label: t('support.filterResolved') }
          ].map((f) => (
            <button
              key={f.id}
              type="button"
              className={`sc-theme-pill ${filter === f.id ? 'active' : ''}`}
              onClick={() => setFilter(f.id)}
            >
              {f.label}
            </button>
          ))}
        </div>

        {err && <div className="sc-alert sc-alert-danger">{err}</div>}
        {busy && items.length === 0 ? (
          <p className="sc-muted">{t('common.loading')}</p>
        ) : items.length === 0 ? (
          <div className="sc-card">
            <p className="sc-muted" style={{ margin: 0 }}>{t('support.noRequests')}</p>
          </div>
        ) : (
          <div className="sc-form-stack">
            {items.map((sr) => (
              <div
                key={sr.Id}
                className="sc-card"
                style={{ cursor: 'pointer', marginBottom: 0 }}
                onClick={() => onSelectSrId?.(sr.Id)}
              >
                <div className="sc-card-header" style={{ marginBottom: '0.35rem' }}>
                  <div>
                    <div className="sc-muted" style={{ fontSize: '0.78rem' }}>{sr.RequestNumber}</div>
                    <strong style={{ fontSize: '1rem' }}>{sr.Title}</strong>
                  </div>
                  <div style={{ display: 'flex', gap: '0.35rem', flexWrap: 'wrap' }}>
                    <span className={statusBadgeClass(sr.Status)}>{sr.Status}</span>
                    <span className="sc-badge">{sr.Priority}</span>
                  </div>
                </div>
                <div className="sc-muted" style={{ fontSize: '0.8rem' }}>
                  {formatLinkedTarget(sr)}
                  {sr.OpeningDate ? ` · ${formatDate(sr.OpeningDate)}` : ''}
                </div>
              </div>
            ))}
          </div>
        )}
      </div>
    </div>
  );
}
