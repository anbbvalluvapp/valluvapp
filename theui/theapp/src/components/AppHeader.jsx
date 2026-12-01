import React, { useState, useEffect, useRef } from 'react';
import SessionTimer from './SessionTimer.jsx';
import { isTenantActive } from '../services/tenant.js';
import { useI18n } from '../services/i18n.jsx';

export default function AppHeader({
    onToggleSidebar,
    brandTag = '',
    tenantRecord = null,
    tenantMnemonic = '',
    modules = null,
    activeModule = '',
    onModuleChange = null,
    onLocaleChange = null,
    extraActions = null,
    userDisplayName = '',
    expiresAt = null,
    ttl = 900,
    onExpire = null,
    onSignOut = null,
    onChangePassword = null
}) {
    const { t, locale, supportedLocales } = useI18n();
    const [ttlPercent, setTtlPercent] = useState(100);
    const onExpireRef = useRef(onExpire);
    onExpireRef.current = onExpire;

    // 5-second interval to update user badge reverse progress bar smoothly
    useEffect(() => {
        if (!expiresAt) {
            setTtlPercent(100);
            return undefined;
        }
        const updateProgress = () => {
            const rem = Math.max(0, Math.floor((expiresAt - Date.now()) / 1000));
            const total = ttl || 900;
            const pct = Math.min(100, Math.max(0, Math.round((rem / total) * 100)));
            setTtlPercent(pct);
            if (rem <= 0 && onExpireRef.current) {
                onExpireRef.current();
            }
        };

        updateProgress();
        const interval = setInterval(updateProgress, 5000);
        return () => clearInterval(interval);
    }, [expiresAt, ttl]);

    const rawTenantName =
        tenantRecord?.BrandName ||
        tenantRecord?.brand_name ||
        tenantRecord?.Name ||
        tenantRecord?.name ||
        (tenantMnemonic ? tenantMnemonic.toUpperCase() : t('app.noTenant'));
    const cleanTenantName = rawTenantName
        ? rawTenantName.replace(/\s*\((?:Active|Inactive)\)\s*$/i, '').trim()
        : '';

    const depletedColor = ttlPercent <= 11
        ? 'rgba(239, 68, 68, 0.3)'
        : ttlPercent <= 33
            ? 'rgba(245, 158, 11, 0.25)'
            : 'rgba(148, 163, 184, 0.22)';
    const badgeBackground = `linear-gradient(to right, var(--bg-tertiary, #e2e8f0) ${ttlPercent}%, ${depletedColor} ${ttlPercent}%)`;

    return (
        <header className="header-bar">
            <div className="header-left">
                <button
                    type="button"
                    className="burger-menu"
                    onClick={onToggleSidebar || (() => window.dispatchEvent(new CustomEvent('toggle-sidebar')))}
                    title={t('app.toggleSidebar')}
                    aria-label={t('app.toggleSidebar')}
                >
                    <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round">
                        <line x1="3" y1="6" x2="21" y2="6" />
                        <line x1="3" y1="12" x2="21" y2="12" />
                        <line x1="3" y1="18" x2="21" y2="18" />
                    </svg>
                </button>
                <div className="header-brand-stack">
                    <div className="brand-title">
                        <svg className="brand-icon" width="10" height="10" viewBox="0 0 24 24" fill="currentColor">
                            <polygon points="13 2 3 14 12 14 11 22 21 10 12 10 13 2" />
                        </svg>
                        <span>VALLUVAPP{brandTag ? ` · ${brandTag}` : ''}</span>
                    </div>
                    <div className="brand-tenant-row">
                        <span
                            className={`tenant-status-dot ${isTenantActive(tenantRecord) ? 'active' : 'inactive'}`}
                            title={isTenantActive(tenantRecord) ? 'Tenant Subscription: Active' : 'Tenant Subscription: Inactive / Expired'}
                        />
                        <span className="brand-tenant" title={cleanTenantName}>
                            {cleanTenantName}
                        </span>
                    </div>
                </div>
            </div>

            <div className="header-right">
                {Array.isArray(modules) && modules.length > 0 && onModuleChange && (
                    <div className="header-stacked-field">
                        <span className="header-field-label">
                            {t('app.moduleLabel')}
                        </span>
                        <select
                            className="header-select header-select-module"
                            value={activeModule}
                            onChange={(e) => onModuleChange(e.target.value)}
                        >
                            {modules.map(m => (
                                <option key={m} value={m}>{m.toUpperCase()}</option>
                            ))}
                        </select>
                    </div>
                )}

                {onLocaleChange && (
                    <div className="header-stacked-field">
                        <span className="header-field-label">
                            {t('app.localeLabel')}
                        </span>
                        <select
                            className="header-select header-select-locale"
                            value={locale}
                            onChange={(e) => onLocaleChange(e.target.value)}
                        >
                            {supportedLocales.map(loc => (
                                <option key={loc.id} value={loc.id}>
                                    {loc.flag} {loc.native}
                                </option>
                            ))}
                        </select>
                    </div>
                )}

                <div className="header-v-divider" />

                {extraActions}

                {onSignOut && (
                    <button
                        type="button"
                        className="exit-btn"
                        onClick={onSignOut}
                        title={t('app.signOut')}
                        aria-label={t('app.signOut')}
                    >
                        <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
                            <path d="M9 21H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h4" />
                            <polyline points="16 17 21 12 16 7" />
                            <line x1="21" y1="12" x2="9" y2="12" />
                        </svg>
                    </button>
                )}

                <div
                    className="user-badge"
                    title={userDisplayName}
                    style={{
                        background: badgeBackground,
                        transition: 'background 0.6s ease'
                    }}
                >
                    <span className="user-badge-icon">
                        <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
                            <path d="M20 21v-2a4 4 0 0 0-4-4H8a4 4 0 0 0-4 4v2" />
                            <circle cx="12" cy="7" r="4" />
                        </svg>
                    </span>
                    <div className="user-badge-info">
                        <span className="user-badge-name">{userDisplayName}</span>
                        {expiresAt && <SessionTimer expiresAt={expiresAt} onExpire={onExpire} />}
                    </div>
                    {onChangePassword && (
                        <button
                            type="button"
                            className="user-change-pwd-btn"
                            onClick={onChangePassword}
                            title={t('changePassword.headerTooltip')}
                            aria-label={t('changePassword.headerTooltip')}
                        >
                            <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" strokeLinejoin="round">
                                <rect x="3.5" y="11" width="11.5" height="9.5" rx="2" />
                                <path d="M6.5 11V7.5a2.75 2.75 0 0 1 5.5 0V11" />
                                <circle cx="9.25" cy="15.75" r="1" fill="currentColor" stroke="none" />
                                <path d="M16.5 5.5a6.5 6.5 0 0 1 4 9.5" />
                                <polyline points="20.5 3.5 20.5 7.5 16.5 7.5" />
                            </svg>
                        </button>
                    )}
                </div>
            </div>
        </header>
    );
}
