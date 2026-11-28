import React, { useState, useEffect } from 'react';
import { uiModels } from './services/metadata.js';
import { getTenantMnemonic, getTenantRecord, fetchTenantRecord, startTenantHeartbeat, isTenantActive } from './services/tenant.js';
import { setSessionCallbacks, apiSavePreferences } from './services/apiClient.js';
import { generateConversationId } from './services/localAgent.js';
import { I18nProvider, useI18n } from './services/i18n.jsx';
import Login from './components/Login.jsx';
import WorkspaceShell from './components/WorkspaceShell.jsx';
import AppHeader from './components/AppHeader.jsx';
import ReauthModal from './components/ReauthModal.jsx';
import ErrorBoundary from './components/ErrorBoundary.jsx';
import ThemeBar, { THEME_STOPS } from './components/ThemeBar.jsx';
import OlapAgentWindow from './components/olapagent/OlapAgentWindow.jsx';
import { olapApi } from './components/olapagent/olapApi.js';

const VALID_THEMES = ['light', 'warm', 'dim', 'dark', 'midnight'];

function AppContent() {
    const { t, locale, setLocale, supportedLocales, formatTime } = useI18n();
    const [session, setSession] = useState(null);
    const [reauthOpen, setReauthOpen] = useState(false);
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
            const ch = new BroadcastChannel('valluvapp_session');
            ch.postMessage({ type: 'THEME_CHANGED', theme });
            ch.close();
        }
    }, [theme, isOlapWindow]);

    // Sync React theme state across open windows via BroadcastChannel (no localStorage)
    useEffect(() => {
        if (isOlapWindow || typeof BroadcastChannel === 'undefined') return undefined;
        const ch = new BroadcastChannel('valluvapp_session');
        ch.onmessage = (evt) => {
            if (evt?.data?.type === 'THEME_REQUEST') {
                ch.postMessage({ type: 'THEME_CHANGED', theme });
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

    // Dynamically update document title to active tenant mnemonic: valluvapp - <mnemonic>
    useEffect(() => {
        const activeMnemonic = session?.tenantMnemonic || tenant;
        document.title = activeMnemonic ? `valluvapp - ${activeMnemonic.toLowerCase()}` : 'valluvapp';
    }, [session?.tenantMnemonic, tenant]);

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

    const broadcastSessionEvent = (type) => {
        if (typeof BroadcastChannel !== 'undefined') {
            try {
                const ch = new BroadcastChannel('valluvapp_session');
                ch.postMessage({ type });
                ch.close();
            } catch (_) {}
        }
    };

    const handleTenantInactive = (msg) => {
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
        if (reauthOpen && session) {
            broadcastSessionEvent('SESSION_TIMEOUT');
        }
    }, [reauthOpen, session, isOlapWindow]);

    const handleLogin = (userData, selectedLocale, tenantMnemonic, tenantModules = [], initialTtl = null, loginSessionId = '') => {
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
        broadcastSessionEvent('SESSION_RESUMED');
        setSession({
            user: username,
            userId: userId,
            tenantMnemonic: tenantMnemonic,
            loginSessionId: loginSessionId,
            conversationId: conversationId,
            role: userData?.role || userData?.Role || 'USER',
            locale: effectiveLocale,
            preferences: prefs,
            modules: tenantModules,
            activeModule: initialModule,
            loginTime: formatTime(new Date()),
            ttl: ttl,
            expiresAt: Date.now() + ttl * 1000
        });
    };

    const handleLogout = () => {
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
                const ch = new BroadcastChannel('valluvapp_session');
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
                    onExpire={() => setReauthOpen(true)}
                    onSignOut={handleLogout}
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

            <ReauthModal
                isOpen={reauthOpen && !!session}
                userId={session?.userId || session?.user}
                user={session?.user}
                tenant={session?.tenantMnemonic || tenant}
                onSuccess={(res) => {
                    setReauthOpen(false);
                    broadcastSessionEvent('SESSION_RESUMED');
                    const ttl = res?.ttl || 900;
                    setSession(prev => prev ? ({
                        ...prev,
                        ttl,
                        expiresAt: Date.now() + ttl * 1000
                    }) : null);
                }}
                onSignOut={() => {
                    setReauthOpen(false);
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
