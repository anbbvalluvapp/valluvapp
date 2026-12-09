import React, { useState } from 'react';
import { useI18n } from '../services/i18n.jsx';
import { selfApi } from '../services/selfApi.js';

export default function ReauthModal({ loginId, onSuccess, onLogout }) {
  const { t } = useI18n();
  const [password, setPassword] = useState('');
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState('');

  const handleSubmit = async (e) => {
    e.preventDefault();
    if (!password) return;
    setBusy(true);
    setErr('');
    try {
      const data = await selfApi.login(loginId, password);
      onSuccess?.(data);
    } catch (error) {
      setErr(error.message || t('common.error'));
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="sc-modal-backdrop" role="dialog" aria-modal="true" aria-labelledby="reauth-title">
      <div className="sc-modal-card">
        <h2 id="reauth-title">{t('auth.sessionExpiredTitle')}</h2>
        <p className="sc-muted">{t('auth.sessionExpiredBody')}</p>

        {err && <div className="sc-alert sc-alert-danger">{err}</div>}

        <form onSubmit={handleSubmit} className="sc-form-stack">
          <div className="sc-field">
            <label>{t('auth.loginId')}</label>
            <input type="text" value={loginId || ''} disabled readOnly />
          </div>
          <div className="sc-field">
            <label htmlFor="reauth-password">{t('auth.password')}</label>
            <input
              id="reauth-password"
              type="password"
              value={password}
              onChange={(e) => setPassword(e.target.value)}
              autoFocus
              required
            />
          </div>
          <div className="sc-modal-actions">
            <button type="button" className="sc-btn sc-btn-ghost" onClick={onLogout} disabled={busy}>
              {t('auth.signOut')}
            </button>
            <button type="submit" className="sc-btn sc-btn-primary" disabled={busy}>
              {busy ? t('auth.signingIn') : t('auth.signIn')}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
}
