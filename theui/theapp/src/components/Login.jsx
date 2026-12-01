import React, { useState, useEffect } from 'react';
import { apiLogin, apiGetAuthConfig, getOIDCLoginUrl } from '../services/apiClient.js';
import { getTenantMnemonic } from '../services/tenant.js';
import { useI18n } from '../services/i18n.jsx';
import ThemeBar from './ThemeBar.jsx';
import ChangePasswordModal from './ChangePasswordModal.jsx';
import PasswordInput from './PasswordInput.jsx';

export default function Login({ onLogin, loginNotice = '', theme = 'light', onChangeTheme, onToggleTheme }) {
    const tenant = getTenantMnemonic();
    const { t, locale, setLocale, supportedLocales } = useI18n();

    const [username, setUsername] = useState('');
    const [password, setPassword] = useState('');
    const [loading, setLoading] = useState(false);
    const [error, setError] = useState(loginNotice || '');
    const [successNotice, setSuccessNotice] = useState('');
    const [expiredChangeOpen, setExpiredChangeOpen] = useState(false);
    const [authConfig, setAuthConfig] = useState({ authMode: 'local', ssoLabel: '' });

    useEffect(() => {
        if (!tenant) return undefined;
        let active = true;
        apiGetAuthConfig(tenant).then((cfg) => {
            if (active && cfg) setAuthConfig(cfg);
        });
        return () => { active = false; };
    }, [tenant]);

    React.useEffect(() => {
        if (loginNotice) {
            setError(loginNotice);
        }
    }, [loginNotice]);

    const submitForm = async (e) => {
        e.preventDefault();
        setError('');
        if (!tenant) {
            setError(t('login.errorMissingTenant'));
            return;
        }
        if (!username.trim() || !password) {
            setError(t('login.errorMissingCredentials'));
            return;
        }

        setLoading(true);
        setSuccessNotice('');
        try {
            const result = await apiLogin(username, password, tenant);
            if (!result?.loginSessionId) {
                throw new Error(t('login.errorAuthFailed'));
            }
            onLogin(result.user, locale, tenant, result.modules, result.ttl, result.loginSessionId);
        } catch (err) {
            if (err?.code === 'PASSWORD_EXPIRED') {
                setError(err.message || t('changePassword.expiredBanner'));
                setExpiredChangeOpen(true);
            } else {
                setError(err.message || t('login.errorAuthFailed'));
            }
        } finally {
            setLoading(false);
        }
    };

    if (!tenant) {
        return (
            <div className="login-card" style={{ maxWidth: '480px', textAlign: 'center' }}>
                <h2 style={{ color: 'var(--danger, #dc2626)' }}>🚫 {t('login.accessDeniedTitle')}</h2>
                <div style={{
                    padding: '1rem',
                    borderRadius: '6px',
                    background: 'var(--danger-bg, #fef2f2)',
                    border: '1px solid var(--danger-border, #fecaca)',
                    color: 'var(--danger, #dc2626)',
                    fontSize: '0.9rem',
                    lineHeight: '1.5'
                }}>
                    <strong>{t('login.accessDeniedTitle')}:</strong> {t('login.missingTenantDescription')}
                    <div style={{
                        marginTop: '0.75rem',
                        fontFamily: 'monospace',
                        background: 'var(--bg-tertiary, #f1f5f9)',
                        color: 'var(--text-primary, #0f172a)',
                        border: '1px solid var(--border-color, #cbd5e1)',
                        padding: '0.5rem',
                        borderRadius: '4px'
                    }}>
                        http://&lt;host&gt;:&lt;port&gt;/&lt;mnemonic&gt;/theapp/
                    </div>
                    <div style={{ marginTop: '0.75rem', fontSize: '0.8rem', color: 'var(--text-secondary, #475569)' }}>
                        {t('login.exampleUrl')}
                    </div>
                </div>
            </div>
        );
    }

    return (
        <div className="login-card" style={{ position: 'relative' }}>
            {(onChangeTheme || onToggleTheme) && (
                <div style={{ position: 'absolute', top: '1rem', right: '1rem', zIndex: 10 }}>
                    <ThemeBar
                        theme={theme}
                        onChangeTheme={onChangeTheme || onToggleTheme}
                        popover={true}
                    />
                </div>
            )}
            <h2>{t('login.headerTitle', { tenant: tenant ? tenant.toLowerCase() : '' })}</h2>
            {successNotice && (
                <div className="alert-banner alert-success">
                    ✅ {successNotice}
                </div>
            )}
            {error && (
                <div className="alert-banner alert-danger">
                    ⚠️ {error}
                </div>
            )}
            {authConfig.authMode === 'oidc' ? (
                <div>
                    <button
                        type="button"
                        className="btn"
                        onClick={() => { window.location.href = getOIDCLoginUrl(tenant); }}
                    >
                        🔐 {authConfig.ssoLabel || t('login.ssoSignIn')}
                    </button>
                </div>
            ) : (
            <form onSubmit={submitForm}>
                <div className="form-group">
                    <label>{t('login.usernameLabel')}</label>
                    <input
                        type="text"
                        className="form-control"
                        required
                        value={username}
                        onChange={e => setUsername(e.target.value)}
                        placeholder={t('login.usernamePlaceholder')}
                        autoComplete="username"
                    />
                </div>
                <div className="form-group">
                    <label>{t('login.passwordLabel')}</label>
                    <PasswordInput
                        className="form-control"
                        required
                        value={password}
                        onChange={e => setPassword(e.target.value)}
                        placeholder={t('login.passwordPlaceholder')}
                        autoComplete="current-password"
                    />
                </div>
                <div className="form-group">
                    <label>{t('login.localeLabel')}</label>
                    <select
                        className="form-control"
                        value={locale}
                        onChange={e => setLocale(e.target.value)}
                    >
                        {supportedLocales.map(loc => (
                            <option key={loc.id} value={loc.id}>
                                {loc.flag} {loc.label} [{loc.native}]
                            </option>
                        ))}
                    </select>
                </div>
                <button type="submit" className="btn" disabled={loading} style={{ opacity: loading ? 0.7 : 1 }}>
                    {loading ? t('login.authenticating', { tenant }) : t('login.submitBtn')}
                </button>
            </form>
            )}
            <ChangePasswordModal
                isOpen={expiredChangeOpen}
                userId={username.trim()}
                tenant={tenant}
                mode="expired"
                initialCurrentPassword={password}
                onSuccess={() => {
                    setExpiredChangeOpen(false);
                    setPassword('');
                    setError('');
                    setSuccessNotice(t('changePassword.loginSuccessNotice'));
                }}
                onClose={() => setExpiredChangeOpen(false)}
            />
        </div>
    );
}