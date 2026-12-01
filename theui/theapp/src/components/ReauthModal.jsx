import React, { useState, useEffect } from 'react';
import { apiLogin, getOIDCLoginUrl } from '../services/apiClient.js';
import { useI18n } from '../services/i18n.jsx';
import ChangePasswordModal from './ChangePasswordModal.jsx';
import PasswordInput from './PasswordInput.jsx';

export default function ReauthModal({ isOpen, userId, user, tenant, authProvider = 'local', reason = 'expired', onSuccess, onSignOut }) {
    const { t } = useI18n();
    const effectiveUserId = userId || user || '';
    const [password, setPassword] = useState('');
    const [loading, setLoading] = useState(false);
    const [error, setError] = useState('');
    const [expiredChangeOpen, setExpiredChangeOpen] = useState(false);
    const [localPasswordChanged, setLocalPasswordChanged] = useState(false);

    useEffect(() => {
        if (isOpen) {
            setPassword('');
            setError('');
            setExpiredChangeOpen(false);
            setLocalPasswordChanged(false);
        }
    }, [isOpen, reason]);

    if (!isOpen) return null;

    const isPasswordChanged = reason === 'password_changed' || localPasswordChanged;

    const handleReauth = async (e) => {
        e.preventDefault();
        setError('');
        if (!password) {
            setError(t('login.errorMissingCredentials') || 'Please enter your password.');
            return;
        }

        setLoading(true);
        try {
            const res = await apiLogin(effectiveUserId, password, tenant);
            setPassword('');
            setError('');
            if (onSuccess) onSuccess(res);
        } catch (err) {
            if (err?.code === 'PASSWORD_EXPIRED') {
                setError(err.message || t('changePassword.expiredBanner'));
                setExpiredChangeOpen(true);
            } else {
                setError(err.message || t('reauth.errorAuthFailed'));
            }
        } finally {
            setLoading(false);
        }
    };

    if (expiredChangeOpen) {
        return (
            <ChangePasswordModal
                isOpen={true}
                userId={effectiveUserId}
                tenant={tenant}
                mode="expired"
                initialCurrentPassword={password}
                onSuccess={() => {
                    setExpiredChangeOpen(false);
                    setPassword('');
                    setError('');
                    setLocalPasswordChanged(true);
                }}
                onClose={() => setExpiredChangeOpen(false)}
            />
        );
    }

    return (
        <div className="reauth-modal-overlay" role="dialog" aria-modal="true">
            <div className="reauth-modal-card">
                <h3>{isPasswordChanged ? t('changePassword.reauthTitle') : t('reauth.sessionExpiredTitle')}</h3>
                <p>
                    {isPasswordChanged
                        ? t('changePassword.reauthDesc', { userId: effectiveUserId })
                        : t('reauth.sessionExpiredDesc', { userId: effectiveUserId })}
                </p>
                {error && (
                    <div className="alert-banner alert-danger">
                        ⚠️ {error}
                    </div>
                )}
                {authProvider === 'oidc' ? (
                    <div className="reauth-modal-actions">
                        <button
                            type="button"
                            className="btn"
                            onClick={() => { window.location.href = getOIDCLoginUrl(tenant); }}
                        >
                            {t('reauth.continueWithSso')}
                        </button>
                        <button
                            type="button"
                            className="reauth-signout-btn"
                            onClick={onSignOut}
                        >
                            {t('app.signOut')}
                        </button>
                    </div>
                ) : (
                <form onSubmit={handleReauth}>
                    <div className="form-group">
                        <label>{t('login.usernameLabel')}</label>
                        <input
                            type="text"
                            className="form-control"
                            value={effectiveUserId}
                            disabled
                            style={{ opacity: 0.7, cursor: 'not-allowed' }}
                        />
                    </div>
                    <div className="form-group">
                        <label>{t('login.passwordLabel')}</label>
                        <PasswordInput
                            className="form-control"
                            autoFocus
                            required
                            placeholder={t('login.passwordPlaceholder')}
                            value={password}
                            onChange={(e) => setPassword(e.target.value)}
                        />
                    </div>
                    <div className="reauth-modal-actions">
                        <button
                            type="submit"
                            className="btn"
                            disabled={loading}
                            style={{ opacity: loading ? 0.7 : 1 }}
                        >
                            {loading ? t('login.authenticating', { tenant }) : t('reauth.reauthenticateBtn')}
                        </button>
                        <button
                            type="button"
                            className="reauth-signout-btn"
                            onClick={onSignOut}
                        >
                            {t('reauth.signOutSwitch')}
                        </button>
                    </div>
                </form>
                )}
            </div>
        </div>
    );
}
