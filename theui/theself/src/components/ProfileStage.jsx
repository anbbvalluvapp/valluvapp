import React, { useState, useEffect } from 'react';
import { useI18n } from '../services/i18n.jsx';
import { SUPPORTED_LOCALES } from '../locales/index.js';
import { selfApi } from '../services/selfApi.js';
import ThemeBar from './ThemeBar.jsx';

export default function ProfileStage({ me, theme, ttlSeconds, onChangeTheme, onPasswordChanged }) {
  const { t, locale, setLocale, resolveGridLabel, formatGridValue } = useI18n();
  const [addresses, setAddresses] = useState([]);
  const [currentPassword, setCurrentPassword] = useState('');
  const [newPassword, setNewPassword] = useState('');
  const [confirmPassword, setConfirmPassword] = useState('');
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState('');
  const [okMsg, setOkMsg] = useState('');

  useEffect(() => {
    selfApi
      .listRecords('Address', { page: 1, page_size: 20 })
      .then((res) => setAddresses(Array.isArray(res?.records) ? res.records : []))
      .catch(() => setAddresses([]));
  }, []);

  const handlePasswordSubmit = async (e) => {
    e.preventDefault();
    setErr('');
    setOkMsg('');
    if (newPassword !== confirmPassword) {
      setErr(t('auth.passwordMismatch'));
      return;
    }
    setBusy(true);
    try {
      await selfApi.changePassword(me?.user?.loginId || '', currentPassword, newPassword);
      setOkMsg(t('profile.passwordChanged'));
      setTimeout(() => onPasswordChanged?.(), 1200);
    } catch (error) {
      setErr(error.message || t('common.error'));
    } finally {
      setBusy(false);
    }
  };

  const rootSummary = me?.root?.summary || {};
  const rootEntries = Object.entries(rootSummary).filter(
    ([k, v]) => !k.startsWith('_') && (v === null || typeof v !== 'object')
  );

  return (
    <div className="sc-stage-scroll">
      <div className="sc-stage-container">
        <div className="sc-card-header">
          <div>
            <h2>{t('profile.title')}</h2>
            <p className="sc-muted" style={{ margin: '0.2rem 0 0' }}>{t('profile.subtitle')}</p>
          </div>
          {ttlSeconds > 0 && (
            <span className="sc-badge sc-badge-accent">
              {t('profile.sessionLeft', { ttl: `${Math.floor(ttlSeconds / 60)}m ${ttlSeconds % 60}s` })}
            </span>
          )}
        </div>

        <div className="sc-card">
          <div className="sc-card-header">
            <h3>{t('profile.accountDetails')}</h3>
            <span className="sc-badge">{me?.user?.loginId}</span>
          </div>
          <div className="sc-kv-grid">
            <div className="sc-kv-item">
              <span className="sc-kv-label">{t('auth.firstName')}</span>
              <span className="sc-kv-val">{me?.user?.firstName || '—'}</span>
            </div>
            <div className="sc-kv-item">
              <span className="sc-kv-label">{t('auth.lastName')}</span>
              <span className="sc-kv-val">{me?.user?.lastName || '—'}</span>
            </div>
            <div className="sc-kv-item">
              <span className="sc-kv-label">{t('auth.email')}</span>
              <span className="sc-kv-val">{me?.user?.email || '—'}</span>
            </div>
            <div className="sc-kv-item">
              <span className="sc-kv-label">{t('auth.phone')}</span>
              <span className="sc-kv-val">{me?.user?.phone || '—'}</span>
            </div>
            {rootEntries.slice(0, 6).map(([k, v]) => (
              <div key={k} className="sc-kv-item">
                <span className="sc-kv-label">{resolveGridLabel(`${me?.root?.module}.${me?.root?.entity}.${k}`, k)}</span>
                <span className="sc-kv-val">{formatGridValue(v)}</span>
              </div>
            ))}
          </div>
        </div>

        <div className="sc-card">
          <div className="sc-card-header">
            <h3>{t('profile.addresses')}</h3>
          </div>
          {addresses.length === 0 ? (
            <p className="sc-muted" style={{ margin: 0 }}>{t('profile.noAddresses')}</p>
          ) : (
            <div className="sc-form-stack">
              {addresses.map((addr) => (
                <div key={addr.Id} style={{ padding: '0.65rem 0', borderBottom: '1px solid var(--border-subtle)' }}>
                  <strong>{addr.AddressType || addr._displayLabel || `#${addr.Id}`}</strong>
                  <div className="sc-muted">
                    {[addr.AddressLine1, addr.AddressLine2, addr.AddressLine3, addr.City, addr.State, addr.PostalCode, addr.Country].filter(Boolean).join(', ')}
                  </div>
                </div>
              ))}
            </div>
          )}
        </div>

        <div className="sc-card">
          <div className="sc-card-header">
            <h3>{t('profile.preferences')}</h3>
          </div>
          <div className="sc-form-stack">
            <ThemeBar theme={theme} onChangeTheme={onChangeTheme} />
            <div className="sc-field" style={{ maxWidth: 260 }}>
              <label htmlFor="pref-locale">{t('nav.localeLabel')}</label>
              <select
                id="pref-locale"
                value={locale}
                onChange={(e) => {
                  const next = e.target.value;
                  setLocale(next);
                  selfApi.savePreferences({ locale: next }).catch(() => {});
                }}
              >
                {SUPPORTED_LOCALES.map((loc) => (
                  <option key={loc.id} value={loc.id}>{loc.label}</option>
                ))}
              </select>
            </div>
          </div>
        </div>

        <div className="sc-card">
          <div className="sc-card-header">
            <h3>{t('profile.changePasswordTitle')}</h3>
          </div>
          {err && <div className="sc-alert sc-alert-danger">{err}</div>}
          {okMsg && <div className="sc-alert sc-alert-success">{okMsg}</div>}
          <form onSubmit={handlePasswordSubmit} className="sc-form-stack" style={{ maxWidth: 420 }}>
            <div className="sc-field">
              <label>{t('auth.currentPassword')}</label>
              <input type="password" value={currentPassword} onChange={(e) => setCurrentPassword(e.target.value)} required />
            </div>
            <div className="sc-field">
              <label>{t('auth.newPassword')}</label>
              <input type="password" minLength={8} value={newPassword} onChange={(e) => setNewPassword(e.target.value)} required />
            </div>
            <div className="sc-field">
              <label>{t('auth.confirmPassword')}</label>
              <input type="password" minLength={8} value={confirmPassword} onChange={(e) => setConfirmPassword(e.target.value)} required />
            </div>
            <div>
              <button type="submit" className="sc-btn sc-btn-primary" disabled={busy}>
                {t('auth.updatePassword')}
              </button>
            </div>
          </form>
        </div>
      </div>
    </div>
  );
}
