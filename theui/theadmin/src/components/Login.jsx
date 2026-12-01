import React, { useState } from 'react';
import { adminLogin } from '../api.js';
import { useI18n } from '../services/i18n.jsx';
import { ChangePasswordModal } from './AuthModals.jsx';
import PasswordInput from './PasswordInput.jsx';

export default function Login({ mnemonic, onLogin }) {
  const { t, locale, setLocale, supportedLocales } = useI18n();
  const [userId, setUserId] = useState(mnemonic || '');
  const [password, setPassword] = useState('');
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');
  const [success, setSuccess] = useState('');
  const [expiredOpen, setExpiredOpen] = useState(false);

  if (!mnemonic) {
    return (
      <div className="adm-login-page">
        <div className="adm-login-card">
          <h1>{t('login.missingTenantTitle')}</h1>
          <p className="adm-login-sub">
            {t('login.missingTenantDesc')} <code>/&lt;mnemonic&gt;/theadmin/</code>.
          </p>
        </div>
      </div>
    );
  }

  const handleSubmit = async (e) => {
    e.preventDefault();
    setError('');
    setSuccess('');
    setLoading(true);
    try {
      const res = await adminLogin(mnemonic, userId, password);
      onLogin(res);
    } catch (err) {
      if (err?.code === 'PASSWORD_EXPIRED') {
        setError(err.message);
        setExpiredOpen(true);
      } else {
        setError(err.message || t('login.errorAuthFailed'));
      }
    } finally {
      setLoading(false);
    }
  };

  return (
    <div className="adm-login-page">
      <div className="adm-login-card">
        <h1>{t('login.title')}</h1>
        <p className="adm-login-sub">
          {t('login.tenantSubtitle')} <strong>{mnemonic}</strong> &middot; {t('login.localOnlyHint')}
        </p>
        {success && <div className="adm-alert adm-alert-success">{success}</div>}
        {error && <div className="adm-alert adm-alert-danger">{error}</div>}
        <form onSubmit={handleSubmit}>
          <div className="adm-field">
            <label>{t('login.adminUserIdLabel')}</label>
            <input
              type="text"
              className="adm-input"
              required
              value={userId}
              onChange={(e) => setUserId(e.target.value)}
              autoComplete="username"
            />
          </div>
          <div className="adm-field">
            <label>{t('login.passwordLabel')}</label>
            <PasswordInput
              className="adm-input"
              required
              autoFocus
              value={password}
              onChange={(e) => setPassword(e.target.value)}
              autoComplete="current-password"
              placeholder={t('login.passwordPlaceholder')}
            />
          </div>
          <div className="adm-field">
            <label>{t('login.localeLabel')}</label>
            <select
              className="adm-input"
              value={locale}
              onChange={(e) => setLocale(e.target.value)}
            >
              {supportedLocales.map((l) => (
                <option key={l.id} value={l.id}>{l.flag} {l.label} [{l.native}]</option>
              ))}
            </select>
          </div>
          <button type="submit" className="adm-btn" style={{ width: '100%', justifyContent: 'center' }} disabled={loading}>
            {loading ? t('login.submittingBtn') : t('login.submitBtn')}
          </button>
        </form>
      </div>

      <ChangePasswordModal
        isOpen={expiredOpen}
        mnemonic={mnemonic}
        userId={userId.trim()}
        mode="expired"
        initialCurrentPassword={password}
        onSuccess={() => {
          setExpiredOpen(false);
          setPassword('');
          setError('');
          setSuccess(t('login.passwordChangedSuccess'));
        }}
        onClose={() => setExpiredOpen(false)}
      />
    </div>
  );
}
