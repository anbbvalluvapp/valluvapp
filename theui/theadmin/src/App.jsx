import React, { useState, useEffect } from 'react';
import {
  getTenantFromPath,
  setAdminSessionCallbacks,
  adminGetInfo,
  adminLogout
} from './api.js';
import { ADMIN_ENTITIES } from './entities.js';
import { useI18n } from './services/i18n.jsx';
import Login from './components/Login.jsx';
import EntityManager from './components/EntityManager.jsx';
import RolePermissionsMatrix from './components/RolePermissionsMatrix.jsx';
import { ChangePasswordModal, ReauthModal } from './components/AuthModals.jsx';

function formatCountdown(expiresAt) {
  if (!expiresAt) return '';
  const rem = Math.max(0, Math.floor((expiresAt - Date.now()) / 1000));
  const m = String(Math.floor(rem / 60)).padStart(2, '0');
  const s = String(rem % 60).padStart(2, '0');
  return `${m}:${s}`;
}

export default function App() {
  const { t, locale, setLocale, supportedLocales } = useI18n();
  const mnemonic = getTenantFromPath();
  const [session, setSession] = useState(null);
  const [tenantInfo, setTenantInfo] = useState(null);
  const [activeKey, setActiveKey] = useState(ADMIN_ENTITIES[0].key);
  const [reauthOpen, setReauthOpen] = useState(false);
  const [reauthReason, setReauthReason] = useState('expired');
  const [changePwdOpen, setChangePwdOpen] = useState(false);
  const [countdown, setCountdown] = useState('');

  useEffect(() => {
    const cleanMnemonic = (mnemonic || '').trim().toLowerCase();
    document.title = cleanMnemonic ? t('app.pageTitleTenant', { tenant: cleanMnemonic }) : t('app.pageTitle');
  }, [mnemonic, t]);

  useEffect(() => {
    setAdminSessionCallbacks({
      onUnauthorized: () => {
        if (session) {
          setReauthReason('expired');
          setReauthOpen(true);
        }
      },
      onRenew: (ttl) => {
        setSession((prev) => (prev ? { ...prev, ttl, expiresAt: Date.now() + ttl * 1000 } : null));
      }
    });
    return () => setAdminSessionCallbacks({});
  }, [session]);

  useEffect(() => {
    if (!session?.expiresAt) {
      setCountdown('');
      return undefined;
    }
    const tick = () => {
      setCountdown(formatCountdown(session.expiresAt));
      if (session.expiresAt <= Date.now()) {
        setReauthReason('expired');
        setReauthOpen(true);
      }
    };
    tick();
    const id = setInterval(tick, 1000);
    return () => clearInterval(id);
  }, [session?.expiresAt]);

  useEffect(() => {
    if (!session || !mnemonic) return undefined;
    let active = true;
    adminGetInfo(mnemonic)
      .then((info) => { if (active) setTenantInfo(info); })
      .catch(() => {});
    return () => { active = false; };
  }, [session?.loginSessionId, mnemonic]);

  const handleLogin = (res) => {
    const ttl = res.ttl || 900;
    setSession({
      userId: res.user?.userId || mnemonic,
      username: res.user?.username || mnemonic,
      loginSessionId: res.loginSessionId,
      ttl,
      expiresAt: Date.now() + ttl * 1000
    });
    setReauthOpen(false);
  };

  const handleSignOut = async () => {
    await adminLogout(mnemonic);
    setSession(null);
    setTenantInfo(null);
    setReauthOpen(false);
    setChangePwdOpen(false);
  };

  useEffect(() => {
    if (tenantInfo && !tenantInfo.SelfCareEnabled && activeKey === 'selfcareusers') {
      setActiveKey(ADMIN_ENTITIES[0].key);
    }
  }, [tenantInfo, activeKey]);

  if (!session) {
    return <Login mnemonic={mnemonic} onLogin={handleLogin} />;
  }

  const activeEntity = ADMIN_ENTITIES.find((e) => e.key === activeKey) || ADMIN_ENTITIES[0];
  const authMode = tenantInfo?.AuthMode || 'local';
  const rbacMode = tenantInfo?.RBACMode || 'enforce';

  return (
    <div className="adm-shell">
      <header className="adm-header">
        <div className="adm-brand">
          <span>{t('app.brand')}</span>
          <span className="adm-badge">{tenantInfo?.BrandName || tenantInfo?.Name || mnemonic}</span>
          <span className={`adm-badge ${authMode === 'oidc' ? 'adm-badge-oidc' : ''}`}>
            {t('app.appAuthBadge', { mode: authMode.toUpperCase() })}
          </span>
          <span className="adm-badge">
            {t('app.rbacBadge', { mode: rbacMode.toUpperCase() })}
          </span>
        </div>
        <div className="adm-header-right">
          <select
            className="adm-input"
            style={{ width: 'auto', padding: '0.25rem 0.5rem', fontSize: '0.78rem' }}
            aria-label={t('app.localeLabel')}
            title={t('app.localeLabel')}
            value={locale}
            onChange={(e) => setLocale(e.target.value)}
          >
            {supportedLocales.map((l) => (
              <option key={l.id} value={l.id}>{l.flag} {l.native}</option>
            ))}
          </select>
          <div className="adm-user-pill">
            <span>{session.username} ({session.userId})</span>
            {countdown && <span className="adm-ttl">{countdown}</span>}
          </div>
          <button
            type="button"
            className="adm-icon-btn"
            title={t('app.changePasswordTitle')}
            aria-label={t('app.changePasswordTitle')}
            onClick={() => setChangePwdOpen(true)}
          >
            <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" strokeLinejoin="round">
              <rect x="3.5" y="11" width="11.5" height="9.5" rx="2" />
              <path d="M6.5 11V7.5a2.75 2.75 0 0 1 5.5 0V11" />
              <circle cx="9.25" cy="15.75" r="1" fill="currentColor" stroke="none" />
              <path d="M16.5 5.5a6.5 6.5 0 0 1 4 9.5" />
              <polyline points="20.5 3.5 20.5 7.5 16.5 7.5" />
            </svg>
          </button>
          <button type="button" className="adm-btn adm-btn-secondary adm-btn-sm" onClick={handleSignOut}>
            {t('app.signOut')}
          </button>
        </div>
      </header>

      <aside className="adm-sidebar">
        <div className="adm-nav-section">{t('nav.identityAccess')}</div>
        {ADMIN_ENTITIES.slice(0, 6)
          .filter((e) => e.key !== 'selfcareusers' || tenantInfo?.SelfCareEnabled)
          .map((e) => (
          <button
            key={e.key}
            type="button"
            className={`adm-nav-btn ${activeKey === e.key ? 'active' : ''}`}
            onClick={() => setActiveKey(e.key)}
          >
            {t(e.labelKey)}
          </button>
        ))}
        <button
          type="button"
          className={`adm-nav-btn ${activeKey === 'rolepermissions' ? 'active' : ''}`}
          onClick={() => setActiveKey('rolepermissions')}
        >
          {t('entities.rolepermissions')}
        </button>
        <div className="adm-nav-section">{t('nav.referenceSetup')}</div>
        {ADMIN_ENTITIES.filter((e, idx) => idx >= 6 && e.section !== 'operations').map((e) => (
          <button
            key={e.key}
            type="button"
            className={`adm-nav-btn ${activeKey === e.key ? 'active' : ''}`}
            onClick={() => setActiveKey(e.key)}
          >
            {t(e.labelKey)}
          </button>
        ))}
        <div className="adm-nav-section">{t('nav.operations')}</div>
        {ADMIN_ENTITIES.filter((e) => e.section === 'operations').map((e) => (
          <button
            key={e.key}
            type="button"
            className={`adm-nav-btn ${activeKey === e.key ? 'active' : ''}`}
            onClick={() => setActiveKey(e.key)}
          >
            {t(e.labelKey)}
          </button>
        ))}
      </aside>

      <main className="adm-main">
        {activeKey === 'rolepermissions' ? (
          <RolePermissionsMatrix mnemonic={mnemonic} rbacMode={rbacMode} />
        ) : (
          <EntityManager mnemonic={mnemonic} entity={activeEntity} authMode={authMode} />
        )}
      </main>

      <ChangePasswordModal
        isOpen={changePwdOpen}
        mnemonic={mnemonic}
        userId={session.userId}
        mode="voluntary"
        onSuccess={() => {
          setChangePwdOpen(false);
          setReauthReason('password_changed');
          setReauthOpen(true);
        }}
        onClose={() => setChangePwdOpen(false)}
      />

      <ReauthModal
        isOpen={reauthOpen}
        mnemonic={mnemonic}
        userId={session.userId}
        reason={reauthReason}
        onSuccess={(res) => {
          setReauthOpen(false);
          setReauthReason('expired');
          const ttl = res.ttl || 900;
          setSession((prev) => (prev ? { ...prev, ttl, expiresAt: Date.now() + ttl * 1000 } : null));
        }}
        onSignOut={handleSignOut}
      />
    </div>
  );
}
