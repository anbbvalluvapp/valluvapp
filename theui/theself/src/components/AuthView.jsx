import React, { useState, useMemo } from 'react';
import { useI18n } from '../services/i18n.jsx';
import { SUPPORTED_LOCALES } from '../locales/index.js';
import { selfApi } from '../services/selfApi.js';
import ThemeBar from './ThemeBar.jsx';

export default function AuthView({ info, theme, onChangeTheme, onLoginSuccess }) {
  const { t, locale, setLocale, resolveGridLabel } = useI18n();
  const [mode, setMode] = useState('login'); // 'login' | 'register' | 'expired'
  const [loginId, setLoginId] = useState('');
  const [password, setPassword] = useState('');
  const [firstName, setFirstName] = useState('');
  const [lastName, setLastName] = useState('');
  const [email, setEmail] = useState('');
  const [phone, setPhone] = useState('');
  const [verification, setVerification] = useState({});
  const [newPassword, setNewPassword] = useState('');
  const [confirmPassword, setConfirmPassword] = useState('');
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState('');
  const [okMsg, setOkMsg] = useState('');

  const brandName = info?.brandName || info?.name || t('app.title');
  const matchFields = useMemo(() => (Array.isArray(info?.matchFields) ? info.matchFields : []), [info]);
  const rootModule = info?.rootModule || '';
  const rootEntity = info?.rootEntity || '';

  const formatFieldLabel = (field) => {
    const key = rootModule && rootEntity ? `${rootModule}.${rootEntity}.${field}` : field;
    return resolveGridLabel(key, field);
  };

  const handleLogin = async (e) => {
    e.preventDefault();
    setErr('');
    setOkMsg('');
    setBusy(true);
    try {
      const data = await selfApi.login(loginId.trim(), password);
      onLoginSuccess?.(data);
    } catch (error) {
      if (error.payload?.code === 'PASSWORD_EXPIRED') {
        setMode('expired');
        setErr(error.message);
      } else {
        setErr(error.message || t('common.error'));
      }
    } finally {
      setBusy(false);
    }
  };

  const handleRegister = async (e) => {
    e.preventDefault();
    setErr('');
    setOkMsg('');
    setBusy(true);
    try {
      const data = await selfApi.register({
        loginId: loginId.trim(),
        firstName: firstName.trim(),
        lastName: lastName.trim(),
        email: email.trim(),
        phone: phone.trim(),
        password,
        verification
      });
      onLoginSuccess?.(data);
    } catch (error) {
      setErr(error.message || t('common.error'));
    } finally {
      setBusy(false);
    }
  };

  const handleExpiredChange = async (e) => {
    e.preventDefault();
    setErr('');
    if (newPassword !== confirmPassword) {
      setErr(t('auth.passwordMismatch'));
      return;
    }
    setBusy(true);
    try {
      await selfApi.changePassword(loginId.trim(), password, newPassword);
      const data = await selfApi.login(loginId.trim(), newPassword);
      onLoginSuccess?.(data);
    } catch (error) {
      setErr(error.message || t('common.error'));
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="sc-auth-page">
      <div className="sc-auth-toolbar">
        <ThemeBar theme={theme} onChangeTheme={onChangeTheme} popover />
        <select
          className="sc-locale-select"
          style={{ maxWidth: 170 }}
          aria-label={t('nav.localeLabel')}
          value={locale}
          onChange={(e) => setLocale(e.target.value)}
        >
          {SUPPORTED_LOCALES.map((loc) => (
            <option key={loc.id} value={loc.id}>
              {loc.label}
            </option>
          ))}
        </select>
      </div>

      <div className="sc-auth-card">
        <div className="sc-brand">
          <div className="sc-brand-mark">{brandName.charAt(0).toUpperCase()}</div>
          <div className="sc-brand-text">
            <span className="sc-brand-name">{brandName}</span>
            <span className="sc-brand-sub">{t('app.poweredBy')}</span>
          </div>
        </div>

        {mode === 'login' && (
          <>
            <h1>{t('auth.signInTitle')}</h1>
            <p className="sc-muted">{t('auth.signInSubtitle')}</p>
            {err && <div className="sc-alert sc-alert-danger">{err}</div>}
            {okMsg && <div className="sc-alert sc-alert-success">{okMsg}</div>}
            <form onSubmit={handleLogin} className="sc-form-stack">
              <div className="sc-field">
                <label htmlFor="sc-login-id">{t('auth.loginId')}</label>
                <input
                  id="sc-login-id"
                  type="text"
                  value={loginId}
                  onChange={(e) => setLoginId(e.target.value)}
                  autoComplete="username"
                  required
                />
              </div>
              <div className="sc-field">
                <label htmlFor="sc-login-pwd">{t('auth.password')}</label>
                <input
                  id="sc-login-pwd"
                  type="password"
                  value={password}
                  onChange={(e) => setPassword(e.target.value)}
                  autoComplete="current-password"
                  required
                />
              </div>
              <button type="submit" className="sc-btn sc-btn-primary" disabled={busy}>
                {busy ? t('auth.signingIn') : t('auth.signIn')}
              </button>
            </form>
            {info?.selfRegisterEnabled && (
              <div style={{ marginTop: '1rem', textAlign: 'center' }}>
                <button
                  type="button"
                  className="sc-btn sc-btn-ghost sc-btn-sm"
                  onClick={() => { setMode('register'); setErr(''); }}
                >
                  {t('auth.switchToRegister')}
                </button>
              </div>
            )}
          </>
        )}

        {mode === 'register' && (
          <>
            <h1>{t('auth.registerTitle')}</h1>
            <p className="sc-muted">{t('auth.registerSubtitle')}</p>
            {err && <div className="sc-alert sc-alert-danger">{err}</div>}
            <form onSubmit={handleRegister} className="sc-form-stack">
              <div className="sc-form-grid">
                <div className="sc-field">
                  <label htmlFor="reg-first">{t('auth.firstName')}</label>
                  <input id="reg-first" type="text" value={firstName} onChange={(e) => setFirstName(e.target.value)} required />
                </div>
                <div className="sc-field">
                  <label htmlFor="reg-last">{t('auth.lastName')}</label>
                  <input id="reg-last" type="text" value={lastName} onChange={(e) => setLastName(e.target.value)} required />
                </div>
              </div>
              <div className="sc-form-grid">
                <div className="sc-field">
                  <label htmlFor="reg-email">{t('auth.email')}</label>
                  <input id="reg-email" type="email" value={email} onChange={(e) => setEmail(e.target.value)} required />
                </div>
                <div className="sc-field">
                  <label htmlFor="reg-phone">{t('auth.phone')}</label>
                  <input id="reg-phone" type="tel" value={phone} onChange={(e) => setPhone(e.target.value)} />
                </div>
              </div>
              <div className="sc-form-grid">
                <div className="sc-field">
                  <label htmlFor="reg-login">{t('auth.loginId')}</label>
                  <input id="reg-login" type="text" value={loginId} placeholder={t('auth.loginIdPlaceholder')} onChange={(e) => setLoginId(e.target.value)} required />
                </div>
                <div className="sc-field">
                  <label htmlFor="reg-pwd">{t('auth.password')}</label>
                  <input id="reg-pwd" type="password" value={password} placeholder={t('auth.passwordPlaceholder')} minLength={8} onChange={(e) => setPassword(e.target.value)} required />
                </div>
              </div>
              {matchFields.length > 0 && (
                <div className="sc-card" style={{ marginBottom: 0 }}>
                  <div className="sc-card-header" style={{ marginBottom: '0.6rem' }}>
                    <span style={{ fontWeight: 600, fontSize: '0.85rem' }}>{t('auth.verificationTitle')}</span>
                  </div>
                  <div className="sc-form-stack">
                    {matchFields.map((mf) => (
                      <div key={mf} className="sc-field">
                        <label htmlFor={`verify-${mf}`}>{formatFieldLabel(mf)}</label>
                        <input
                          id={`verify-${mf}`}
                          type={/date|dob/i.test(mf) ? 'date' : 'text'}
                          value={verification[mf] || ''}
                          onChange={(e) => setVerification((prev) => ({ ...prev, [mf]: e.target.value }))}
                          required
                        />
                      </div>
                    ))}
                  </div>
                </div>
              )}
              <button type="submit" className="sc-btn sc-btn-primary" disabled={busy}>
                {busy ? t('auth.creatingAccount') : t('auth.createAccount')}
              </button>
            </form>
            <div style={{ marginTop: '0.85rem', textAlign: 'center' }}>
              <button
                type="button"
                className="sc-btn sc-btn-ghost sc-btn-sm"
                onClick={() => { setMode('login'); setErr(''); }}
              >
                {t('auth.switchToSignIn')}
              </button>
            </div>
          </>
        )}

        {mode === 'expired' && (
          <>
            <h1>{t('auth.expiredTitle')}</h1>
            <p className="sc-muted">{t('auth.expiredSubtitle')}</p>
            {err && <div className="sc-alert sc-alert-danger">{err}</div>}
            <form onSubmit={handleExpiredChange} className="sc-form-stack">
              <div className="sc-field">
                <label>{t('auth.currentPassword')}</label>
                <input type="password" value={password} onChange={(e) => setPassword(e.target.value)} required />
              </div>
              <div className="sc-field">
                <label>{t('auth.newPassword')}</label>
                <input type="password" minLength={8} value={newPassword} onChange={(e) => setNewPassword(e.target.value)} required />
              </div>
              <div className="sc-field">
                <label>{t('auth.confirmPassword')}</label>
                <input type="password" minLength={8} value={confirmPassword} onChange={(e) => setConfirmPassword(e.target.value)} required />
              </div>
              <button type="submit" className="sc-btn sc-btn-primary" disabled={busy}>
                {t('auth.updatePassword')}
              </button>
            </form>
          </>
        )}
      </div>
    </div>
  );
}
