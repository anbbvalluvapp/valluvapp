import React, { useState, useEffect, useCallback, useRef } from 'react';
import { adminCoreRequest, extractRecords } from '../api.js';
import { LOOKUP_CONFIGS } from '../entities.js';
import { useI18n } from '../services/i18n.jsx';
import EntitySearchPicker from './EntitySearchPicker.jsx';

const fmtDate = (v) => (typeof v === 'string' && v.length >= 10 ? v.slice(0, 10) : v || '');
const todayISO = () => new Date().toISOString().slice(0, 10);

export function GroupMembersModal({ mnemonic, group, onClose, onSaved }) {
  const { t } = useI18n();
  const userCfg = LOOKUP_CONFIGS.User;
  const [members, setMembers] = useState(() =>
    (group?.Users || []).map((u) => ({ Id: u.Id, label: userCfg.formatLabel(u), raw: u }))
  );
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState('');

  const handleSave = async (e) => {
    e.preventDefault();
    setSaving(true);
    setError('');
    try {
      await adminCoreRequest(mnemonic, `ug/${group.Id}`, {
        method: 'POST',
        body: {
          Id: group.Id,
          Users: members.map((m) => ({ Id: m.Id }))
        }
      });
      onSaved?.(t('relations.membersUpdated', { code: group.Code, name: group.Name, count: members.length }));
      onClose();
    } catch (err) {
      setError(err.message || t('relations.membersUpdateFailed'));
    } finally {
      setSaving(false);
    }
  };

  return (
    <div className="adm-modal-overlay" role="dialog" aria-modal="true">
      <div className="adm-modal" style={{ maxWidth: 620 }}>
        <h3>{t('relations.membersTitle', { code: group.Code, name: group.Name })}</h3>
        <p>{t('relations.membersDesc')}</p>
        {error && <div className="adm-alert adm-alert-danger">{error}</div>}
        <form onSubmit={handleSave}>
          <div className="adm-field">
            <label>{t('relations.groupMembersLabel', { count: members.length })}</label>
            <EntitySearchPicker
              mnemonic={mnemonic}
              lookupKey="User"
              multiple
              excludeAdmin
              value={members}
              onChange={setMembers}
              placeholder={t('picker.userPlaceholder')}
            />
          </div>
          <div className="adm-modal-footer">
            <button type="button" className="adm-btn adm-btn-secondary" onClick={onClose} disabled={saving}>
              {t('common.cancel')}
            </button>
            <button type="submit" className="adm-btn" disabled={saving}>
              {saving ? t('common.saving') : t('relations.saveMembersBtn')}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
}

export function RoleAssignmentsModal({ mnemonic, mode, target, onClose, onChanged }) {
  const { t } = useI18n();
  const tRef = useRef(t);
  tRef.current = t;
  const isUserMode = mode === 'user';
  const [grants, setGrants] = useState([]);
  const [loading, setLoading] = useState(false);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState('');
  const [notice, setNotice] = useState('');

  const [pickedTarget, setPickedTarget] = useState(null);
  const [pickedScope, setPickedScope] = useState(null);
  const [scopeMode, setScopeMode] = useState('ANY');
  const [since, setSince] = useState(todayISO());
  const [till, setTill] = useState('');

  const loadGrants = useCallback(async () => {
    setLoading(true);
    setError('');
    try {
      const filterPath = isUserMode ? `ura/UserId=${target.Id}` : `ura/RoleId=${target.Id}`;
      const data = await adminCoreRequest(mnemonic, `${filterPath}?depth=1&page=1&page_size=50`);
      setGrants(extractRecords(data));
    } catch (err) {
      setError(err.message || tRef.current('relations.loadAssignmentsFailed'));
    } finally {
      setLoading(false);
    }
  }, [mnemonic, isUserMode, target.Id]);

  useEffect(() => {
    loadGrants();
  }, [loadGrants]);

  const handleGrant = async (e) => {
    e.preventDefault();
    if (!pickedTarget?.Id) {
      setError(isUserMode ? t('relations.selectRoleError') : t('relations.selectUserError'));
      return;
    }
    setSaving(true);
    setError('');
    setNotice('');
    try {
      const payload = {
        User: { Id: isUserMode ? target.Id : pickedTarget.Id },
        Role: { Id: isUserMode ? pickedTarget.Id : target.Id },
        ScopeMode: scopeMode,
        Since: `${since}T00:00:00Z`
      };
      if (pickedScope?.Id) {
        payload.ScopeGroup = { Id: pickedScope.Id };
      }
      if (till) {
        payload.Till = `${till}T00:00:00Z`;
      }
      await adminCoreRequest(mnemonic, 'ura', { method: 'POST', body: payload });
      setPickedTarget(null);
      setPickedScope(null);
      setTill('');
      setNotice(t('relations.assignmentAdded'));
      onChanged?.();
      await loadGrants();
    } catch (err) {
      setError(err.message || t('relations.addAssignmentFailed'));
    } finally {
      setSaving(false);
    }
  };

  const handleDeactivate = async (ura) => {
    if (!window.confirm(t('relations.confirmDeactivateAssignment', { id: ura.Id }))) return;
    setError('');
    setNotice('');
    try {
      await adminCoreRequest(mnemonic, `ura/${ura.Id}`, { method: 'DELETE' });
      setNotice(t('relations.assignmentDeactivated', { id: ura.Id }));
      onChanged?.();
      await loadGrants();
    } catch (err) {
      setError(err.message || t('relations.deactivateAssignmentFailed'));
    }
  };

  const fullName = `${target.FirstName || ''} ${target.LastName || ''}`.trim();
  const title = isUserMode
    ? t('relations.roleAssignmentsTitle', { name: fullName, userId: target.UserId })
    : t('relations.assignedUsersTitle', { name: target.Name, code: target.Code });

  return (
    <div className="adm-modal-overlay" role="dialog" aria-modal="true">
      <div className="adm-modal" style={{ maxWidth: 760 }}>
        <h3>{title}</h3>
        <p>
          {isUserMode
            ? t('relations.grantRolesDesc')
            : t('relations.assignUsersDesc')}
        </p>

        {notice && <div className="adm-alert adm-alert-success">{notice}</div>}
        {error && <div className="adm-alert adm-alert-danger">{error}</div>}

        <form onSubmit={handleGrant} className="adm-grant-box">
          <div className="adm-form-grid">
            <div className="adm-field">
              <label>{isUserMode ? `${t('relations.roleLabel')} *` : `${t('relations.userLabel')} *`}</label>
              <EntitySearchPicker
                mnemonic={mnemonic}
                lookupKey={isUserMode ? 'Role' : 'User'}
                excludeAdmin={!isUserMode}
                value={pickedTarget}
                onChange={setPickedTarget}
                placeholder={isUserMode
                  ? t('picker.rolePlaceholder')
                  : t('picker.userPlaceholder')}
              />
            </div>
            <div className="adm-field">
              <label>{t('relations.scopeGroupOptional')}</label>
              <EntitySearchPicker
                mnemonic={mnemonic}
                lookupKey="ScopeGroup"
                value={pickedScope}
                onChange={setPickedScope}
                placeholder={t('picker.scopePlaceholder')}
              />
            </div>
            <div className="adm-field">
              <label>{t('relations.scopeModeLabel')}</label>
              <select className="adm-select" value={scopeMode} onChange={(e) => setScopeMode(e.target.value)}>
                <option value="ANY">ANY</option>
                <option value="OPS">OPS</option>
                <option value="PARTY">PARTY</option>
              </select>
            </div>
            <div className="adm-field">
              <label>{t('relations.effectiveSinceLabel')} *</label>
              <input type="date" className="adm-input" required value={since} onChange={(e) => setSince(e.target.value)} />
            </div>
            <div className="adm-field">
              <label>{t('relations.effectiveTillOptional')}</label>
              <input type="date" className="adm-input" value={till} onChange={(e) => setTill(e.target.value)} />
            </div>
            <div className="adm-field" style={{ display: 'flex', alignItems: 'flex-end' }}>
              <button type="submit" className="adm-btn" disabled={saving}>
                {saving ? t('relations.addingBtn') : (isUserMode ? t('relations.grantRoleBtn') : t('relations.assignUserBtn'))}
              </button>
            </div>
          </div>
        </form>

        <div className="adm-subtable-wrap">
          {loading ? (
            <div className="adm-empty">{t('relations.loadingAssignments')}</div>
          ) : grants.length === 0 ? (
            <div className="adm-empty">{t('relations.noAssignments')}</div>
          ) : (
            <table className="adm-table">
              <thead>
                <tr>
                  <th>{isUserMode ? t('relations.roleLabel') : t('relations.userLabel')}</th>
                  <th>{t('relations.colScope')}</th>
                  <th>{t('relations.colMode')}</th>
                  <th>{t('relations.colSince')}</th>
                  <th>{t('relations.colTill')}</th>
                  <th style={{ textAlign: 'right' }}>{t('common.action')}</th>
                </tr>
              </thead>
              <tbody>
                {grants.map((g) => (
                  <tr key={g.Id}>
                    <td>
                      {isUserMode
                        ? (g.Role?.Name ? `${g.Role.Name} (${g.Role.Code})` : (g.Role?.Code || `#${g.Id}`))
                        : (g.User ? `${g.User.FirstName || ''} ${g.User.LastName || ''} (${g.User.UserId})`.trim() : `#${g.Id}`)}
                    </td>
                    <td>{g.ScopeGroup?.Name ? `${g.ScopeGroup.Name} (${g.ScopeGroup.Code})` : (g.ScopeGroup?.Code || '—')}</td>
                    <td>{g.ScopeMode || 'ANY'}</td>
                    <td>{fmtDate(g.Since)}</td>
                    <td>{fmtDate(g.Till) || '—'}</td>
                    <td style={{ textAlign: 'right' }}>
                      <button
                        type="button"
                        className="adm-btn adm-btn-danger adm-btn-sm"
                        onClick={() => handleDeactivate(g)}
                      >
                        {t('common.deactivate')}
                      </button>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          )}
        </div>

        <div className="adm-modal-footer">
          <button type="button" className="adm-btn adm-btn-secondary" onClick={onClose}>
            {t('common.close')}
          </button>
        </div>
      </div>
    </div>
  );
}
