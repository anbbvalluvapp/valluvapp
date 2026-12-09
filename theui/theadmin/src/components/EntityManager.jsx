import React, { useState, useEffect, useCallback, useRef } from 'react';
import { adminCoreRequest, adminModuleRequest, adminSetAccountPassword, extractRecords } from '../api.js';
import { LOOKUP_CONFIGS } from '../entities.js';
import { useI18n } from '../services/i18n.jsx';
import EntitySearchPicker from './EntitySearchPicker.jsx';
import { GroupMembersModal, RoleAssignmentsModal } from './RelationModals.jsx';
import PasswordInput from './PasswordInput.jsx';

const PAGE_SIZE = 50;

function toInputDate(val) {
  if (!val || typeof val !== 'string') return '';
  return val.length >= 10 ? val.slice(0, 10) : val;
}

function renderStatusBadge(status) {
  const s = String(status || '').trim();
  if (!s) return '';
  return <span className={`adm-status adm-status-${s.toLowerCase()}`}>{s}</span>;
}

export default function EntityManager({ mnemonic, entity, authMode = 'local' }) {
  const { t } = useI18n();
  const tRef = useRef(t);
  tRef.current = t;
  const entityLabel = t(entity.labelKey);
  const [rows, setRows] = useState([]);
  const [page, setPage] = useState(1);
  const [pageMeta, setPageMeta] = useState({
    page: 1,
    pageSize: PAGE_SIZE,
    totalRecords: 0,
    totalPages: 1,
    startRecord: 0,
    endRecord: 0,
    hasPrev: false,
    hasNext: false
  });
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');
  const [notice, setNotice] = useState('');
  const [filter, setFilter] = useState('');
  const [statusFilter, setStatusFilter] = useState('');
  const [viewing, setViewing] = useState(null);
  const [editing, setEditing] = useState(null);
  const [formState, setFormState] = useState({});
  const [initUserPwd, setInitUserPwd] = useState('');
  const [saving, setSaving] = useState(false);
  const [pwdTarget, setPwdTarget] = useState(null);
  const [newUserPwd, setNewUserPwd] = useState('');
  const [membersGroup, setMembersGroup] = useState(null);
  const [assignModal, setAssignModal] = useState(null);

  const modName = entity.module || 'core';

  const loadRows = useCallback(async (targetPage = 1, activeStatus = '') => {
    setLoading(true);
    setError('');
    try {
      const qs = new URLSearchParams();
      if (entity.depth != null) qs.set('depth', String(entity.depth));
      qs.set('page', String(targetPage));
      qs.set('page_size', String(PAGE_SIZE));
      const basePath = activeStatus ? `${entity.path}/Status=${encodeURIComponent(activeStatus)}` : entity.path;
      const data = await adminModuleRequest(mnemonic, modName, `${basePath}?${qs.toString()}`);
      const recs = extractRecords(data);
      setRows(recs);
      const paged = (data && typeof data === 'object' && data.total_records !== undefined)
        ? data
        : (data?.data && typeof data.data === 'object' && data.data.total_records !== undefined ? data.data : null);
      if (paged) {
        const totalRecords = Number(paged.total_records) || 0;
        const totalPages = Math.max(1, Number(paged.total_pages) || Math.ceil(totalRecords / PAGE_SIZE));
        const curPage = Math.min(Math.max(1, Number(paged.page) || targetPage), totalPages);
        setPageMeta({
          page: curPage,
          pageSize: Number(paged.page_size) || PAGE_SIZE,
          totalRecords,
          totalPages,
          startRecord: paged.start_record !== undefined ? Number(paged.start_record) : (recs.length > 0 ? (curPage - 1) * PAGE_SIZE + 1 : 0),
          endRecord: paged.end_record !== undefined ? Number(paged.end_record) : (curPage - 1) * PAGE_SIZE + recs.length,
          hasPrev: Boolean(paged.has_prev ?? curPage > 1),
          hasNext: Boolean(paged.has_next ?? curPage < totalPages)
        });
      } else {
        setPageMeta({
          page: 1,
          pageSize: PAGE_SIZE,
          totalRecords: recs.length,
          totalPages: 1,
          startRecord: recs.length > 0 ? 1 : 0,
          endRecord: recs.length,
          hasPrev: false,
          hasNext: false
        });
      }
    } catch (err) {
      setError(err.message || tRef.current('entity.failedLoad'));
    } finally {
      setLoading(false);
    }
  }, [mnemonic, entity, modName]);

  useEffect(() => {
    setPage(1);
    setFilter('');
    setStatusFilter('');
    setViewing(null);
    setNotice('');
    loadRows(1, '');
  }, [loadRows]);

  const goToPage = (nextPage) => {
    setFilter('');
    setPage(nextPage);
    loadRows(nextPage, statusFilter);
  };

  const handleStatusFilterChange = (nextStatus) => {
    setStatusFilter(nextStatus);
    setPage(1);
    loadRows(1, nextStatus);
  };

  const openCreate = () => {
    const initial = {};
    entity.fields.forEach((f) => {
      if (f.type === 'rel_search') {
        initial[f.name] = null;
      } else {
        initial[f.name] = f.type === 'select' && f.options?.length ? f.options[0] : '';
      }
    });
    setFormState(initial);
    setInitUserPwd('');
    setEditing({ isNew: true });
    setError('');
  };

  const openEdit = (row) => {
    const initial = {};
    entity.fields.forEach((f) => {
      if (f.type === 'rel_search') {
        const relObj = row[f.relField];
        if (relObj?.Id) {
          const cfg = LOOKUP_CONFIGS[f.lookup];
          initial[f.name] = {
            Id: relObj.Id,
            label: cfg ? cfg.formatLabel(relObj) : `#${relObj.Id}`,
            raw: relObj
          };
        } else {
          initial[f.name] = null;
        }
      } else if (f.type === 'rel_id') {
        initial[f.name] = row[f.relField]?.Id ? String(row[f.relField].Id) : '';
      } else if (f.type === 'date') {
        initial[f.name] = toInputDate(row[f.name]);
      } else {
        initial[f.name] = row[f.name] ?? '';
      }
    });
    setFormState(initial);
    setEditing({ isNew: false, id: row.Id });
    setError('');
  };

  const handleSave = async (e) => {
    e.preventDefault();
    for (const f of entity.fields) {
      if (f.type === 'rel_search' && f.required && !formState[f.name]?.Id) {
        setError(t('entity.requiredError', { label: t(f.labelKey) }));
        return;
      }
    }
    setSaving(true);
    setError('');
    setNotice('');
    try {
      const payload = {};
      if (!editing.isNew && editing.id) {
        payload.Id = editing.id;
      }
      entity.fields.forEach((f) => {
        const raw = formState[f.name];
        if (raw === '' || raw === undefined || raw === null) return;
        if (f.type === 'rel_search') {
          if (raw?.Id) {
            payload[f.relField] = { Id: Number(raw.Id) };
          }
        } else if (f.type === 'rel_id') {
          const idNum = parseInt(raw, 10);
          if (!Number.isNaN(idNum) && idNum > 0) {
            payload[f.relField] = { Id: idNum };
          }
        } else if (f.type === 'number') {
          const n = Number(raw);
          if (!Number.isNaN(n)) payload[f.name] = n;
        } else if (f.type === 'date') {
          payload[f.name] = `${raw}T00:00:00Z`;
        } else {
          payload[f.name] = raw;
        }
      });

      const requiresInitPwd = Boolean(entity.allowPasswordSet && editing.isNew && (entity.alwaysRequireInitPassword || authMode !== 'oidc'));
      if (requiresInitPwd) {
        if (initUserPwd.length < 8) {
          setError(t('entity.initPwdMinError'));
          setSaving(false);
          return;
        }
        payload.Passwords = [{ Password: initUserPwd }];
      }

      const targetPath = editing.isNew ? entity.path : `${entity.path}/${editing.id}`;
      await adminModuleRequest(mnemonic, modName, targetPath, { method: 'POST', body: payload });
      setEditing(null);
      setInitUserPwd('');
      setNotice(t('entity.savedNotice', { entity: entityLabel }));
      await loadRows(page, statusFilter);
    } catch (err) {
      setError(err.message || t('entity.saveFailed'));
    } finally {
      setSaving(false);
    }
  };

  const handleDelete = async (row) => {
    if (!window.confirm(t('entity.confirmDeactivate', { entity: entityLabel, id: row.Id }))) return;
    setError('');
    setNotice('');
    try {
      await adminCoreRequest(mnemonic, `${entity.path}/${row.Id}`, { method: 'DELETE' });
      setNotice(t('entity.deactivatedNotice', { id: row.Id }));
      await loadRows(page);
    } catch (err) {
      setError(err.message || t('entity.deleteFailed'));
    }
  };

  const pwdLabel = pwdTarget ? (pwdTarget[entity.passwordLabelField || 'UserId'] || pwdTarget.UserId || pwdTarget.LoginId || `#${pwdTarget.Id}`) : '';

  const handleSetUserPassword = async (e) => {
    e.preventDefault();
    if (!pwdTarget || newUserPwd.length < 8) {
      setError(t('entity.pwdMinError'));
      return;
    }
    setSaving(true);
    setError('');
    try {
      await adminSetAccountPassword(mnemonic, {
        targetType: entity.passwordTargetType || 'user',
        id: pwdTarget.Id,
        newPassword: newUserPwd
      });
      setNotice(t('entity.pwdSetNotice', { userId: pwdLabel }));
      setPwdTarget(null);
      setNewUserPwd('');
    } catch (err) {
      setError(err.message || t('entity.pwdSetFailed'));
    } finally {
      setSaving(false);
    }
  };

  const filtered = rows.filter((r) => {
    if (!filter.trim()) return true;
    const q = filter.toLowerCase();
    return JSON.stringify(r).toLowerCase().includes(q);
  });

  return (
    <div>
      <div className="adm-toolbar">
        <h2>{entityLabel} ({pageMeta.totalRecords})</h2>
        <div className="adm-toolbar-actions">
          {Array.isArray(entity.statusFilterOptions) && entity.statusFilterOptions.length > 0 && (
            <select
              className="adm-select"
              style={{ width: 'auto', minWidth: 150 }}
              aria-label={t('common.filterByStatus')}
              value={statusFilter}
              onChange={(e) => handleStatusFilterChange(e.target.value)}
            >
              <option value="">{t('common.allStatuses')}</option>
              {entity.statusFilterOptions.map((st) => (
                <option key={st} value={st}>{st}</option>
              ))}
            </select>
          )}
          <input
            type="text"
            className="adm-search"
            placeholder={t('entity.filterPlaceholder', { count: rows.length })}
            value={filter}
            onChange={(e) => setFilter(e.target.value)}
          />
          <button type="button" className="adm-btn adm-btn-secondary" onClick={() => loadRows(page, statusFilter)} disabled={loading}>
            {t('common.refresh')}
          </button>
          {!entity.readOnly && (
            <button type="button" className="adm-btn" onClick={openCreate}>
              {t('common.new')}
            </button>
          )}
        </div>
      </div>

      {notice && <div className="adm-alert adm-alert-success">{notice}</div>}
      {error && <div className="adm-alert adm-alert-danger">{error}</div>}

      <div className="adm-card">
        {loading ? (
          <div className="adm-empty">{t('entity.loading', { entity: entityLabel })}</div>
        ) : filtered.length === 0 ? (
          <div className="adm-empty">{t('entity.empty')}</div>
        ) : (
          <table className="adm-table">
            <thead>
              <tr>
                {entity.columns.map((col) => (
                  <th key={col.key}>{t(col.labelKey)}</th>
                ))}
                <th style={{ textAlign: 'right' }}>{t('common.actions')}</th>
              </tr>
            </thead>
            <tbody>
              {filtered.map((row) => (
                <tr key={row.Id}>
                  {entity.columns.map((col) => (
                    <td key={col.key}>
                      {col.isStatusBadge
                        ? renderStatusBadge(row[col.key])
                        : (col.render ? col.render(row) : (row[col.key] ?? ''))}
                    </td>
                  ))}
                  <td>
                    <div className="adm-row-actions">
                      {entity.readOnly ? (
                        <button type="button" className="adm-btn adm-btn-secondary adm-btn-sm" onClick={() => setViewing(row)}>
                          {t('common.view')}
                        </button>
                      ) : (
                        <>
                          {entity.allowRoleAssignments && (
                            <button
                              type="button"
                              className="adm-btn adm-btn-secondary adm-btn-sm"
                              onClick={() => setAssignModal({ mode: 'user', target: row })}
                            >
                              {t('entity.rolesBtn')}
                            </button>
                          )}
                          {entity.allowUserAssignments && (
                            <button
                              type="button"
                              className="adm-btn adm-btn-secondary adm-btn-sm"
                              onClick={() => setAssignModal({ mode: 'role', target: row })}
                            >
                              {t('entity.usersBtn')}
                            </button>
                          )}
                          {entity.allowMembers && (
                            <button
                              type="button"
                              className="adm-btn adm-btn-secondary adm-btn-sm"
                              onClick={() => setMembersGroup(row)}
                            >
                              {t('entity.membersBtn')}
                            </button>
                          )}
                          {entity.allowPasswordSet && (
                            <button
                              type="button"
                              className="adm-btn adm-btn-secondary adm-btn-sm"
                              onClick={() => { setPwdTarget(row); setNewUserPwd(''); setError(''); }}
                            >
                              {t('entity.setPasswordBtn')}
                            </button>
                          )}
                          <button type="button" className="adm-btn adm-btn-secondary adm-btn-sm" onClick={() => openEdit(row)}>
                            {t('common.edit')}
                          </button>
                          <button type="button" className="adm-btn adm-btn-danger adm-btn-sm" onClick={() => handleDelete(row)}>
                            {t('common.deactivate')}
                          </button>
                        </>
                      )}
                    </div>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        )}

        {!loading && pageMeta.totalRecords > 0 && (
          <div className="adm-pagination">
            <div>
              {t('common.showingRange', { start: pageMeta.startRecord, end: pageMeta.endRecord, total: pageMeta.totalRecords })}
              {filter.trim() ? t('common.filteredOnPage', { count: filtered.length }) : ''}
            </div>
            <div className="adm-pagination-controls">
              <button
                type="button"
                className="adm-btn adm-btn-secondary adm-btn-sm"
                disabled={!pageMeta.hasPrev || page <= 1}
                onClick={() => goToPage(1)}
              >
                {t('common.first')}
              </button>
              <button
                type="button"
                className="adm-btn adm-btn-secondary adm-btn-sm"
                disabled={!pageMeta.hasPrev || page <= 1}
                onClick={() => goToPage(Math.max(1, page - 1))}
              >
                {t('common.prev')}
              </button>
              <span className="adm-page-indicator">
                {t('common.pageIndicator', { page: pageMeta.page, totalPages: pageMeta.totalPages })}
              </span>
              <button
                type="button"
                className="adm-btn adm-btn-secondary adm-btn-sm"
                disabled={!pageMeta.hasNext || page >= pageMeta.totalPages}
                onClick={() => goToPage(Math.min(pageMeta.totalPages, page + 1))}
              >
                {t('common.next')}
              </button>
              <button
                type="button"
                className="adm-btn adm-btn-secondary adm-btn-sm"
                disabled={!pageMeta.hasNext || page >= pageMeta.totalPages}
                onClick={() => goToPage(pageMeta.totalPages)}
              >
                {t('common.last')}
              </button>
            </div>
          </div>
        )}
      </div>

      {editing && (
        <div className="adm-modal-overlay" role="dialog" aria-modal="true">
          <div className="adm-modal">
            <h3>{editing.isNew ? t('entity.newModalTitle', { entity: entityLabel }) : t('entity.editModalTitle', { entity: entityLabel, id: editing.id })}</h3>
            <form onSubmit={handleSave}>
              <div className="adm-form-grid">
                {entity.fields.map((f) => (
                  <div className="adm-field" key={f.name}>
                    <label>{t(f.labelKey)}{f.required ? ' *' : ''}</label>
                    {f.type === 'rel_search' ? (
                      <EntitySearchPicker
                        mnemonic={mnemonic}
                        lookupKey={f.lookup}
                        excludeAdmin={!!f.excludeAdmin}
                        value={formState[f.name] ?? null}
                        onChange={(val) => setFormState((prev) => ({ ...prev, [f.name]: val }))}
                        placeholder={f.placeholder || ''}
                      />
                    ) : f.type === 'select' ? (
                      <select
                        className="adm-select"
                        required={!!f.required}
                        value={formState[f.name] ?? ''}
                        onChange={(e) => setFormState((prev) => ({ ...prev, [f.name]: e.target.value }))}
                      >
                        {f.options.map((opt) => (
                          <option key={opt} value={opt}>{opt || t('common.selectPlaceholder')}</option>
                        ))}
                      </select>
                    ) : (
                      <input
                        type={f.type === 'date' ? 'date' : (f.type === 'number' || f.type === 'rel_id' ? 'number' : 'text')}
                        className="adm-input"
                        required={!!f.required}
                        placeholder={f.placeholder || ''}
                        value={formState[f.name] ?? ''}
                        onChange={(e) => setFormState((prev) => ({ ...prev, [f.name]: e.target.value }))}
                      />
                    )}
                  </div>
                ))}
                {entity.allowPasswordSet && editing.isNew && (entity.alwaysRequireInitPassword || authMode !== 'oidc') && (
                  <div className="adm-field">
                    <label>{t('entity.initialPasswordLabel')} *</label>
                    <PasswordInput
                      className="adm-input"
                      required
                      minLength={8}
                      value={initUserPwd}
                      onChange={(e) => setInitUserPwd(e.target.value)}
                    />
                  </div>
                )}
              </div>
              <div className="adm-modal-footer">
                <button type="button" className="adm-btn adm-btn-secondary" onClick={() => setEditing(null)} disabled={saving}>
                  {t('common.cancel')}
                </button>
                <button type="submit" className="adm-btn" disabled={saving}>
                  {saving ? t('common.saving') : t('common.save')}
                </button>
              </div>
            </form>
          </div>
        </div>
      )}

      {pwdTarget && (
        <div className="adm-modal-overlay" role="dialog" aria-modal="true">
          <div className="adm-modal" style={{ maxWidth: 420 }}>
            <h3>{t('entity.setPasswordTitle', { userId: pwdLabel })}</h3>
            <p>{t('entity.setPasswordDesc')}</p>
            <form onSubmit={handleSetUserPassword}>
              <div className="adm-field">
                <label>{t('entity.newPasswordMinLabel')}</label>
                <PasswordInput
                  className="adm-input"
                  required
                  minLength={8}
                  autoFocus
                  value={newUserPwd}
                  onChange={(e) => setNewUserPwd(e.target.value)}
                />
              </div>
              <div className="adm-modal-footer">
                <button type="button" className="adm-btn adm-btn-secondary" onClick={() => setPwdTarget(null)} disabled={saving}>
                  {t('common.cancel')}
                </button>
                <button type="submit" className="adm-btn" disabled={saving}>
                  {saving ? t('common.saving') : t('entity.setPasswordBtn')}
                </button>
              </div>
            </form>
          </div>
        </div>
      )}

      {viewing && (
        <div className="adm-modal-overlay" role="dialog" aria-modal="true">
          <div className="adm-modal" style={{ maxWidth: 680 }}>
            <h3>{t('entity.viewModalTitle', { entity: entityLabel, id: viewing.Id })}</h3>
            <div className="adm-detail-grid">
              {(entity.detailFields || entity.columns).map((df) => {
                const rawVal = df.render ? df.render(viewing) : viewing[df.key];
                const displayVal = df.isStatusBadge
                  ? renderStatusBadge(viewing[df.key])
                  : (rawVal === null || rawVal === undefined || rawVal === '' ? '—' : String(rawVal));
                return (
                  <div key={df.key} className={`adm-detail-item ${df.fullWidth ? 'adm-detail-full' : ''}`}>
                    <span className="adm-detail-label">{t(df.labelKey)}</span>
                    <span className={`adm-detail-val ${df.mono ? 'adm-mono' : ''}`}>{displayVal}</span>
                  </div>
                );
              })}
            </div>
            <div className="adm-modal-footer">
              <button type="button" className="adm-btn adm-btn-secondary" onClick={() => setViewing(null)}>
                {t('common.close')}
              </button>
            </div>
          </div>
        </div>
      )}

      {membersGroup && (
        <GroupMembersModal
          mnemonic={mnemonic}
          group={membersGroup}
          onClose={() => setMembersGroup(null)}
          onSaved={(msg) => {
            setNotice(msg);
            loadRows(page);
          }}
        />
      )}

      {assignModal && (
        <RoleAssignmentsModal
          mnemonic={mnemonic}
          mode={assignModal.mode}
          target={assignModal.target}
          onClose={() => setAssignModal(null)}
          onChanged={() => loadRows(page)}
        />
      )}
    </div>
  );
}
