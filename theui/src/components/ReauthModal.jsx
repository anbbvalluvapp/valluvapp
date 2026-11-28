import React, { useState } from 'react';
import { apiLogin } from '../services/apiClient.js';
import { useI18n } from '../services/i18n.jsx';

export default function ReauthModal({ isOpen, userId, user, tenant, onSuccess, onSignOut }) {
    const { t } = useI18n();
    const effectiveUserId = userId || user || '';
    const [password, setPassword] = useState('');
    const [loading, setLoading] = useState(false);
    const [error, setError] = useState('');

    if (!isOpen) return null;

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
            setError(err.message || 'Authentication failed. Please verify password.');
        } finally {
            setLoading(false);
        }
    };

    return (
        <div className="reauth-modal-overlay">
            <div className="reauth-modal-card">
                <h3>🔐 Session Expired</h3>
                <p>
                    Your active session has expired. Please re-authenticate as <strong>{effectiveUserId}</strong> to resume your workspace without losing any unsaved work or conversations.
                </p>
                {error && (
                    <div style={{
                        padding: '0.65rem 0.85rem',
                        marginBottom: '1rem',
                        borderRadius: '6px',
                        background: 'var(--danger-bg)',
                        border: '1px solid var(--danger-border)',
                        color: 'var(--danger)',
                        fontSize: '0.85rem'
                    }}>
                        ⚠️ {error}
                    </div>
                )}
                <form onSubmit={handleReauth}>
                    <div className="form-group">
                        <label>{t('login.usernameLabel') || 'User ID'}</label>
                        <input
                            type="text"
                            className="form-control"
                            value={effectiveUserId}
                            disabled
                            style={{ opacity: 0.7, cursor: 'not-allowed' }}
                        />
                    </div>
                    <div className="form-group">
                        <label>{t('login.passwordLabel') || 'Password'}</label>
                        <input
                            type="password"
                            className="form-control"
                            autoFocus
                            required
                            placeholder="••••••••"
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
                            {loading ? (t('login.authenticating', { tenant }) || 'Authenticating...') : 'Re-authenticate'}
                        </button>
                        <button
                            type="button"
                            className="reauth-signout-btn"
                            onClick={onSignOut}
                        >
                            {t('app.signOut') || 'Sign Out'} / Switch Account
                        </button>
                    </div>
                </form>
            </div>
        </div>
    );
}
