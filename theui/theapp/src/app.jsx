import React, { useState, useEffect } from 'react';
import { uiModels } from './services/metadata.js';
import { clearTenantSchemaCache } from './services/entityMetadata.js';
import { getTenantMnemonic, getTenantRecord, fetchTenantRecord, startTenantHeartbeat, isTenantActive } from './services/tenant.js';
import { setSessionCallbacks, apiSavePreferences, apiGetSession, apiLogout, broadcastSessionEvent, SESSION_CHANNEL } from './services/apiClient.js';
import { generateConversationId } from './services/localAgent.js';
import { I18nProvider, useI18n } from './services/i18n.jsx';
import Login from './components/Login.jsx';
import WorkspaceShell from './components/WorkspaceShell.jsx';
import AppHeader from './components/AppHeader.jsx';
import ReauthModal from './components/ReauthModal.jsx';
import ChangePasswordModal from './components/ChangePasswordModal.jsx';
import ErrorBoundary from './components/ErrorBoundary.jsx';
import ThemeBar, { THEME_STOPS } from './components/ThemeBar.jsx';
import OlapAgentWindow from './components/olapagent/OlapAgentWindow.jsx';
import { olapApi } from './components/olapagent/olapApi.js';

const VALID_THEMES = ['light', 'warm', 'dim', 'dark', 'midnight'];

function AppContent() {
    const { t, locale, setLocale, supportedLocales, formatTime } = useI18n();
    const [session, setSession] = useState(null);
    const [reauthOpen, setReauthOpen] = useState(false);
    const [reauthReason, setReauthReason] = useState('expired');
    const [changePwdOpen, setChangePwdOpen] = useState(false);
    const [loginNotice, setLoginNotice] = useState('');
    const [theme, setTheme] = useState('light');
    const tenant = getTenantMnemonic();
    const [tenantRecord, setTenantRecord] = useState(() => getTenantRecord());
    const [hasOlapTools, setHasOlapTools] = useState(false);
    const isOlapWindow = typeof window !== 'undefined' && (
        window.location.pathname.replace(/\/+$/, '').endsWith('/olap-agent') ||
        new URLSearchParams(window.location.search).get('view') === 'olap-agent'
    );

    // Dynamically synchronize theme with document data-theme attribute and broadcast to other windows
    useEffect(() => {
        if (isOlapWindow) return;
        document.documentElement.setAttribute('data-theme', theme);
        if (typeof BroadcastChannel !== 'undefined') {
            const ch = new BroadcastChannel(SESSION_CHANNEL);
            ch.postMessage({ type: 'THEME_CHANGED', theme });
            ch.close();
        }
    }, [theme, isOlapWindow]);

    // Sync React theme and cross-window password/session events via BroadcastChannel (no localStorage)
    useEffect(() => {
        if (isOlapWindow || typeof BroadcastChannel === 'undefined') return undefined;
        const ch = new BroadcastChannel(SESSION_CHANNEL);
        ch.onmessage = (evt) => {
            const msgType = evt?.data?.type;
            if (msgType === 'THEME_REQUEST') {
                ch.postMessage({ type: 'THEME_CHANGED', theme });
            } else if (msgType === 'PASSWORD_CHANGED') {
                setChangePwdOpen(false);
                setReauthReason('password_changed');
                setReauthOpen(true);
            } else if (msgType === 'SESSION_RESUMED') {
                setReauthOpen(false);
                setReauthReason('expired');
                const nextTtl = evt?.data?.ttl;
                if (typeof nextTtl === 'number' && nextTtl > 0) {
                    setSession(prev => prev ? ({
                        ...prev,
                        ttl: nextTtl,
                        expiresAt: Date.now() + nextTtl * 1000
                    }) : null);
                }
            } else if (msgType === 'SESSION_RENEWED') {
                const nextTtl = evt?.data?.ttl;
                if (typeof nextTtl === 'number' && nextTtl > 0) {
                    setSession(prev => prev ? ({
                        ...prev,
                        ttl: nextTtl,
                        expiresAt: Date.now() + nextTtl * 1000
                    }) : null);
                }
            }
        };
        return () => ch.close();
    }, [isOlapWindow, theme]);

    const handleMainThemeChange = (nextTheme) => {
        if (!VALID_THEMES.includes(nextTheme)) return;
        setTheme(nextTheme);
        if (session?.tenantMnemonic) {
            apiSavePreferences({ mainTheme: nextTheme }, session.tenantMnemonic).catch(() => {});
        }
    };

    const toggleTheme = () => {
        const curIdx = THEME_STOPS.findIndex(s => s.id === theme);
        const nextIdx = (curIdx + 1) % THEME_STOPS.length;
        handleMainThemeChange(THEME_STOPS[nextIdx].id);
    };

    // Bootstrap existing SSO / cookie session on initial load and surface any ?sso_error=
    useEffect(() => {
        if (isOlapWindow || !tenant || session) return undefined;
        let active = true;
        if (typeof window !== 'undefined') {
            const params = new URLSearchParams(window.location.search);
            const ssoErr = params.get('sso_error');
            if (ssoErr) {
                setLoginNotice(ssoErr);
                params.delete('sso_error');
                const nextSearch = params.toString();
                const cleanUrl = window.location.pathname + (nextSearch ? `?${nextSearch}` : '') + window.location.hash;
                window.history.replaceState({}, '', cleanUrl);
                return undefined;
            }
        }
        apiGetSession(tenant).then((res) => {
            if (active && res?.user && res?.loginSessionId) {
                handleLogin(res.user, locale, tenant, res.modules, res.ttl, res.loginSessionId);
            }
        });
        return () => { active = false; };
    }, [tenant, isOlapWindow]);

    // Dynamically update document title to active tenant mnemonic: <mnemonic>:valluvapp - TheApp
    useEffect(() => {
        const activeMnemonic = (session?.tenantMnemonic || tenant || '').trim().toLowerCase();
        document.title = activeMnemonic ? `${activeMnemonic}:valluvapp - TheApp` : 'valluvapp - TheApp';
    }, [session?.tenantMnemonic, tenant, isOlapWindow]);

    // Hook session state to API client (sliding renewals and 401 unauth)
    useEffect(() => {
        if (isOlapWindow) return undefined;
        setSessionCallbacks({
            onUnauthorized: () => {
                if (session) setReauthOpen(true);
            },
            onRenew: (ttl) => {
                setSession(prev => prev ? ({
                    ...prev,
                    ttl,
                    expiresAt: Date.now() + ttl * 1000
                }) : null);
                broadcastSessionEvent('SESSION_RENEWED', { ttl });
            }
        });
        return () => setSessionCallbacks({});
    }, [session, isOlapWindow]);

    // Dynamically inject per-tenant theme stylesheet and set data-tenant attribute
    useEffect(() => {
        const activeTenant = session?.tenantMnemonic || tenant;
        if (activeTenant) {
            document.documentElement.setAttribute('data-tenant', activeTenant.toLowerCase());
            const linkId = 'tenant-theme-override';
            let link = document.getElementById(linkId);
            if (!link) {
                link = document.createElement('link');
                link.id = linkId;
                link.rel = 'stylesheet';
                document.head.appendChild(link);
            }
            link.href = `/tenants/${activeTenant.toLowerCase()}/theme.css`;
        }
    }, [session?.tenantMnemonic, tenant]);

    // Check whether user has at least one entitled OLAP analytical tool
    useEffect(() => {
        if (!session?.tenantMnemonic || isOlapWindow) {
            setHasOlapTools(false);
            return;
        }
        let active = true;
        olapApi.listTools(session.tenantMnemonic)
            .then((res) => {
                if (active) setHasOlapTools(Array.isArray(res?.tools) && res.tools.length > 0);
            })
            .catch(() => {
                if (active) setHasOlapTools(false);
            });
        return () => { active = false; };
    }, [session?.tenantMnemonic, session?.userId, isOlapWindow]);

    const handleTenantInactive = (msg) => {
        clearTenantSchemaCache();
        broadcastSessionEvent('LOGOUT');
        setSession(null);
        setReauthOpen(false);
        setLoginNotice(msg || 'Tenant subscription has expired or tenant is inactive.');
    };

    // Monitor tenant validity: upfront load (depth=0) and 5-minute periodic heartbeat only during an active session
    useEffect(() => {
        if (!session?.tenantMnemonic || reauthOpen || (session.expiresAt && session.expiresAt <= Date.now())) {
            return;
        }
        const activeMnemonic = session.tenantMnemonic;
        let isMounted = true;

        fetchTenantRecord(activeMnemonic).then(record => {
            if (!isMounted) return;
            if (record) {
                setTenantRecord(record);
                if (!isTenantActive(record)) {
                    handleTenantInactive('Tenant subscription has expired or tenant is inactive.');
                }
            }
        });

        const stopHeartbeat = startTenantHeartbeat(activeMnemonic, (msg) => {
            if (isMounted) {
                handleTenantInactive(msg);
            }
        });

        return () => {
            isMounted = false;
            stopHeartbeat();
        };
    }, [session?.tenantMnemonic, session?.expiresAt, reauthOpen]);

    // Notify OLAP window when main session times out or resumes
    useEffect(() => {
        if (isOlapWindow) return;
        if (reauthOpen && session && reauthReason !== 'password_changed') {
            broadcastSessionEvent('SESSION_TIMEOUT');
        }
    }, [reauthOpen, reauthReason, session, isOlapWindow]);

    const handleLogin = (userData, selectedLocale, tenantMnemonic, tenantModules = [], initialTtl = null, loginSessionId = '') => {
        clearTenantSchemaCache();
        const prefs = userData?.preferences || userData?.Preferences || {};
        const effectiveLocale = (typeof prefs.locale === 'string' && prefs.locale.trim()) ? prefs.locale.trim() : selectedLocale;
        setLocale(effectiveLocale);
        if (typeof prefs.mainTheme === 'string' && VALID_THEMES.includes(prefs.mainTheme)) {
            setTheme(prefs.mainTheme);
        }
        setLoginNotice('');
        const initialModule = tenantModules.length > 0 ? tenantModules[0] : '';
        const username = userData?.username || userData?.Username || userData?.userId || userData?.UserID || 'User';
        const userId = userData?.userId || userData?.UserID || username;
        if (!loginSessionId) {
            setLoginNotice('Missing login session ID from server.');
            return;
        }
        const conversationId = generateConversationId('data', tenantMnemonic, userId);
        const ttl = typeof initialTtl === 'number' && initialTtl > 0 ? initialTtl : 900;
        setReauthOpen(false);
        broadcastSessionEvent('SESSION_RESUMED', { ttl });
        setSession({
            user: username,
            userId: userId,
            tenantMnemonic: tenantMnemonic,
            loginSessionId: loginSessionId,
            conversationId: conversationId,
            role: userData?.role || userData?.Role || 'USER',
            authProvider: userData?.authProvider || 'local',
            locale: effectiveLocale,
            preferences: prefs,
            modules: tenantModules,
            activeModule: initialModule,
            loginTime: formatTime(new Date()),
            ttl: ttl,
            expiresAt: Date.now() + ttl * 1000
        });
    };

    const handleLogout = async () => {
        clearTenantSchemaCache();
        const activeMnemonic = session?.tenantMnemonic || tenant;
        await apiLogout(activeMnemonic);
        broadcastSessionEvent('LOGOUT');
        setSession(null);
        setReauthOpen(false);
        setLoginNotice('');
    };

    const openOlapAgent = () => {
        const activeTenant = session?.tenantMnemonic || tenant;
        if (!activeTenant) return;
        const url = `/${encodeURIComponent(activeTenant)}/theapp/?view=olap-agent`;
        window.open(url, `valluvapp_olap_${activeTenant}`, 'noopener,width=1280,height=840');
    };

    const handleModuleChange = (newModule) => {
        if (!session || newModule === session.activeModule) return;
        const confirmSwitch = window.confirm(
            t('app.switchModuleConfirm', { module: newModule.toUpperCase() })
        );
        if (confirmSwitch) {
            setSession(prev => ({ ...prev, activeModule: newModule }));
        }
    };

    const handleLocaleChange = (newLocale) => {
        setLocale(newLocale);
        setSession(prev => prev ? ({ ...prev, locale: newLocale }) : null);
        if (session?.tenantMnemonic) {
            apiSavePreferences({ locale: newLocale }, session.tenantMnemonic).catch(() => {});
        }
        if (typeof BroadcastChannel !== 'undefined') {
            try {
                const ch = new BroadcastChannel(SESSION_CHANNEL);
                ch.postMessage({ type: 'LOCALE_CHANGED', locale: newLocale });
                ch.close();
            } catch (_) {}
        }
    };

    if (isOlapWindow) {
        return (
            <ErrorBoundary title="Jeeboombaa Analytics Error">
                <OlapAgentWindow
                    tenant={tenant}
                    user={session ? { username: session.user, user_id: session.userId, role: session.role } : undefined}
                />
            </ErrorBoundary>
        );
    }

    return (
        <React.Fragment>
            {session && (
                <AppHeader
                    tenantRecord={tenantRecord}
                    tenantMnemonic={session.tenantMnemonic || tenant}
                    modules={session.modules}
                    activeModule={session.activeModule}
                    onModuleChange={handleModuleChange}
                    onLocaleChange={handleLocaleChange}
                    extraActions={hasOlapTools ? (
                        <button
                            type="button"
                            className="olap-launch-btn"
                            onClick={openOlapAgent}
                            title={t('app.jeeboombaaAnalyticsTitle') || 'Launch Jeeboombaa Analytics in a new window'}
                        >
                            <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
                                <line x1="18" y1="20" x2="18" y2="10" />
                                <line x1="12" y1="20" x2="12" y2="4" />
                                <line x1="6" y1="20" x2="6" y2="14" />
                            </svg>
                            <span>{t('app.jeeboombaaAnalyticsBtn') || 'Jeeboombaa Analytics'}</span>
                        </button>
                    ) : null}
                    userDisplayName={session.user}
                    expiresAt={session.expiresAt}
                    ttl={session.ttl}
                    onExpire={() => {
                        setReauthReason('expired');
                        setReauthOpen(true);
                    }}
                    onSignOut={handleLogout}
                    onChangePassword={session.authProvider !== 'oidc' ? () => setChangePwdOpen(true) : null}
                />
            )}

            {!session ? (
                <div className="fullscreen-container">
                    <Login onLogin={handleLogin} loginNotice={loginNotice} theme={theme} onChangeTheme={handleMainThemeChange} onToggleTheme={toggleTheme} />
                </div>
            ) : (
                <div className="main-container">
                    <ErrorBoundary title="Workspace Error">
                        <WorkspaceShell session={session} uiModels={uiModels} theme={theme} onChangeTheme={handleMainThemeChange} onToggleTheme={toggleTheme} />
                    </ErrorBoundary>
                </div>
            )}

            <ChangePasswordModal
                isOpen={changePwdOpen && !!session}
                userId={session?.userId || session?.user}
                tenant={session?.tenantMnemonic || tenant}
                mode="voluntary"
                onSuccess={() => {
                    setChangePwdOpen(false);
                    setReauthReason('password_changed');
                    setReauthOpen(true);
                    broadcastSessionEvent('PASSWORD_CHANGED');
                }}
                onClose={() => setChangePwdOpen(false)}
            />

            <ReauthModal
                isOpen={reauthOpen && !!session}
                userId={session?.userId || session?.user}
                user={session?.user}
                tenant={session?.tenantMnemonic || tenant}
                authProvider={session?.authProvider || 'local'}
                reason={reauthReason}
                onSuccess={(res) => {
                    setReauthOpen(false);
                    setReauthReason('expired');
                    const ttl = res?.ttl || 900;
                    broadcastSessionEvent('SESSION_RESUMED', { ttl });
                    setSession(prev => prev ? ({
                        ...prev,
                        ttl,
                        expiresAt: Date.now() + ttl * 1000
                    }) : null);
                }}
                onSignOut={() => {
                    setReauthOpen(false);
                    setReauthReason('expired');
                    handleLogout();
                }}
            />

            <footer className="footer-bar">
                <div>{t('app.copyright')}</div>
            </footer>
        </React.Fragment>
    );
}

export default function App() {
    return (
        <I18nProvider>
            <AppContent />
        </I18nProvider>
    );
}
