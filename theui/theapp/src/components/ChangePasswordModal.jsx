import React, { useState, useEffect } from 'react';
import { apiChangePassword } from '../services/apiClient.js';
import { useI18n } from '../services/i18n.jsx';
import PasswordInput from './PasswordInput.jsx';

export default function ChangePasswordModal({
    isOpen,
    userId = '',
    tenant = '',
    mode = 'voluntary',
    initialCurrentPassword = '',
    onSuccess,
    onClose
}) {
    const { t } = useI18n();
    const [currentPassword, setCurrentPassword] = useState(initialCurrentPassword || '');
    const [newPassword, setNewPassword] = useState('');
    const [confirmPassword, setConfirmPassword] = useState('');
    const [loading, setLoading] = useState(false);
    const [error, setError] = useState('');

    useEffect(() => {
        if (isOpen) {
            setCurrentPassword(initialCurrentPassword || '');
            setNewPassword('');
            setConfirmPassword('');
            setError('');
        }
    }, [isOpen, initialCurrentPassword]);

    if (!isOpen) return null;

    const isExpiredMode = mode === 'expired';

    const handleSubmit = async (e) => {
        e.preventDefault();
        setError('');

        if (!currentPassword || !newPassword || !confirmPassword) {
            setError(t('changePassword.errorAllRequired'));
            return;
        }
        if (newPassword.length < 8) {
            setError(t('changePassword.errorMinLength'));
            return;
        }
        if (newPassword !== confirmPassword) {
            setError(t('changePassword.errorMismatch'));
            return;
        }
        if (newPassword === currentPassword) {
            setError(t('changePassword.errorSamePassword'));
            return;
        }

        setLoading(true);
        try {
            const res = await apiChangePassword(userId, currentPassword, newPassword, tenant);
            setCurrentPassword('');
            setNewPassword('');
            setConfirmPassword('');
            setError('');
            if (onSuccess) onSuccess(res);
        } catch (err) {
            setError(err.message || t('changePassword.errorFailed'));
        } finally {
            setLoading(false);
        }
    };

    return (
        <div className="reauth-modal-overlay" role="dialog" aria-modal="true" aria-labelledby="change-pwd-title">
            <div className="reauth-modal-card">
                <h3 id="change-pwd-title">
                    {isExpiredMode ? t('changePassword.expiredTitle') : t('changePassword.title')}
                </h3>
                <p>
                    {isExpiredMode
                        ? t('changePassword.expiredDesc', { userId })
                        : t('changePassword.voluntaryDesc', { userId })}
                </p>
                {error && (
                    <div className="alert-banner alert-danger">
                        ⚠️ {error}
                    </div>
                )}
                <form onSubmit={handleSubmit}>
                    <div className="form-group">
                        <label>{t('login.usernameLabel')}</label>
                        <input
                            type="text"
                            className="form-control"
                            value={userId}
                            disabled
                            style={{ opacity: 0.7, cursor: 'not-allowed' }}
                        />
                    </div>
                    <div className="form-group">
                        <label>{t('changePassword.currentPasswordLabel')}</label>
                        <PasswordInput
                            className="form-control"
                            required
                            autoFocus={!initialCurrentPassword}
                            autoComplete="current-password"
                            placeholder="••••••••"
                            value={currentPassword}
                            onChange={(e) => setCurrentPassword(e.target.value)}
                        />
                    </div>
                    <div className="form-group">
                        <label>{t('changePassword.newPasswordLabel')}</label>
                        <PasswordInput
                            className="form-control"
                            required
                            autoFocus={!!initialCurrentPassword}
                            autoComplete="new-password"
                            placeholder="••••••••"
                            value={newPassword}
                            onChange={(e) => setNewPassword(e.target.value)}
                        />
                    </div>
                    <div className="form-group">
                        <label>{t('changePassword.confirmPasswordLabel')}</label>
                        <PasswordInput
                            className="form-control"
                            required
                            autoComplete="new-password"
                            placeholder="••••••••"
                            value={confirmPassword}
                            onChange={(e) => setConfirmPassword(e.target.value)}
                        />
                    </div>
                    <div className="reauth-modal-actions">
                        <button
                            type="submit"
                            className="btn"
                            disabled={loading}
                            style={{ opacity: loading ? 0.7 : 1 }}
                        >
                            {loading ? t('changePassword.submitting') : t('changePassword.submitBtn')}
                        </button>
                        {onClose && (
                            <button
                                type="button"
                                className="reauth-signout-btn"
                                onClick={onClose}
                                disabled={loading}
                            >
                                {t('changePassword.cancelBtn')}
                            </button>
                        )}
                    </div>
                </form>
            </div>
        </div>
    );
}
