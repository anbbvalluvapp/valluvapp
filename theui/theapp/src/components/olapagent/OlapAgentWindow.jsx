import React, { useEffect, useRef, useState } from 'react';
import { olapApi, formatCleanError } from './olapApi';
import OlapChartRenderer from './OlapChartRenderer';
import OlapRightPanel from './OlapRightPanel';
import AppHeader from '../AppHeader.jsx';
import ReauthModal from '../ReauthModal.jsx';
import ChangePasswordModal from '../ChangePasswordModal.jsx';
import ThemeBar from '../ThemeBar.jsx';
import { useI18n } from '../../services/i18n.jsx';
import {
  apiGetSession,
  apiGetPreferences,
  apiSavePreferences,
  apiGetAuthConfig,
  apiLogout,
  setSessionCallbacks,
  broadcastSessionEvent,
  SESSION_CHANNEL
} from '../../services/apiClient.js';
import {
  getTenantRecord,
  fetchTenantRecord,
  startTenantHeartbeat,
  isTenantActive
} from '../../services/tenant.js';
import { generateConversationId, defaultConversationTitle } from '../../services/localAgent.js';
import './OlapAgentWindow.css';

const VALID_THEMES = ['light', 'warm', 'dim', 'dark', 'midnight'];

const OLAP_TAB_PALETTES = {
  conversation: {
    accent: '#3b82f6',
    activeBg: 'linear-gradient(180deg, #1d4ed8 0%, #1e40af 100%)',
    activeBorder: '#60a5fa'
  },
  entitlements: {
    accent: '#10b981',
    activeBg: 'linear-gradient(180deg, #047857 0%, #065f46 100%)',
    activeBorder: '#34d399'
  },
  metrics: {
    accent: '#f59e0b',
    activeBg: 'linear-gradient(180deg, #b45309 0%, #92400e 100%)',
    activeBorder: '#fbbf24'
  }
};

export default function OlapAgentWindow({ tenant, user, entitlements }) {
  const { t, setLocale } = useI18n();
  const [olapTheme, setOlapTheme] = useState('light');
  const [hasExplicitOlapTheme, setHasExplicitOlapTheme] = useState(false);
  const [sidebarOpen, setSidebarOpen] = useState(true);
  const [activeTab, setActiveTab] = useState('conversation');
  const [conversations, setConversations] = useState([]);
  const [searchTerm, setSearchTerm] = useState('');
  const [activeConv, setActiveConv] = useState(null);
  const [tools, setTools] = useState([]);
  const [serverEntitlements, setServerEntitlements] = useState(entitlements || null);
  const [tenantRecord, setTenantRecord] = useState(() => getTenantRecord());
  const [sessionUser, setSessionUser] = useState(null);
  const [sessionState, setSessionState] = useState({ ttl: 900, expiresAt: null });
  const [reauthOpen, setReauthOpen] = useState(false);
  const [reauthReason, setReauthReason] = useState('expired');
  const [changePwdOpen, setChangePwdOpen] = useState(false);
  const [authMode, setAuthMode] = useState('local');

  useEffect(() => {
    if (!tenant) return undefined;
    let active = true;
    apiGetSession(tenant).then((res) => {
      if (!active || !res) return;
      if (res.user) {
        setSessionUser(res.user);
        if (res.user.authProvider) setAuthMode(res.user.authProvider);
      }
      if (typeof res.ttl === 'number' && res.ttl > 0) {
        setSessionState({ ttl: res.ttl, expiresAt: Date.now() + res.ttl * 1000 });
      }
    });
    apiGetAuthConfig(tenant).then((cfg) => {
      if (active && cfg?.authMode) setAuthMode(cfg.authMode);
    });
    return () => { active = false; };
  }, [tenant]);

  const [prompt, setPrompt] = useState('');
  const [loading, setLoading] = useState(false);
  const [streamingSteps, setStreamingSteps] = useState([]);
  const [error, setError] = useState('');
  const [sessionLocked, setSessionLocked] = useState(false);
  const [authRequired, setAuthRequired] = useState(false);

  const chatEndRef = useRef(null);

  // Sync document title to active tenant mnemonic: <mnemonic>:valluvapp - TheApp
  useEffect(() => {
    const cleanMnemonic = (tenant || '').trim().toLowerCase();
    document.title = cleanMnemonic ? `${cleanMnemonic}:valluvapp - TheApp` : 'valluvapp - TheApp';
  }, [tenant]);

  // Sync olapTheme to document data-theme attribute
  useEffect(() => {
    document.documentElement.setAttribute('data-theme', olapTheme);
  }, [olapTheme]);

  // Hook session sliding renewals and 401 reauth into the global fetch interceptor
  useEffect(() => {
    setSessionCallbacks({
      onUnauthorized: () => {
        if (!sessionLocked) setReauthOpen(true);
      },
      onRenew: (ttl) => {
        setSessionState({
          ttl,
          expiresAt: Date.now() + ttl * 1000
        });
        broadcastSessionEvent('SESSION_RENEWED', { ttl });
      }
    });
    return () => setSessionCallbacks({});
  }, [sessionLocked]);

  // Load tenant record and heartbeat (same pattern as App.jsx)
  useEffect(() => {
    if (!tenant || sessionLocked || authRequired) return undefined;
    let mounted = true;

    fetchTenantRecord(tenant).then((record) => {
      if (!mounted || !record) return;
      setTenantRecord(record);
      if (!isTenantActive(record)) {
        setSessionLocked(true);
      }
    });

    const stopHeartbeat = startTenantHeartbeat(tenant, () => {
      if (mounted) setSessionLocked(true);
    });

    return () => {
      mounted = false;
      stopHeartbeat();
    };
  }, [tenant, sessionLocked, authRequired]);

  // Load saved user preferences (olapTheme / mainTheme / locale) on mount
  useEffect(() => {
    if (!tenant) return undefined;
    let active = true;
    apiGetPreferences(tenant)
      .then((prefs) => {
        if (!active || !prefs) return;
        if (VALID_THEMES.includes(prefs.olapTheme)) {
          setOlapTheme(prefs.olapTheme);
          setHasExplicitOlapTheme(true);
        } else if (VALID_THEMES.includes(prefs.mainTheme)) {
          setOlapTheme(prefs.mainTheme);
        }
        if (prefs.locale) {
          setLocale(prefs.locale);
        }
      })
      .catch(() => {});
    return () => { active = false; };
  }, [tenant, setLocale]);

  const handleOlapThemeChange = (nextTheme) => {
    if (!VALID_THEMES.includes(nextTheme)) return;
    setOlapTheme(nextTheme);
    setHasExplicitOlapTheme(true);
    if (tenant) {
      apiSavePreferences({ olapTheme: nextTheme }, tenant).catch(() => {});
    }
  };

  const handleLocaleChange = (newLocale) => {
    setLocale(newLocale);
    if (tenant) {
      apiSavePreferences({ locale: newLocale }, tenant).catch(() => {});
    }
    broadcastSessionEvent('LOCALE_CHANGED', { locale: newLocale });
  };

  const handleLogout = async () => {
    await apiLogout(tenant);
    broadcastSessionEvent('LOGOUT');
    setReauthOpen(false);
    setSessionLocked(true);
    window.close();
  };

  // Sync logout / tenant-switch / session-timeout / theme / locale events from the primary Valluvapp window
  useEffect(() => {
    if (typeof BroadcastChannel === 'undefined') return undefined;
    const ch = new BroadcastChannel(SESSION_CHANNEL);
    ch.onmessage = (evt) => {
      const msgType = evt?.data?.type;
      if (msgType === 'LOGOUT' || msgType === 'TENANT_CHANGED') {
        setSessionLocked(true);
        window.close();
      } else if (msgType === 'SESSION_TIMEOUT') {
        setReauthReason('expired');
        setReauthOpen(true);
      } else if (msgType === 'PASSWORD_CHANGED') {
        setChangePwdOpen(false);
        setReauthReason('password_changed');
        setReauthOpen(true);
      } else if (msgType === 'SESSION_RESUMED') {
        setReauthOpen(false);
        setAuthRequired(false);
        setReauthReason('expired');
        const nextTtl = evt?.data?.ttl;
        if (typeof nextTtl === 'number' && nextTtl > 0) {
          setSessionState({ ttl: nextTtl, expiresAt: Date.now() + nextTtl * 1000 });
        }
      } else if (msgType === 'SESSION_RENEWED') {
        const nextTtl = evt?.data?.ttl;
        if (typeof nextTtl === 'number' && nextTtl > 0) {
          setSessionState({ ttl: nextTtl, expiresAt: Date.now() + nextTtl * 1000 });
        }
      } else if (msgType === 'THEME_CHANGED' && !hasExplicitOlapTheme && VALID_THEMES.includes(evt?.data?.theme)) {
        setOlapTheme(evt.data.theme);
      } else if (msgType === 'LOCALE_CHANGED' && evt?.data?.locale) {
        setLocale(evt.data.locale);
      }
    };
    if (!hasExplicitOlapTheme) {
      ch.postMessage({ type: 'THEME_REQUEST' });
    }
    return () => ch.close();
  }, [hasExplicitOlapTheme, setLocale]);

  const loadInitialData = () => {
    if (!tenant) return Promise.resolve();
    setAuthRequired(false);
    return Promise.all([
      olapApi.listConversations(tenant).catch((err) => {
        if (err?.status === 401) throw err;
        return { conversations: [] };
      }),
      olapApi.listTools(tenant)
    ])
      .then(([convRes, toolRes]) => {
        setConversations(convRes.conversations || []);
        setTools(toolRes.tools || []);
        if (toolRes.entitlements) {
          setServerEntitlements(toolRes.entitlements);
        }
      })
      .catch((err) => {
        if (err?.status === 401) {
          setAuthRequired(true);
        } else {
          setError(err.message);
        }
      });
  };

  // Load sidebar history and server-entitled OLAP tools on mount
  useEffect(() => {
    if (!tenant) return undefined;
    let active = true;
    setAuthRequired(false);
    Promise.all([
      olapApi.listConversations(tenant).catch((err) => {
        if (err?.status === 401) throw err;
        return { conversations: [] };
      }),
      olapApi.listTools(tenant)
    ])
      .then(([convRes, toolRes]) => {
        if (!active) return;
        setConversations(convRes.conversations || []);
        setTools(toolRes.tools || []);
        if (toolRes.entitlements) {
          setServerEntitlements(toolRes.entitlements);
        }
      })
      .catch((err) => {
        if (!active) return;
        if (err?.status === 401) {
          setAuthRequired(true);
        } else {
          setError(err.message);
        }
      });
    return () => { active = false; };
  }, [tenant]);

  useEffect(() => {
    if (activeTab === 'conversation') {
      chatEndRef.current?.scrollIntoView({ behavior: 'smooth' });
    }
  }, [activeConv?.turns?.length, loading, activeTab]);

  const handleSelectConversation = async (id) => {
    setError('');
    setActiveTab('conversation');
    try {
      const conv = await olapApi.getConversation(tenant, id);
      setActiveConv(conv);
    } catch (err) {
      if (err?.status === 401) setReauthOpen(true);
      else setError(err.message);
    }
  };

  const handleNewChat = () => {
    setActiveConv(null);
    setError('');
    setPrompt('');
    setActiveTab('conversation');
  };

  const handleRenameConversation = async (e, conv) => {
    e.stopPropagation();
    const nextTitle = window.prompt(t('olap.renamePrompt'), conv.title || '');
    if (!nextTitle || !nextTitle.trim()) return;
    try {
      const updated = await olapApi.renameConversation(tenant, conv.id, nextTitle.trim());
      setConversations((prev) =>
        prev.map((c) => (c.id === conv.id ? { ...c, title: updated.title } : c))
      );
      if (activeConv?.id === conv.id) {
        setActiveConv((prev) => ({ ...prev, title: updated.title }));
      }
    } catch (err) {
      setError(err.message);
    }
  };

  const handleDeleteConversation = async (e, id) => {
    e.stopPropagation();
    try {
      await olapApi.deleteConversation(tenant, id);
      setConversations((prev) => prev.filter((c) => c.id !== id));
      if (activeConv?.id === id) setActiveConv(null);
    } catch (err) {
      setError(err.message);
    }
  };

  const handleSend = async (overridePrompt) => {
    const text = (overridePrompt ?? prompt).trim();
    if (!text || loading || sessionLocked || authRequired) return;

    setActiveTab('conversation');
    setError('');
    setPrompt('');
    setLoading(true);
    setStreamingSteps([]);

    const prevConv = activeConv;
    const convId = prevConv?.id || generateConversationId('olap', tenant, user?.user_id || user?.username || serverEntitlements?.user_id);
    const defaultTitle = prevConv?.title || defaultConversationTitle(text);
    const optimisticTurn = {
      id: `tmp-${Date.now()}`,
      role: 'user',
      content: text,
      created_at: new Date().toISOString()
    };
    setActiveConv((prev) => ({
      ...(prev || { id: convId, title: defaultTitle, turns: [] }),
      turns: [...(prev?.turns || []), optimisticTurn]
    }));

    try {
      const res = await olapApi.sendPrompt(tenant, {
        conversationId: convId,
        title: defaultTitle,
        prompt: text,
        history: prevConv?.turns || [],
        onProgress: (evt) => {
          if (evt?.type === 'step' && evt.bullet) {
            setStreamingSteps((prev) => [...prev, evt.bullet]);
          }
        }
      });

      setActiveConv((prev) => ({
        ...(prev || {}),
        id: res.conversation_id,
        title: res.title,
        entitlements: res.entitlements,
        turns: [...(prev?.turns || []), ...(res?.turn ? [res.turn] : [])]
      }));
      if (res.entitlements) {
        setServerEntitlements(res.entitlements);
      }

      const listRes = await olapApi.listConversations(tenant);
      setConversations(listRes.conversations || []);
    } catch (err) {
      setActiveConv(prevConv);
      setPrompt(text);
      if (err?.status === 401) {
        setReauthOpen(true);
      } else {
        setError(formatCleanError(err.message));
      }
    } finally {
      setLoading(false);
      setStreamingSteps([]);
    }
  };

  const filteredConversations = conversations.filter((c) =>
    (c.title || '').toLowerCase().includes(searchTerm.toLowerCase())
  );

  const activeEnt = activeConv?.entitlements || serverEntitlements || entitlements || {};
  const displayUser =
    sessionUser?.username ||
    sessionUser?.Username ||
    user?.username ||
    activeEnt.name ||
    sessionUser?.userId ||
    sessionUser?.UserID ||
    activeEnt.user_id ||
    user?.user_id ||
    t('olap.signedInUser');
  const effectiveUserId =
    sessionUser?.userId ||
    sessionUser?.UserID ||
    activeEnt.user_id ||
    user?.user_id ||
    sessionUser?.username ||
    user?.username ||
    '';

  if (sessionLocked) {
    return (
      <div className="olap-locked-screen">
        <h2>{t('olap.sessionEndedTitle')}</h2>
        <p>{t('olap.sessionEndedDesc')}</p>
        <a className="olap-new-chat-btn olap-auth-link" href={`/${encodeURIComponent(tenant)}/theapp/`}>
          {t('olap.signInBtn')}
        </a>
      </div>
    );
  }

  if (authRequired) {
    return (
      <div className="olap-locked-screen">
        <h2>{t('olap.authRequiredTitle')}</h2>
        <p>{t('olap.authRequiredDesc')} <strong>{tenant}</strong>.</p>
        <a className="olap-new-chat-btn olap-auth-link" href={`/${encodeURIComponent(tenant)}/theapp/`}>
          {t('olap.signInBtn')}
        </a>
      </div>
    );
  }

  const tabs = [
    {
      id: 'conversation',
      label: activeConv?.title || t('olap.title'),
      palette: OLAP_TAB_PALETTES.conversation,
      icon: (
        <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
          <path d="M21 15a2 2 0 0 1-2 2H7l-4 4V5a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2z" />
        </svg>
      )
    },
    {
      id: 'entitlements',
      label: t('olap.rolesTab'),
      palette: OLAP_TAB_PALETTES.entitlements,
      icon: (
        <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
          <path d="M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10z" />
        </svg>
      )
    },
    {
      id: 'metrics',
      label: t('olap.metricsTab', { count: tools.length }),
      palette: OLAP_TAB_PALETTES.metrics,
      icon: (
        <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
          <line x1="18" y1="20" x2="18" y2="10" />
          <line x1="12" y1="20" x2="12" y2="4" />
          <line x1="6" y1="20" x2="6" y2="14" />
        </svg>
      )
    }
  ];

  return (
    <React.Fragment>
      <AppHeader
        onToggleSidebar={() => setSidebarOpen((s) => !s)}
        brandTag="ANALYTICS"
        tenantRecord={tenantRecord}
        tenantMnemonic={tenant}
        onLocaleChange={handleLocaleChange}
        userDisplayName={displayUser}
        expiresAt={sessionState.expiresAt}
        ttl={sessionState.ttl}
        onExpire={() => {
          setReauthReason('expired');
          setReauthOpen(true);
        }}
        onSignOut={handleLogout}
        onChangePassword={authMode !== 'oidc' ? () => setChangePwdOpen(true) : null}
      />

      <div className="main-container">
        <div className="workspace">
          {/* Left Column: Collapsible / Expandable Conversation History Sidebar */}
          <aside className={`sidebar olap-sidebar-pane ${sidebarOpen ? '' : 'collapsed'}`}>
            <div className="sidebar-title">{t('olap.title')}</div>

            <div className="sidebar-theme-card">
              <ThemeBar
                theme={olapTheme}
                onChangeTheme={handleOlapThemeChange}
                compact={false}
              />
            </div>

            <div className="sidebar-section-divider" />

            <div className="olap-sidebar-controls">
              <button type="button" className="olap-new-chat-btn" onClick={handleNewChat}>
                <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round" strokeLinejoin="round">
                  <line x1="12" y1="5" x2="12" y2="19" />
                  <line x1="5" y1="12" x2="19" y2="12" />
                </svg>
                <span>{t('olap.newChat')}</span>
              </button>
              <input
                type="text"
                className="olap-search-input"
                placeholder={t('olap.filterConversations')}
                value={searchTerm}
                onChange={(e) => setSearchTerm(e.target.value)}
              />
            </div>

            <div className="olap-conv-list">
              {filteredConversations.length === 0 && (
                <div className="olap-empty-sidebar">{t('olap.emptySidebar')}</div>
              )}
              {filteredConversations.map((c) => (
                <div
                  key={c.id}
                  className={`olap-conv-item ${activeConv?.id === c.id ? 'active' : ''}`}
                  onClick={() => handleSelectConversation(c.id)}
                >
                  <span className="olap-conv-title" title={c.title}>
                    {c.title || t('olap.untitledAnalysis')}
                  </span>
                  <span className="olap-conv-actions">
                    <button
                      type="button"
                      className="olap-conv-delete"
                      title={t('olap.renameTitle')}
                      aria-label={t('olap.renameTitle')}
                      onClick={(e) => handleRenameConversation(e, c)}
                    >
                      <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
                        <path d="M12 20h9" />
                        <path d="M16.5 3.5a2.121 2.121 0 0 1 3 3L7 19l-4 1 1-4L16.5 3.5z" />
                      </svg>
                    </button>
                    <button
                      type="button"
                      className="olap-conv-delete"
                      title={t('olap.deleteTitle')}
                      aria-label={t('olap.deleteTitle')}
                      onClick={(e) => handleDeleteConversation(e, c.id)}
                    >
                      <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
                        <polyline points="3 6 5 6 21 6" />
                        <path d="M19 6v14a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V6m3 0V4a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2" />
                      </svg>
                    </button>
                  </span>
                </div>
              ))}
            </div>
          </aside>
          <div className={`sidebar-backdrop ${sidebarOpen ? 'active' : ''}`} onClick={() => setSidebarOpen(false)} />

          {/* Right Column: Main Tabbed Workspace (Conversation / Roles & Geos / Metrics) */}
          <main className="content-area">
            <div className="tabs-bar">
              <div className="tabs-list" role="tablist">
                {tabs.map((tab) => {
                  const isCurrent = activeTab === tab.id;
                  return (
                    <div
                      key={tab.id}
                      role="tab"
                      aria-selected={isCurrent}
                      className={`tab ${isCurrent ? 'active' : ''}`}
                      onClick={() => setActiveTab(tab.id)}
                      title={tab.label}
                      style={isCurrent ? {
                        background: tab.palette.activeBg,
                        borderColor: tab.palette.activeBorder,
                        color: '#ffffff'
                      } : {
                        borderLeft: `3px solid ${tab.palette.accent}`
                      }}
                    >
                      <span style={{ display: 'inline-flex', alignItems: 'center', flexShrink: 0, color: isCurrent ? '#ffffff' : tab.palette.accent }}>
                        {tab.icon}
                      </span>
                      <span className="olap-tab-label">{tab.label}</span>
                    </div>
                  );
                })}
              </div>
            </div>

            {/* Tab 1: Active Conversation */}
            <div className={`tab-pane olap-conv-pane ${activeTab === 'conversation' ? 'active' : ''}`}>
              <section className="olap-chat-canvas">
                {!activeConv?.turns?.length ? (
                  <div className="olap-welcome">
                    <h2>{t('olap.welcomeTitle')}</h2>
                    <p>{t('olap.welcomeSubtitle')}</p>
                    <div className="olap-starter-chips">
                      {tools.slice(0, 6).map((toolItem) => {
                        const chipPrompt = toolItem.sample_prompt || t('olap.samplePrefix', { name: toolItem.name.replace(/_/g, ' ') });
                        return (
                          <button
                            key={toolItem.name}
                            type="button"
                            className="olap-chip"
                            onClick={() => handleSend(chipPrompt)}
                          >
                            {chipPrompt}
                          </button>
                        );
                      })}
                    </div>
                  </div>
                ) : (
                  <div className="olap-messages">
                    {activeConv.turns.filter(Boolean).map((turn) => {
                      const steps = Array.isArray(turn.steps) ? turn.steps : [];
                      const showTaskHeader = turn.role === 'assistant' && (steps.length > 0 || Boolean(turn.thinking) || turn.duration_ms > 0 || turn.total_tokens > 0);
                      const lastBullet = steps.length > 0 ? steps[steps.length - 1] : t('olap.thinkingHeader');
                      return (
                        <div key={turn.id} className={`olap-msg olap-msg-${turn.role}`}>
                          {showTaskHeader && (
                            <details className="olap-task-details">
                              <summary className="olap-task-summary">
                                {lastBullet}{turn.duration_ms > 0 ? ` (${turn.duration_ms}ms)` : ''}
                              </summary>
                              <div className="olap-task-steps">
                                {steps.map((s, idx) => (
                                  <div key={idx}>{t('olap.stepLabel', { num: idx + 1, text: s })}</div>
                                ))}
                                {turn.thinking && (
                                  <div className="olap-task-thinking">
                                    <strong>{t('olap.reasoningLabel')}:</strong> {turn.thinking}
                                  </div>
                                )}
                                {(turn.total_tokens > 0 || turn.duration_ms > 0) && (
                                  <div className="olap-task-stats">
                                    {turn.total_tokens || 0} tok • {turn.duration_ms || 0}ms
                                  </div>
                                )}
                              </div>
                            </details>
                          )}
                          <div className={`olap-bubble ${turn.denied ? 'olap-bubble-denied' : ''}`}>
                            {turn.denied ? formatCleanError(turn.content) : turn.content}
                          </div>
                          {(Array.isArray(turn.artifacts) && turn.artifacts.length > 0
                            ? turn.artifacts
                            : (turn.artifact ? [turn.artifact] : [])
                          ).map((art, aIdx) => (
                            <OlapChartRenderer key={`${turn.id}-art-${aIdx}`} artifact={art} />
                          ))}
                        </div>
                      );
                    })}
                    {loading && (
                      <div className="olap-msg olap-msg-assistant">
                        <details className="olap-task-details streaming" open={streamingSteps.length > 0}>
                          <summary className="olap-task-summary">
                            {streamingSteps.length > 0 ? streamingSteps[streamingSteps.length - 1] : t('olap.thinkingHeader')}
                          </summary>
                          <div className="olap-task-steps">
                            {streamingSteps.length > 0 ? (
                              streamingSteps.map((s, idx) => (
                                <div key={idx}>{t('olap.stepLabel', { num: idx + 1, text: s })}</div>
                              ))
                            ) : (
                              <div>{t('olap.stepLabel', { num: 1, text: t('olap.thinkingHeader') })}</div>
                            )}
                          </div>
                        </details>
                      </div>
                    )}
                    <div ref={chatEndRef} />
                  </div>
                )}
              </section>

              {error && <div className="olap-error-banner">{formatCleanError(error)}</div>}

              <footer className="olap-composer">
                <form
                  className="olap-composer-form"
                  onSubmit={(e) => {
                    e.preventDefault();
                    handleSend();
                  }}
                >
                  <input
                    type="text"
                    className="chat-input-field"
                    placeholder={t('olap.inputPlaceholder')}
                    value={prompt}
                    onChange={(e) => setPrompt(e.target.value)}
                    disabled={loading}
                  />
                  <div className="chat-send-wrapper">
                    <button
                      type="submit"
                      className="chat-send-btn"
                      disabled={loading || !prompt.trim()}
                      title={t('olap.send')}
                      aria-label={t('olap.send')}
                    >
                      <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round" strokeLinejoin="round">
                        <line x1="22" y1="2" x2="11" y2="13" />
                        <polygon points="22 2 15 22 11 13 2 9 22 2" fill="currentColor" fillOpacity="0.2" />
                      </svg>
                    </button>
                    <span className="chat-send-tooltip">{t('olap.send')}</span>
                  </div>
                </form>
              </footer>
            </div>

            {/* Tab 2: Roles & Geos */}
            <div className={`tab-pane olap-info-pane ${activeTab === 'entitlements' ? 'active' : ''}`}>
              <OlapRightPanel
                activeView="entitlements"
                entitlements={activeEnt}
                tenant={tenant}
                user={user}
                tools={tools}
              />
            </div>

            {/* Tab 3: Metrics / Tools */}
            <div className={`tab-pane olap-info-pane ${activeTab === 'metrics' ? 'active' : ''}`}>
              <OlapRightPanel
                activeView="metrics"
                entitlements={activeEnt}
                tenant={tenant}
                user={user}
                tools={tools}
                onUseSamplePrompt={(sample) => {
                  setPrompt(sample);
                  setActiveTab('conversation');
                }}
              />
            </div>
          </main>
        </div>
      </div>

      <ChangePasswordModal
        isOpen={changePwdOpen}
        userId={effectiveUserId}
        tenant={tenant}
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
        isOpen={reauthOpen}
        userId={effectiveUserId}
        user={displayUser}
        tenant={tenant}
        authProvider={authMode === 'oidc' ? 'oidc' : 'local'}
        reason={reauthReason}
        onSuccess={(res) => {
          setReauthOpen(false);
          setAuthRequired(false);
          setReauthReason('expired');
          const ttl = res?.ttl || 900;
          setSessionState({ ttl, expiresAt: Date.now() + ttl * 1000 });
          broadcastSessionEvent('SESSION_RESUMED', { ttl });
          loadInitialData();
        }}
        onSignOut={handleLogout}
      />

      <footer className="footer-bar">
        <div>{t('app.copyright')}</div>
      </footer>
    </React.Fragment>
  );
}
