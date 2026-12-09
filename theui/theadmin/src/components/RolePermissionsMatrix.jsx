import React, { useState, useEffect, useCallback, useMemo } from 'react';
import { adminCoreRequest, adminGetTenantEntities, extractRecords } from '../api.js';
import { useI18n } from '../services/i18n.jsx';

const ACTIONS = ['CanRead', 'CanCreate', 'CanUpdate', 'CanDelete'];

function isPatternToken(val) {
  const s = String(val || '').trim();
  return s.includes('*') || s.includes('?') || s.includes('[') || s.includes(',');
}

function makeRuleKey(mod, ent) {
  return `${String(mod || '').trim().toLowerCase()}::${String(ent || '').trim().toLowerCase()}`;
}

export default function RolePermissionsMatrix({ mnemonic, rbacMode = 'enforce' }) {
  const { t } = useI18n();
  const [roles, setRoles] = useState([]);
  const [selectedRoleId, setSelectedRoleId] = useState('');
  const [catalogModules, setCatalogModules] = useState([]);
  const [effectiveRbacMode, setEffectiveRbacMode] = useState(rbacMode || 'enforce');

  // Map key: `${module.toLowerCase()}::${entity.toLowerCase()}` -> rule state object
  const [savedRules, setSavedRules] = useState({});
  const [draftRules, setDraftRules] = useState({});
  const [entityFilter, setEntityFilter] = useState('');

  // Custom pattern rule builder inputs
  const [newModPattern, setNewModPattern] = useState('*');
  const [newEntPattern, setNewEntPattern] = useState('*');
  const [newPerms, setNewPerms] = useState({
    CanRead: true,
    CanCreate: false,
    CanUpdate: false,
    CanDelete: false
  });

  const [loading, setLoading] = useState(false);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState('');
  const [notice, setNotice] = useState('');

  useEffect(() => {
    setEffectiveRbacMode(rbacMode || 'enforce');
  }, [rbacMode]);

  const loadRolesAndEntities = useCallback(async () => {
    if (!mnemonic) return;
    setError('');
    try {
      const [rolesData, entData] = await Promise.all([
        adminCoreRequest(mnemonic, 'role?page=1&page_size=200'),
        adminGetTenantEntities(mnemonic)
      ]);
      const roleList = extractRecords(rolesData).filter((r) => r && r.Active !== false);
      setRoles(roleList);
      setCatalogModules(Array.isArray(entData?.modules) ? entData.modules : []);
      if (entData?.rbac_mode) {
        setEffectiveRbacMode(entData.rbac_mode);
      }
      setSelectedRoleId((prev) => {
        if (prev && roleList.some((r) => String(r.Id) === String(prev))) return prev;
        return roleList.length > 0 ? String(roleList[0].Id) : '';
      });
    } catch (err) {
      setError(err.message || t('entity.failedLoad'));
    }
  }, [mnemonic, t]);

  useEffect(() => {
    loadRolesAndEntities();
  }, [loadRolesAndEntities]);

  const loadRolePermissions = useCallback(async (roleId) => {
    if (!mnemonic || !roleId) {
      setSavedRules({});
      setDraftRules({});
      return;
    }
    setLoading(true);
    setError('');
    try {
      const qs = new URLSearchParams({ depth: '1', page: '1', page_size: '500' });
      const data = await adminCoreRequest(mnemonic, `rp/RoleId=${encodeURIComponent(roleId)}?${qs.toString()}`);
      const list = extractRecords(data).filter((r) => {
        if (!r || r.Active === false) return false;
        const rid = r.Role?.Id ?? r.RoleId;
        return rid == null || String(rid) === String(roleId);
      });
      const map = {};
      list.forEach((r) => {
        const mod = String(r.Module || '').trim();
        const ent = String(r.Entity || '').trim();
        if (!mod || !ent) return;
        const key = makeRuleKey(mod, ent);
        map[key] = {
          Id: r.Id,
          Version: r.Version || 0,
          RoleId: Number(roleId),
          Module: mod,
          Entity: ent,
          CanRead: Boolean(r.CanRead),
          CanCreate: Boolean(r.CanCreate),
          CanUpdate: Boolean(r.CanUpdate),
          CanDelete: Boolean(r.CanDelete)
        };
      });
      setSavedRules(map);
      setDraftRules(map);
    } catch (err) {
      setError(err.message || t('entity.failedLoad'));
    } finally {
      setLoading(false);
    }
  }, [mnemonic, t]);

  useEffect(() => {
    loadRolePermissions(selectedRoleId);
  }, [selectedRoleId, loadRolePermissions]);

  const getRuleState = (mod, ent) => {
    const key = makeRuleKey(mod, ent);
    return draftRules[key] || {
      RoleId: Number(selectedRoleId),
      Module: mod,
      Entity: ent,
      CanRead: false,
      CanCreate: false,
      CanUpdate: false,
      CanDelete: false
    };
  };

  const updateRule = (mod, ent, updater) => {
    setNotice('');
    const key = makeRuleKey(mod, ent);
    setDraftRules((prev) => {
      const current = prev[key] || savedRules[key] || {
        RoleId: Number(selectedRoleId),
        Module: mod,
        Entity: ent,
        CanRead: false,
        CanCreate: false,
        CanUpdate: false,
        CanDelete: false
      };
      const updated = updater(current);
      const next = { ...prev };
      const hasAny = updated.CanRead || updated.CanCreate || updated.CanUpdate || updated.CanDelete;
      if (!hasAny && !savedRules[key]?.Id) {
        delete next[key];
      } else {
        next[key] = updated;
      }
      return next;
    });
  };

  const toggleAction = (mod, ent, field) => {
    updateRule(mod, ent, (cur) => ({ ...cur, [field]: !cur[field] }));
  };

  const toggleAllActionsForRow = (mod, ent) => {
    updateRule(mod, ent, (cur) => {
      const allChecked = ACTIONS.every((a) => cur[a]);
      const targetVal = !allChecked;
      return {
        ...cur,
        CanRead: targetVal,
        CanCreate: targetVal,
        CanUpdate: targetVal,
        CanDelete: targetVal
      };
    });
  };

  const handleAddPatternRule = (e) => {
    e.preventDefault();
    const modPat = newModPattern.trim();
    const entPat = newEntPattern.trim();
    if (!modPat || !entPat) {
      setError(t('rbac.patternRequiredError'));
      return;
    }
    if (!ACTIONS.some((a) => newPerms[a])) {
      setError(t('rbac.actionRequiredError'));
      return;
    }
    setError('');
    updateRule(modPat, entPat, (cur) => ({
      ...cur,
      Module: modPat,
      Entity: entPat,
      CanRead: newPerms.CanRead,
      CanCreate: newPerms.CanCreate,
      CanUpdate: newPerms.CanUpdate,
      CanDelete: newPerms.CanDelete
    }));
  };

  const applyQuickPreset = (modPat, entPat, perms) => {
    setError('');
    updateRule(modPat, entPat, (cur) => ({
      ...cur,
      Module: modPat,
      Entity: entPat,
      ...perms
    }));
  };

  // Determine exact matrix keys so non-exact rules render in the Pattern Rules section
  const exactMatrixKeys = useMemo(() => {
    const keys = new Set();
    catalogModules.forEach((m) => {
      (m.entities || []).forEach((ent) => keys.add(makeRuleKey(m.name, ent)));
    });
    return keys;
  }, [catalogModules]);

  const patternRulesList = useMemo(() => {
    return Object.entries(draftRules)
      .filter(([key, rule]) => isPatternToken(rule.Module) || isPatternToken(rule.Entity) || !exactMatrixKeys.has(key))
      .sort((a, b) => a[0].localeCompare(b[0]));
  }, [draftRules, exactMatrixKeys]);

  const dirtyKeys = useMemo(() => {
    const allKeys = new Set([...Object.keys(savedRules), ...Object.keys(draftRules)]);
    const dirty = [];
    allKeys.forEach((key) => {
      const s = savedRules[key];
      const d = draftRules[key];
      const sTuple = s ? `${s.CanRead}|${s.CanCreate}|${s.CanUpdate}|${s.CanDelete}` : 'false|false|false|false';
      const dTuple = d ? `${d.CanRead}|${d.CanCreate}|${d.CanUpdate}|${d.CanDelete}` : 'false|false|false|false';
      if (sTuple !== dTuple) {
        dirty.push(key);
      }
    });
    return dirty;
  }, [savedRules, draftRules]);

  const handleSave = async () => {
    if (!selectedRoleId || dirtyKeys.length === 0) return;
    setSaving(true);
    setError('');
    setNotice('');
    try {
      for (const key of dirtyKeys) {
        const s = savedRules[key];
        const d = draftRules[key];
        const anyChecked = d && (d.CanRead || d.CanCreate || d.CanUpdate || d.CanDelete);
        if (!anyChecked) {
          if (s?.Id) {
            await adminCoreRequest(mnemonic, `rp/${encodeURIComponent(s.Id)}`, { method: 'DELETE' });
          }
          continue;
        }
        const payload = {
          Role: { Id: Number(selectedRoleId) },
          Module: d.Module,
          Entity: d.Entity,
          CanRead: Boolean(d.CanRead),
          CanCreate: Boolean(d.CanCreate),
          CanUpdate: Boolean(d.CanUpdate),
          CanDelete: Boolean(d.CanDelete)
        };
        if (s?.Id) {
          payload.Id = s.Id;
          payload.Version = s.Version || 0;
        }
        await adminCoreRequest(mnemonic, 'rp', { method: 'POST', body: payload });
      }
      setNotice(t('rbac.savedNotice', { count: dirtyKeys.length }));
      await loadRolePermissions(selectedRoleId);
    } catch (err) {
      setError(err.message || t('entity.saveFailed'));
    } finally {
      setSaving(false);
    }
  };

  const filteredModules = useMemo(() => {
    const q = entityFilter.trim().toLowerCase();
    if (!q) return catalogModules;
    return catalogModules
      .map((m) => ({
        ...m,
        entities: (m.entities || []).filter(
          (ent) => m.name.toLowerCase().includes(q) || ent.toLowerCase().includes(q)
        )
      }))
      .filter((m) => m.name.toLowerCase().includes(q) || m.entities.length > 0);
  }, [catalogModules, entityFilter]);

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: '16px' }}>
      <div className="adm-card" style={{ display: 'flex', flexWrap: 'wrap', gap: '12px', alignItems: 'center', justifyContent: 'space-between' }}>
        <div>
          <h2 style={{ margin: 0, fontSize: '1.1rem' }}>{t('rbac.title')}</h2>
          <div style={{ fontSize: '0.8rem', color: 'var(--adm-muted, #64748b)', marginTop: '2px' }}>
            {t('rbac.subtitle')} · RBAC: <strong>{String(effectiveRbacMode).toUpperCase()}</strong>
          </div>
        </div>
        <div style={{ display: 'flex', flexWrap: 'wrap', gap: '8px', alignItems: 'center' }}>
          <label style={{ fontSize: '0.82rem', fontWeight: 600 }}>{t('rbac.roleLabel')}</label>
          <select
            className="adm-input"
            style={{ width: 'auto', minWidth: '220px' }}
            value={selectedRoleId}
            onChange={(e) => setSelectedRoleId(e.target.value)}
          >
            {roles.map((r) => (
              <option key={r.Id} value={String(r.Id)}>
                [{r.Code}] {r.Name}
              </option>
            ))}
          </select>
          <button
            type="button"
            className="adm-btn adm-btn-secondary adm-btn-sm"
            onClick={() => loadRolePermissions(selectedRoleId)}
            disabled={loading || saving}
          >
            {t('common.refresh')}
          </button>
          <button
            type="button"
            className="adm-btn adm-btn-primary adm-btn-sm"
            onClick={handleSave}
            disabled={saving || dirtyKeys.length === 0}
          >
            {saving ? t('common.saving') : `${t('common.save')} (${dirtyKeys.length})`}
          </button>
        </div>
      </div>

      {error && <div className="adm-alert adm-alert-error">{error}</div>}
      {notice && <div className="adm-alert adm-alert-success">{notice}</div>}

      {/* Pattern / Wildcard Rule Builder */}
      <div className="adm-card">
        <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', flexWrap: 'wrap', gap: '8px', marginBottom: '10px' }}>
          <div>
            <strong style={{ fontSize: '0.95rem' }}>{t('rbac.patternRulesTitle')}</strong>
            <div style={{ fontSize: '0.78rem', color: 'var(--adm-muted, #64748b)' }}>{t('rbac.patternRulesHint')}</div>
          </div>
          <div style={{ display: 'flex', gap: '6px', flexWrap: 'wrap' }}>
            <button
              type="button"
              className="adm-btn adm-btn-secondary adm-btn-sm"
              onClick={() => applyQuickPreset('*', '*', { CanRead: true, CanCreate: false, CanUpdate: false, CanDelete: false })}
              disabled={!selectedRoleId}
            >
              {t('rbac.presetReadAll')}
            </button>
            <button
              type="button"
              className="adm-btn adm-btn-secondary adm-btn-sm"
              onClick={() => applyQuickPreset('*', '*', { CanRead: true, CanCreate: true, CanUpdate: true, CanDelete: true })}
              disabled={!selectedRoleId}
            >
              {t('rbac.presetFullAll')}
            </button>
          </div>
        </div>

        <form onSubmit={handleAddPatternRule} style={{ display: 'flex', flexWrap: 'wrap', gap: '8px', alignItems: 'center', marginBottom: '12px' }}>
          <input
            type="text"
            className="adm-input"
            style={{ width: '160px' }}
            placeholder="Module (e.g. *, hc*)"
            value={newModPattern}
            onChange={(e) => setNewModPattern(e.target.value)}
            aria-label={t('rbac.modulePattern')}
          />
          <input
            type="text"
            className="adm-input"
            style={{ width: '210px' }}
            placeholder="Entity (e.g. *, Claim*, a,b)"
            value={newEntPattern}
            onChange={(e) => setNewEntPattern(e.target.value)}
            aria-label={t('rbac.entityPattern')}
          />
          {ACTIONS.map((act) => (
            <label key={act} style={{ display: 'inline-flex', alignItems: 'center', gap: '4px', fontSize: '0.82rem', cursor: 'pointer' }}>
              <input
                type="checkbox"
                checked={newPerms[act]}
                onChange={() => setNewPerms((p) => ({ ...p, [act]: !p[act] }))}
              />
              <span>{t(`rbac.${act}`)}</span>
            </label>
          ))}
          <button type="submit" className="adm-btn adm-btn-secondary adm-btn-sm" disabled={!selectedRoleId}>
            {t('rbac.addPatternBtn')}
          </button>
        </form>

        {patternRulesList.length > 0 && (
          <table className="adm-table" style={{ fontSize: '0.84rem' }}>
            <thead>
              <tr>
                <th>{t('rbac.modulePattern')}</th>
                <th>{t('rbac.entityPattern')}</th>
                <th style={{ textAlign: 'center' }}>{t('rbac.CanRead')}</th>
                <th style={{ textAlign: 'center' }}>{t('rbac.CanCreate')}</th>
                <th style={{ textAlign: 'center' }}>{t('rbac.CanUpdate')}</th>
                <th style={{ textAlign: 'center' }}>{t('rbac.CanDelete')}</th>
                <th style={{ textAlign: 'right' }}>{t('common.actions')}</th>
              </tr>
            </thead>
            <tbody>
              {patternRulesList.map(([key, rule]) => (
                <tr key={key}>
                  <td><code>{rule.Module}</code></td>
                  <td><code>{rule.Entity}</code></td>
                  {ACTIONS.map((act) => (
                    <td key={act} style={{ textAlign: 'center' }}>
                      <input
                        type="checkbox"
                        checked={Boolean(rule[act])}
                        onChange={() => toggleAction(rule.Module, rule.Entity, act)}
                      />
                    </td>
                  ))}
                  <td style={{ textAlign: 'right' }}>
                    <button
                      type="button"
                      className="adm-btn adm-btn-secondary adm-btn-sm"
                      onClick={() => updateRule(rule.Module, rule.Entity, (cur) => ({
                        ...cur, CanRead: false, CanCreate: false, CanUpdate: false, CanDelete: false
                      }))}
                    >
                      {t('rbac.clearBtn')}
                    </button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </div>

      {/* Exact Module x Entity Matrix */}
      <div className="adm-card">
        <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: '12px', gap: '8px', flexWrap: 'wrap' }}>
          <strong style={{ fontSize: '0.95rem' }}>{t('rbac.matrixTitle')}</strong>
          <input
            type="text"
            className="adm-input"
            style={{ width: '240px' }}
            placeholder={t('rbac.filterEntitiesPlaceholder')}
            value={entityFilter}
            onChange={(e) => setEntityFilter(e.target.value)}
          />
        </div>

        {loading ? (
          <div style={{ padding: '16px', textAlign: 'center' }}>{t('entity.loading', { entity: t('entities.rolepermissions') })}</div>
        ) : (
          <div style={{ display: 'flex', flexDirection: 'column', gap: '14px' }}>
            {filteredModules.map((m) => (
              <div key={m.name} style={{ border: '1px solid var(--adm-border, #e2e8f0)', borderRadius: '6px', overflow: 'hidden' }}>
                <div style={{ padding: '8px 12px', background: 'var(--adm-surface-alt, #f8fafc)', fontWeight: 700, fontSize: '0.86rem', display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
                  <span>{m.name.toUpperCase()}</span>
                  <button
                    type="button"
                    className="adm-btn adm-btn-secondary adm-btn-sm"
                    onClick={() => toggleAllActionsForRow(m.name, '*')}
                  >
                    {m.name}.*
                  </button>
                </div>
                <table className="adm-table" style={{ fontSize: '0.84rem', margin: 0 }}>
                  <thead>
                    <tr>
                      <th>{t('rbac.entityCol')}</th>
                      <th style={{ textAlign: 'center', width: '90px' }}>{t('rbac.CanRead')}</th>
                      <th style={{ textAlign: 'center', width: '90px' }}>{t('rbac.CanCreate')}</th>
                      <th style={{ textAlign: 'center', width: '90px' }}>{t('rbac.CanUpdate')}</th>
                      <th style={{ textAlign: 'center', width: '90px' }}>{t('rbac.CanDelete')}</th>
                      <th style={{ textAlign: 'center', width: '80px' }}>{t('rbac.allCol')}</th>
                    </tr>
                  </thead>
                  <tbody>
                    {(m.entities || []).map((ent) => {
                      const state = getRuleState(m.name, ent);
                      const allChecked = ACTIONS.every((a) => state[a]);
                      return (
                        <tr key={`${m.name}.${ent}`}>
                          <td>{ent}</td>
                          {ACTIONS.map((act) => (
                            <td key={act} style={{ textAlign: 'center' }}>
                              <input
                                type="checkbox"
                                checked={Boolean(state[act])}
                                onChange={() => toggleAction(m.name, ent, act)}
                              />
                            </td>
                          ))}
                          <td style={{ textAlign: 'center' }}>
                            <input
                              type="checkbox"
                              checked={allChecked}
                              onChange={() => toggleAllActionsForRow(m.name, ent)}
                            />
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>
            ))}
          </div>
        )}
      </div>
    </div>
  );
}
