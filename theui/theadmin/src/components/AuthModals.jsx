import React, { useState, useEffect } from 'react';
import { adminLogin, adminChangePassword } from '../api.js';
import { useI18n } from '../services/i18n.jsx';
import PasswordInput from './PasswordInput.jsx';

export function ChangePasswordModal({
  isOpen,
  mnemonic,
  userId,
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

  const handleSubmit = async (e) => {
    e.preventDefault();
    setError('');
    if (!currentPassword || !newPassword || !confirmPassword) {
      setError(t('auth.errorAllRequired'));
      return;
    }
    if (newPassword.length < 8) {
      setError(t('auth.errorMinLength'));
      return;
    }
    if (newPassword !== confirmPassword) {
      setError(t('auth.errorMismatch'));
      return;
    }
    if (newPassword === currentPassword) {
      setError(t('auth.errorSamePassword'));
      return;
    }
    setLoading(true);
    try {
      const res = await adminChangePassword(mnemonic, userId, currentPassword, newPassword);
      if (onSuccess) onSuccess(res);
    } catch (err) {
      setError(err.message || t('auth.errorUpdateFailed'));
    } finally {
      setLoading(false);
    }
  };

  return (
    <div className="adm-modal-overlay" role="dialog" aria-modal="true">
      <div className="adm-modal" style={{ maxWidth: 440 }}>
        <h3>{mode === 'expired' ? t('auth.expiredPwdTitle') : t('auth.changePwdTitle')}</h3>
        <p>
          {mode === 'expired'
            ? t('auth.expiredPwdDesc', { userId })
            : t('auth.voluntaryPwdDesc', { userId })}
        </p>
        {error && <div className="adm-alert adm-alert-danger">{error}</div>}
        <form onSubmit={handleSubmit}>
          <div className="adm-field">
            <label>{t('auth.adminUserIdLabel')}</label>
            <input className="adm-input" value={userId} disabled />
          </div>
          <div className="adm-field">
            <label>{t('auth.currentPasswordLabel')}</label>
            <PasswordInput
              className="adm-input"
              required
              autoFocus={!initialCurrentPassword}
              value={currentPassword}
              onChange={(e) => setCurrentPassword(e.target.value)}
            />
          </div>
          <div className="adm-field">
            <label>{t('auth.newPasswordLabel')}</label>
            <PasswordInput
              className="adm-input"
              required
              autoFocus={!!initialCurrentPassword}
              value={newPassword}
              onChange={(e) => setNewPassword(e.target.value)}
            />
          </div>
          <div className="adm-field">
            <label>{t('auth.confirmPasswordLabel')}</label>
            <PasswordInput
              className="adm-input"
              required
              value={confirmPassword}
              onChange={(e) => setConfirmPassword(e.target.value)}
            />
          </div>
          <div className="adm-modal-footer">
            {onClose && (
              <button type="button" className="adm-btn adm-btn-secondary" onClick={onClose} disabled={loading}>
                {t('common.cancel')}
              </button>
            )}
            <button type="submit" className="adm-btn" disabled={loading}>
              {loading ? t('auth.updatingBtn') : t('auth.updatePasswordBtn')}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
}

export function ReauthModal({ isOpen, mnemonic, userId, reason = 'expired', onSuccess, onSignOut }) {
  const { t } = useI18n();
  const [password, setPassword] = useState('');
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');

  useEffect(() => {
    if (isOpen) {
      setPassword('');
      setError('');
    }
  }, [isOpen, reason]);

  if (!isOpen) return null;

  const handleSubmit = async (e) => {
    e.preventDefault();
    setError('');
    if (!password) {
      setError(t('auth.errorEnterPassword'));
      return;
    }
    setLoading(true);
    try {
      const res = await adminLogin(mnemonic, userId, password);
      if (onSuccess) onSuccess(res);
    } catch (err) {
      setError(err.message || t('login.errorAuthFailed'));
    } finally {
      setLoading(false);
    }
  };

  return (
    <div className="adm-modal-overlay" role="dialog" aria-modal="true">
      <div className="adm-modal" style={{ maxWidth: 420 }}>
        <h3>{reason === 'password_changed' ? t('auth.reauthPwdChangedTitle') : t('auth.reauthExpiredTitle')}</h3>
        <p>
          {reason === 'password_changed'
            ? t('auth.reauthPwdChangedDesc', { userId })
            : t('auth.reauthExpiredDesc', { userId })}
        </p>
        {error && <div className="adm-alert adm-alert-danger">{error}</div>}
        <form onSubmit={handleSubmit}>
          <div className="adm-field">
            <label>{t('auth.adminUserIdLabel')}</label>
            <input className="adm-input" value={userId} disabled />
          </div>
          <div className="adm-field">
            <label>{t('login.passwordLabel')}</label>
            <PasswordInput
              className="adm-input"
              required
              autoFocus
              value={password}
              onChange={(e) => setPassword(e.target.value)}
            />
          </div>
          <div className="adm-modal-footer">
            <button type="button" className="adm-btn adm-btn-secondary" onClick={onSignOut}>
              {t('app.signOut')}
            </button>
            <button type="submit" className="adm-btn" disabled={loading}>
              {loading ? t('auth.authenticatingBtn') : t('auth.unlockBtn')}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
}
