import React, { useState, useEffect, useCallback } from 'react';
import { I18nProvider, useI18n } from './services/i18n.jsx';
import { configureSelfApi, selfApi } from './services/selfApi.js';
import AuthView from './components/AuthView.jsx';
import SidebarRail from './components/SidebarRail.jsx';
import ChatStage from './components/ChatStage.jsx';
import RecordsStage from './components/RecordsStage.jsx';
import SupportStage from './components/SupportStage.jsx';
import ProfileStage from './components/ProfileStage.jsx';
import ReauthModal from './components/ReauthModal.jsx';
import ThemeBar from './components/ThemeBar.jsx';
import { MenuIcon, ChatIcon, ArrowLeftIcon } from './components/Icons.jsx';
import { SUPPORTED_LOCALES } from './locales/index.js';

function parseMnemonicFromPath() {
  const parts = String(window.location.pathname || '').split('/').filter(Boolean);
  if (parts.length > 0 && parts[0] !== 'theself' && parts[0] !== 'api' && !/^sys/i.test(parts[0])) {
    return parts[0];
  }
  return '';
}

function SelfCareShell({ mnemonic }) {
  const { locale, setLocale, t, resolveGridLabel } = useI18n();
  const [theme, setTheme] = useState(() => localStorage.getItem('vapp_self_theme') || 'light');
  const [info, setInfo] = useState(null);
  const [me, setMe] = useState(null);
  const [loading, setLoading] = useState(true);
  const [ttlSeconds, setTtlSeconds] = useState(null);
  const [reauthOpen, setReauthOpen] = useState(false);

  // Two-column responsive navigation state
  const [railCollapsed, setRailCollapsed] = useState(false);
  const [mobileDrawerOpen, setMobileDrawerOpen] = useState(false);
  const [activeView, setActiveView] = useState('chat'); // 'chat' | 'records' | 'support' | 'profile'
  const [activeConvId, setActiveConvId] = useState('');
  const [conversations, setConversations] = useState([]);
  const [activeEntity, setActiveEntity] = useState('');
  const [activeRecordId, setActiveRecordId] = useState(null);
  const [activeSrId, setActiveSrId] = useState(null);
  const [composeSr, setComposeSr] = useState(false);
  const [prelinkedTarget, setPrelinkedTarget] = useState(null);
  const [chatReturnConvId, setChatReturnConvId] = useState(null);

  useEffect(() => {
    const cleanMnemonic = (mnemonic || '').trim().toLowerCase();
    document.title = cleanMnemonic ? `${cleanMnemonic}:valluvapp - TheSelf` : 'valluvapp - TheSelf';
  }, [mnemonic]);

  useEffect(() => {
    document.documentElement.setAttribute('data-theme', theme);
    localStorage.setItem('vapp_self_theme', theme);
  }, [theme]);

  // Dynamically load optional per-tenant CSS branding
  useEffect(() => {
    if (!mnemonic) return;
    const id = 'vapp-self-tenant-theme';
    let link = document.getElementById(id);
    if (!link) {
      link = document.createElement('link');
      link.id = id;
      link.rel = 'stylesheet';
      document.head.appendChild(link);
    }
    link.href = `/tenants/${encodeURIComponent(mnemonic)}/theme.css`;
  }, [mnemonic]);

  const handleTtlUpdate = useCallback((sec) => {
    setTtlSeconds(sec);
  }, []);

  const handleUnauthorized = useCallback(() => {
    setReauthOpen(true);
  }, []);

  useEffect(() => {
    configureSelfApi({
      mnemonic,
      locale,
      onTtl: handleTtlUpdate,
      onUnauth: handleUnauthorized
    });
  }, [mnemonic, locale, handleTtlUpdate, handleUnauthorized]);

  // Countdown tick
  useEffect(() => {
    if (!me || ttlSeconds === null) return;
    const id = setInterval(() => {
      setTtlSeconds((prev) => (prev !== null && prev > 0 ? prev - 1 : prev));
    }, 1000);
    return () => clearInterval(id);
  }, [me, ttlSeconds !== null]);

  const loadConversations = useCallback(() => {
    selfApi
      .listConversations()
      .then((res) => {
        const list = Array.isArray(res?.records) ? res.records : (Array.isArray(res) ? res : []);
        setConversations(list);
      })
      .catch(() => {});
  }, []);

  const hydrateSession = useCallback(async () => {
    try {
      const meData = await selfApi.getMe();
      setMe(meData);
      setReauthOpen(false);
      const prefs = meData?.user?.preferences || {};
      if (prefs.mainTheme || prefs.theme) setTheme(prefs.mainTheme || prefs.theme);
      if (prefs.locale && !sessionStorage.getItem('vapp_self_locale')) setLocale(prefs.locale);

      if (meData?.chat?.enabled) {
        loadConversations();
        setActiveView('chat');
      } else {
        setActiveView('records');
        setActiveEntity(meData?.root?.entity || '');
      }
      return true;
    } catch {
      setMe(null);
      return false;
    }
  }, [loadConversations, setLocale]);

  useEffect(() => {
    if (!mnemonic) {
      setLoading(false);
      return undefined;
    }
    let cancelled = false;
    setLoading(true);
    selfApi
      .getInfo()
      .then(async (inf) => {
        if (cancelled) return;
        setInfo(inf);
        if (inf?.defaultLocale && !sessionStorage.getItem('vapp_self_locale')) {
          setLocale(inf.defaultLocale);
        }
        await hydrateSession();
      })
      .catch(() => {})
      .finally(() => {
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [mnemonic]);

  const handleChangeTheme = (nextTheme) => {
    setTheme(nextTheme);
    if (me) {
      selfApi.savePreferences({ mainTheme: nextTheme, theme: nextTheme }).catch(() => {});
    }
  };

  const handleLogout = async () => {
    try {
      await selfApi.logout();
    } catch {
      // ignore
    }
    setMe(null);
    setReauthOpen(false);
    setTtlSeconds(null);
    setConversations([]);
    setChatReturnConvId(null);
  };

  const closeDrawer = () => setMobileDrawerOpen(false);

  const openEntity = (entity, recId = null, { fromChat = false, preserveOrigin = false } = {}) => {
    if (fromChat) {
      setChatReturnConvId(activeConvId || '');
    } else if (!preserveOrigin) {
      setChatReturnConvId(null);
    }
    setActiveView('records');
    setActiveEntity(entity);
    setActiveRecordId(recId);
    closeDrawer();
  };

  const openSupport = (srId = null, compose = false, linkTarget = null, { fromChat = false, preserveOrigin = false } = {}) => {
    if (fromChat) {
      setChatReturnConvId(activeConvId || '');
    } else if (!preserveOrigin) {
      setChatReturnConvId(null);
    }
    setActiveView('support');
    setActiveSrId(srId);
    setComposeSr(compose);
    setPrelinkedTarget(linkTarget);
    closeDrawer();
  };

  const handleReturnToChat = useCallback(() => {
    if (chatReturnConvId !== null) {
      setActiveConvId(chatReturnConvId);
    }
    setChatReturnConvId(null);
    setActiveView('chat');
  }, [chatReturnConvId]);

  if (!mnemonic) {
    return (
      <div className="sc-auth-page">
        <div className="sc-auth-toolbar">
          <ThemeBar theme={theme} onChangeTheme={setTheme} popover />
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
          <h1>{t('auth.missingTenantTitle')}</h1>
          <p className="sc-muted">
            {t('auth.missingTenantDesc')} <code>/&lt;mnemonic&gt;/theself/</code>.
          </p>
        </div>
      </div>
    );
  }

  if (loading) {
    return (
      <div className="sc-auth-page">
        <p className="sc-muted">{t('common.loading')}</p>
      </div>
    );
  }

  if (!me) {
    return (
      <AuthView
        info={info}
        theme={theme}
        onChangeTheme={handleChangeTheme}
        onLoginSuccess={() => hydrateSession()}
      />
    );
  }

  const brandName = info?.brandName || info?.name || t('app.title');
  const stageTitle =
    activeView === 'chat'
      ? brandName
      : activeView === 'records'
      ? resolveGridLabel(`${me?.root?.module}.${activeEntity}._label`, activeEntity)
      : activeView === 'support'
      ? t('support.title')
      : t('profile.title');

  return (
    <div className={`sc-shell ${railCollapsed ? 'rail-collapsed' : ''} ${mobileDrawerOpen ? 'mobile-drawer-open' : ''}`}>
      <div className="sc-drawer-backdrop" onClick={closeDrawer} />

      <SidebarRail
        brandName={brandName}
        me={me}
        conversations={conversations}
        activeView={activeView}
        activeConversationId={activeConvId}
        activeEntity={activeEntity}
        ttlSeconds={ttlSeconds}
        theme={theme}
        onChangeTheme={handleChangeTheme}
        onNewChat={() => {
          setChatReturnConvId(null);
          setActiveConvId('');
          setActiveView('chat');
          closeDrawer();
        }}
        onSelectConversation={(cid) => {
          setChatReturnConvId(null);
          setActiveConvId(cid);
          setActiveView('chat');
          closeDrawer();
        }}
        onDeleteConversation={async (cid) => {
          try {
            await selfApi.deleteConversation(cid);
            setConversations((prev) => prev.filter((c) => (c.ConversationId || c.Id) !== cid));
            if (activeConvId === cid) setActiveConvId('');
          } catch {
            // ignore
          }
        }}
        onSelectEntity={(ent, recId) => openEntity(ent, recId)}
        onOpenSupport={() => openSupport(null, false, null)}
        onOpenRaiseSR={() => openSupport(null, true, null)}
        onOpenProfile={() => {
          setChatReturnConvId(null);
          setActiveView('profile');
          closeDrawer();
        }}
        onCollapse={() => {
          setRailCollapsed(true);
          setMobileDrawerOpen(false);
        }}
        onLogout={handleLogout}
      />

      <main className="sc-main">
        <header className="sc-topbar">
          <div className="sc-topbar-left">
            <button
              type="button"
              className="sc-icon-btn"
              onClick={() => {
                if (window.innerWidth < 768) {
                  setMobileDrawerOpen((v) => !v);
                } else {
                  setRailCollapsed((v) => !v);
                }
              }}
              aria-label={t('nav.expandSidebar')}
              title={t('nav.expandSidebar')}
            >
              <MenuIcon />
            </button>
            <strong style={{ whiteSpace: 'nowrap', overflow: 'hidden', textOverflow: 'ellipsis' }}>
              {stageTitle}
            </strong>
          </div>
          {me?.chat?.enabled && activeView !== 'chat' && (
            chatReturnConvId !== null ? (
              <button
                type="button"
                className="sc-btn sc-btn-ghost sc-btn-sm"
                onClick={handleReturnToChat}
              >
                <ArrowLeftIcon size={14} />
                <ChatIcon size={14} />
                <span>{t('nav.backToChat')}</span>
              </button>
            ) : (
              <button
                type="button"
                className="sc-btn sc-btn-sm"
                onClick={() => setActiveView('chat')}
              >
                <ChatIcon size={14} />
                <span>{t('nav.newChat')}</span>
              </button>
            )
          )}
        </header>

        {activeView === 'chat' && me?.chat?.enabled && (
          <ChatStage
            me={me}
            conversationId={activeConvId}
            onConversationCreated={(cid) => {
              if (cid) setActiveConvId(cid);
              loadConversations();
            }}
            onOpenRecord={(ent, id) => openEntity(ent, id, { fromChat: true })}
            onOpenSR={(srId) => openSupport(srId, false, null, { fromChat: true })}
            onOpenRaiseSR={(ent, id) => openSupport(null, true, { entity: ent, id }, { fromChat: true })}
          />
        )}

        {activeView === 'records' && (
          <RecordsStage
            entity={activeEntity}
            selectedId={activeRecordId}
            onSelectId={(id) => setActiveRecordId(id)}
            onNavigateEntity={(ent) => openEntity(ent, null, { preserveOrigin: true })}
            onOpenSR={(srId) => openSupport(srId, false, null, { preserveOrigin: true })}
            onRaiseSR={(ent, id) => openSupport(null, true, { entity: ent, id }, { preserveOrigin: true })}
            onBackToChat={chatReturnConvId !== null ? handleReturnToChat : null}
          />
        )}

        {activeView === 'support' && (
          <SupportStage
            me={me}
            selectedSrId={activeSrId}
            initialCompose={composeSr}
            prelinkedTarget={prelinkedTarget}
            onSelectSrId={(id) => {
              setActiveSrId(id);
              setComposeSr(false);
            }}
            onSrChanged={() => {
              selfApi.getMe().then((m) => setMe(m)).catch(() => {});
            }}
            onBackToChat={chatReturnConvId !== null ? handleReturnToChat : null}
          />
        )}

        {activeView === 'profile' && (
          <ProfileStage
            me={me}
            theme={theme}
            ttlSeconds={ttlSeconds}
            onChangeTheme={handleChangeTheme}
            onPasswordChanged={handleLogout}
          />
        )}
      </main>

      {reauthOpen && (
        <ReauthModal
          loginId={me?.user?.loginId}
          onSuccess={() => setReauthOpen(false)}
          onLogout={handleLogout}
        />
      )}
    </div>
  );
}

export default function App() {
  const mnemonic = parseMnemonicFromPath();
  return (
    <I18nProvider>
      <SelfCareShell mnemonic={mnemonic} />
    </I18nProvider>
  );
}
