import React, { useState, useEffect, useMemo, useCallback, useRef } from 'react';
import ModelDrivenForm from './ModelDrivenForm.jsx';
import DynamicEntityForm from './DynamicEntityForm.jsx';
import ProjectionGridView from './ProjectionGridView.jsx';
import LocalAgentChat from './LocalAgentChat.jsx';
import { useI18n } from '../services/i18n.jsx';
import { onOpenEntityTab } from '../services/workspaceEvents.js';
import { loadTenantSchema } from '../services/entityMetadata.js';
import ErrorBoundary from './ErrorBoundary.jsx';
import ThemeBar from './ThemeBar.jsx';

const TAB_PALETTES = [
    {
        name: 'blue',
        accent: '#3b82f6',
        activeBg: 'linear-gradient(180deg, #1d4ed8 0%, #1e40af 100%)',
        activeBorder: '#60a5fa',
        sidebarActiveBg: 'rgba(59, 130, 246, 0.16)',
        sidebarBorder: '#3b82f6'
    },
    {
        name: 'emerald',
        accent: '#10b981',
        activeBg: 'linear-gradient(180deg, #047857 0%, #065f46 100%)',
        activeBorder: '#34d399',
        sidebarActiveBg: 'rgba(16, 185, 129, 0.16)',
        sidebarBorder: '#10b981'
    },
    {
        name: 'amber',
        accent: '#f59e0b',
        activeBg: 'linear-gradient(180deg, #b45309 0%, #92400e 100%)',
        activeBorder: '#fbbf24',
        sidebarActiveBg: 'rgba(245, 158, 11, 0.16)',
        sidebarBorder: '#f59e0b'
    },
    {
        name: 'purple',
        accent: '#a855f7',
        activeBg: 'linear-gradient(180deg, #6d28d9 0%, #5b21b6 100%)',
        activeBorder: '#c084fc',
        sidebarActiveBg: 'rgba(168, 85, 247, 0.16)',
        sidebarBorder: '#a855f7'
    },
    {
        name: 'rose',
        accent: '#f43f5e',
        activeBg: 'linear-gradient(180deg, #be123c 0%, #9f1239 100%)',
        activeBorder: '#fb7185',
        sidebarActiveBg: 'rgba(244, 63, 94, 0.16)',
        sidebarBorder: '#f43f5e'
    },
    {
        name: 'cyan',
        accent: '#06b6d4',
        activeBg: 'linear-gradient(180deg, #0e7490 0%, #155e75 100%)',
        activeBorder: '#22d3ee',
        sidebarActiveBg: 'rgba(6, 182, 212, 0.16)',
        sidebarBorder: '#06b6d4'
    },
    {
        name: 'orange',
        accent: '#f97316',
        activeBg: 'linear-gradient(180deg, #c2410c 0%, #9a3412 100%)',
        activeBorder: '#fb923c',
        sidebarActiveBg: 'rgba(249, 115, 22, 0.16)',
        sidebarBorder: '#f97316'
    },
    {
        name: 'indigo',
        accent: '#6366f1',
        activeBg: 'linear-gradient(180deg, #4338ca 0%, #3730a3 100%)',
        activeBorder: '#818cf8',
        sidebarActiveBg: 'rgba(99, 102, 241, 0.16)',
        sidebarBorder: '#6366f1'
    }
];

function getTabPalette(index) {
    return TAB_PALETTES[index % TAB_PALETTES.length];
}

export default function WorkspaceShell({ session, uiModels, theme = 'light', onChangeTheme, onToggleTheme }) {
    const { t } = useI18n();
    // 1. Leftmost column starts minimized as requested
    const [sidebarOpen, setSidebarOpen] = useState(false);
    const sidebarRef = useRef(null);
    const [activeTab, setActiveTab] = useState('master');
    const [openTabs, setOpenTabs] = useState([]);
    const [chatOpen, setChatOpen] = useState(false);
    const [chatMinimized, setChatMinimized] = useState(false);
    const [chatFullscreen, setChatFullscreen] = useState(false);

    // Auto-hide sidebar after 30 seconds of inactivity to maximize screen real estate
    useEffect(() => {
        if (!sidebarOpen) return;

        let timer = setTimeout(() => {
            setSidebarOpen(false);
        }, 30000);

        const resetTimer = () => {
            clearTimeout(timer);
            timer = setTimeout(() => {
                setSidebarOpen(false);
            }, 30000);
        };

        const el = sidebarRef.current;
        if (el) {
            el.addEventListener('mousemove', resetTimer);
            el.addEventListener('scroll', resetTimer);
            el.addEventListener('touchstart', resetTimer);
        }

        return () => {
            clearTimeout(timer);
            if (el) {
                el.removeEventListener('mousemove', resetTimer);
                el.removeEventListener('scroll', resetTimer);
                el.removeEventListener('touchstart', resetTimer);
            }
        };
    }, [sidebarOpen]);

    useEffect(() => {
        const toggleHandler = () => setSidebarOpen(p => !p);
        window.addEventListener('toggle-sidebar', toggleHandler);
        return () => window.removeEventListener('toggle-sidebar', toggleHandler);
    }, []);

    useEffect(() => {
        const toggleChatHandler = () => {
            setChatOpen(p => !p);
            if (chatOpen) {
                setChatMinimized(false);
            }
        };
        window.addEventListener('toggle-chat', toggleChatHandler);
        return () => window.removeEventListener('toggle-chat', toggleChatHandler);
    }, [chatOpen]);

    // One-time load of schema models into session memory
    useEffect(() => {
        if (session?.tenantMnemonic) {
            loadTenantSchema(session.tenantMnemonic);
        }
    }, [session?.tenantMnemonic]);

    // Listen for tab open events from Chat or Dashboard
    useEffect(() => {
        const unsubscribe = onOpenEntityTab((tabSpec) => {
            launchTab(tabSpec);
        });
        return unsubscribe;
    }, [openTabs]);

    // Reset open contextual tabs when the active domain module switches
    useEffect(() => {
        setOpenTabs([]);
        setActiveTab('master');
    }, [session?.activeModule]);

    const MAX_TABS = 24;

    const launchTab = (tabSpec) => {
        if (!tabSpec || !tabSpec.id) return;

        setOpenTabs(prev => {
            const existingIdx = prev.findIndex(t => t.id === tabSpec.id);
            if (existingIdx >= 0) {
                // Update data if refreshed
                const updated = [...prev];
                updated[existingIdx] = { ...updated[existingIdx], ...tabSpec };
                return updated;
            }
            if (prev.length >= MAX_TABS) {
                alert(`Maximum tab limit of ${MAX_TABS} reached. Please close unused tabs.`);
                return prev;
            }
            return [...prev, tabSpec];
        });

        setActiveTab(tabSpec.id);
    };

    const closeTab = (e, id) => {
        e.stopPropagation();
        setOpenTabs(prev => prev.filter(t => t.id !== id));
        if (activeTab === id) {
            setActiveTab('master');
        }
    };

    const handleTabRecordSaved = (tabId, updatedRecord) => {
        setOpenTabs(prev => prev.map(t => t.id === tabId ? { ...t, data: updatedRecord } : t));
    };

    const handleTabUpdated = (tabId, updates) => {
        setOpenTabs(prev => prev.map(t => t.id === tabId ? { ...t, ...updates } : t));
    };

    // Dynamic Pending Service Requests (Operational Task Queue)
    const [serviceRequests, setServiceRequests] = useState([]);
    const [srLoading, setSrLoading] = useState(false);
    const [srError, setSrError] = useState(null);
    const [sortField, setSortField] = useState('priority'); // 'priority' | 'age' | 'id'
    const [sortAsc, setSortAsc] = useState(true);

    const fetchPendingServiceRequests = useCallback(async () => {
        const mnemonic = session?.tenantMnemonic;
        const currentUser = session?.user;
        if (!mnemonic) return;
        setSrLoading(true);
        setSrError(null);
        try {
            const rootSpec = {
                type: 'ServiceRequest',
                where: {
                    and: [
                        { op: 'neq', field: 'Status', value: 'CLOSED' },
                        { op: 'neq', field: 'Status', value: 'RESOLVED' }
                    ]
                }
            };

            // Server-side filtering: Personalized task queue only queries tasks assigned to the logged-in user
            if (currentUser) {
                rootSpec.joins = {
                    u: {
                        type: 'User'
                    }
                };
                rootSpec.where.and.unshift({
                    op: 'eq',
                    field: 'u.UserId',
                    value: currentUser
                });
            }

            const resp = await fetch(`/api/${mnemonic}/s/core/library`, {
                method: 'POST',
                headers: { 'Content-Type': 'application/json', 'Accept': 'application/json' },
                credentials: 'include',
                body: JSON.stringify({
                    root: rootSpec
                })
            });
            if (resp.ok) {
                const data = await resp.json();
                const list = Array.isArray(data) ? data : (data?.records || data?.Records || []);
                const pending = list.filter(r => r && r.Active !== false);
                setServiceRequests(pending);
            } else {
                setSrError(`Unable to fetch work items (${resp.status})`);
            }
        } catch (err) {
            console.warn('Failed to load pending service requests:', err);
            setSrError(err.message || 'Error connecting to service request queue');
        } finally {
            setSrLoading(false);
        }
    }, [session?.tenantMnemonic, session?.user]);

    useEffect(() => {
        fetchPendingServiceRequests();
    }, [fetchPendingServiceRequests]);

    const formatAge = (dateVal) => {
        if (!dateVal) return '-';
        const dt = new Date(dateVal);
        if (isNaN(dt.getTime())) return '-';
        const diffMs = Math.max(0, Date.now() - dt.getTime());
        const diffMin = Math.floor(diffMs / 60000);
        const diffHour = Math.floor(diffMin / 60);
        const diffDay = Math.floor(diffHour / 24);

        if (diffDay > 30) {
            const months = Math.floor(diffDay / 30);
            return `${months}mo`;
        }
        if (diffDay > 0) return `${diffDay}d`;
        if (diffHour > 0) return `${diffHour}h`;
        if (diffMin > 0) return `${diffMin}m`;
        return '< 1m';
    };

    const formatAssignedUser = (sr) => {
        if (!sr) return null;
        const u = sr.AssignedUser || sr.assigned_user;
        if (u) {
            if (typeof u === 'string') return u;
            if (typeof u === 'object') {
                const nameParts = [u.FirstName, u.LastName].filter(Boolean);
                if (nameParts.length > 0) {
                    return `${nameParts.join(' ')}${u.UserId ? ` (${u.UserId})` : ''}`;
                }
                if (u.UserId) return u.UserId;
                if (u.Email) return u.Email;
                if (u.Id) return `User #${u.Id}`;
            }
        }
        if (sr.AssignedUserId || sr.assigned_user_id) {
            return `User #${sr.AssignedUserId || sr.assigned_user_id}`;
        }
        return null;
    };

    const getPriorityWeight = (p) => {
        const s = String(p || '').toUpperCase();
        if (s === 'P1' || s === 'CRITICAL' || s === 'URGENT') return 1;
        if (s === 'P2' || s === 'HIGH') return 2;
        if (s === 'P3' || s === 'MEDIUM' || s === 'NORMAL') return 3;
        if (s === 'P4' || s === 'LOW') return 4;
        return 5;
    };

    const getPriorityBadgeStyle = (p) => {
        const s = String(p || '').toUpperCase();
        if (s === 'P1' || s === 'CRITICAL' || s === 'URGENT') {
            return { color: 'var(--danger, #dc2626)', background: 'rgba(239, 68, 68, 0.1)', border: '1px solid rgba(239, 68, 68, 0.25)', borderRadius: '4px', padding: '2px 6px', fontWeight: 700, fontSize: '11px', display: 'inline-block' };
        }
        if (s === 'P2' || s === 'HIGH') {
            return { color: '#ea580c', background: 'rgba(234, 88, 12, 0.1)', border: '1px solid rgba(234, 88, 12, 0.25)', borderRadius: '4px', padding: '2px 6px', fontWeight: 700, fontSize: '11px', display: 'inline-block' };
        }
        if (s === 'P3' || s === 'MEDIUM' || s === 'NORMAL') {
            return { color: '#d97706', background: 'rgba(217, 119, 6, 0.1)', border: '1px solid rgba(217, 119, 6, 0.25)', borderRadius: '4px', padding: '2px 6px', fontWeight: 700, fontSize: '11px', display: 'inline-block' };
        }
        return { color: '#2563eb', background: 'rgba(37, 99, 235, 0.1)', border: '1px solid rgba(37, 99, 235, 0.25)', borderRadius: '4px', padding: '2px 6px', fontWeight: 700, fontSize: '11px', display: 'inline-block' };
    };

    const sortedServiceRequests = useMemo(() => {
        const copy = [...serviceRequests];
        copy.sort((a, b) => {
            const ageA = a.OpeningDate ? new Date(a.OpeningDate).getTime() : (a.CreatedAt ? new Date(a.CreatedAt).getTime() : 0);
            const ageB = b.OpeningDate ? new Date(b.OpeningDate).getTime() : (b.CreatedAt ? new Date(b.CreatedAt).getTime() : 0);

            if (sortField === 'priority') {
                const pA = getPriorityWeight(a.Priority || a.Severity);
                const pB = getPriorityWeight(b.Priority || b.Severity);
                const diff = pA - pB;
                if (diff !== 0) return sortAsc ? diff : -diff;
                // Within same priority, older tickets (earliest timestamp = highest age) come first
                return ageA - ageB;
            }
            if (sortField === 'user') {
                const uA = formatAssignedUser(a) || '';
                const uB = formatAssignedUser(b) || '';
                const diff = uA.localeCompare(uB);
                return sortAsc ? diff : -diff;
            }
            if (sortField === 'age') {
                // age sorting: oldest first by default (earliest timestamp = greatest age)
                const diff = ageA - ageB;
                return sortAsc ? diff : -diff;
            }
            if (sortField === 'id') {
                const idA = String(a.RequestNumber || a.Id || '');
                const idB = String(b.RequestNumber || b.Id || '');
                return sortAsc ? idA.localeCompare(idB) : idB.localeCompare(idA);
            }
            return 0;
        });
        return copy;
    }, [serviceRequests, sortField, sortAsc]);

    const handleOpenTask = (sr) => {
        const tabId = `sr_${sr.Id || sr.RequestNumber || Math.random()}`;
        const title = sr.RequestNumber ? `${sr.RequestNumber}: ${sr.Title || 'Service Request'}` : (sr.Title || 'Service Request');
        const fullData = {
            ...sr,
            TypeName: sr.TypeName || 'coremodel.ServiceRequest',
            TypeVersion: sr.TypeVersion || 1
        };
        launchTab({
            id: tabId,
            entity: 'ServiceRequest',
            module: 'core',
            title: title,
            data: fullData
        });
    };

    return (
        <div className="workspace">
            {/* Column 1: Sidebar (Minimized by default, toggled via burger menu, auto-hides after 30s) */}
            <aside ref={sidebarRef} className={`sidebar ${sidebarOpen ? '' : 'collapsed'}`}>
                <div className="sidebar-title">System & Workspace</div>

                {/* 5-Stops Aesthetic Theme Switcher */}
                {(onChangeTheme || onToggleTheme) && (
                    <div className="sidebar-theme-card">
                        <ThemeBar
                            theme={theme}
                            onChangeTheme={onChangeTheme || onToggleTheme}
                            compact={false}
                        />
                    </div>
                )}

                <div className="sidebar-section-divider" />
                <div className="sidebar-subtitle">Navigation</div>

                <div
                    className={`sidebar-item ${activeTab === 'master' ? 'active' : ''}`}
                    onClick={() => { setActiveTab('master'); setSidebarOpen(false); }}
                    style={activeTab === 'master' ? {
                        background: TAB_PALETTES[0].activeBg,
                        borderColor: TAB_PALETTES[0].activeBorder,
                        color: '#ffffff',
                        fontWeight: 600
                    } : {
                        borderLeft: `3px solid ${TAB_PALETTES[0].accent}`
                    }}
                >
                    <span style={{ color: activeTab === 'master' ? '#ffffff' : TAB_PALETTES[0].accent, display: 'inline-flex', alignItems: 'center' }}>
                        <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
                            <rect x="3" y="3" width="7" height="7" />
                            <rect x="14" y="3" width="7" height="7" />
                            <rect x="14" y="14" width="7" height="7" />
                            <rect x="3" y="14" width="7" height="7" />
                        </svg>
                    </span>
                    <span>{t('workspace.masterDashboard')}</span>
                </div>

                <div className="sidebar-section-divider" />
                <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', marginBottom: '0.45rem' }}>
                    <div className="sidebar-subtitle" style={{ margin: 0 }}>Open Tabs ({openTabs.length}/{MAX_TABS})</div>
                    {openTabs.length > 0 && (
                        <button
                            type="button"
                            className="sidebar-close-all-btn"
                            onClick={() => {
                                setOpenTabs([]);
                                setActiveTab('master');
                                setSidebarOpen(false);
                            }}
                            title="Close all open tabs"
                        >
                            Close All
                        </button>
                    )}
                </div>

                <div className="sidebar-tabs-list">
                    {openTabs.length === 0 ? (
                        <div style={{ fontSize: 'var(--font-size-xs, 0.6875rem)', color: 'var(--text-muted)', padding: '0.5rem 0', lineHeight: 1.4 }}>
                            No active entity tabs. Open records from Master Dashboard, search, or Jeeboombaa.
                        </div>
                    ) : (
                        openTabs.map((tab, idx) => {
                            const raw = tab.titleKey ? t(tab.titleKey) : (tab.title || tab.id);
                            const clean = raw.replace(/\b[a-zA-Z0-9_-]+\.([a-zA-Z0-9_-]+)\b/g, '$1');
                            const isCurrent = activeTab === tab.id;
                            const pal = getTabPalette(idx + 1);
                            return (
                                <div
                                    key={tab.id}
                                    className={`sidebar-tab-item ${isCurrent ? 'active' : ''}`}
                                    onClick={() => { setActiveTab(tab.id); setSidebarOpen(false); }}
                                    title={clean}
                                    style={isCurrent ? {
                                        background: pal.activeBg,
                                        borderColor: pal.activeBorder,
                                        color: '#ffffff',
                                        fontWeight: 600
                                    } : {
                                        borderLeft: `3px solid ${pal.accent}`
                                    }}
                                >
                                    <div style={{ display: 'flex', alignItems: 'center', gap: '0.45rem', minWidth: 0, flex: 1, overflow: 'hidden' }}>
                                        <span style={{ display: 'inline-flex', alignItems: 'center', flexShrink: 0, color: isCurrent ? '#ffffff' : pal.accent }}>
                                            {tab.isProjection ? (
                                                <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
                                                    <rect x="3" y="3" width="18" height="18" rx="2" />
                                                    <path d="M3 9h18M3 15h18M9 3v18" />
                                                </svg>
                                            ) : (
                                                <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
                                                    <path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z" />
                                                    <polyline points="14 2 14 8 20 8" />
                                                    <line x1="16" y1="13" x2="8" y2="13" />
                                                    <line x1="16" y1="17" x2="8" y2="17" />
                                                </svg>
                                            )}
                                        </span>
                                        <span style={{
                                            fontSize: '0.8rem',
                                            fontWeight: isCurrent ? 600 : 500,
                                            whiteSpace: 'nowrap',
                                            overflow: 'hidden',
                                            textOverflow: 'ellipsis',
                                            color: isCurrent ? '#ffffff' : 'var(--text-primary)'
                                        }}>
                                            {clean}
                                        </span>
                                    </div>
                                    <button
                                        type="button"
                                        className="sidebar-tab-close"
                                        onClick={(e) => closeTab(e, tab.id)}
                                        title="Close tab"
                                        aria-label="Close tab"
                                        style={{ color: isCurrent ? 'rgba(255, 255, 255, 0.8)' : undefined }}
                                    >
                                        <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round">
                                            <line x1="18" y1="6" x2="6" y2="18" />
                                            <line x1="6" y1="6" x2="18" y2="18" />
                                        </svg>
                                    </button>
                                </div>
                            );
                        })
                    )}
                </div>
            </aside>
            {/* Mobile backdrop for off-canvas drawer */}
            <div className={`sidebar-backdrop ${sidebarOpen ? 'active' : ''}`} onClick={() => setSidebarOpen(false)} />

            {/* Column 2: Main Content Area */}
            <main className="content-area">
                <div className="tabs-bar">
                    <div className="tabs-list">
                        <div
                            className={`tab ${activeTab === 'master' ? 'active' : ''}`}
                            onClick={() => setActiveTab('master')}
                            style={activeTab === 'master' ? {
                                background: TAB_PALETTES[0].activeBg,
                                borderColor: TAB_PALETTES[0].activeBorder,
                                color: '#ffffff'
                            } : {
                                borderLeft: `3px solid ${TAB_PALETTES[0].accent}`
                            }}
                        >
                            <span style={{ display: 'inline-flex', alignItems: 'center', flexShrink: 0, color: activeTab === 'master' ? '#ffffff' : TAB_PALETTES[0].accent }}>
                                <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
                                    <rect x="3" y="3" width="7" height="7" />
                                    <rect x="14" y="3" width="7" height="7" />
                                    <rect x="14" y="14" width="7" height="7" />
                                    <rect x="3" y="14" width="7" height="7" />
                                </svg>
                            </span>
                            <span>{t('workspace.masterDashboard')}</span>
                        </div>
                        {openTabs.map((tab, idx) => {
                            const raw = tab.titleKey ? t(tab.titleKey) : (tab.title || tab.id);
                            const clean = raw.replace(/\b[a-zA-Z0-9_-]+\.([a-zA-Z0-9_-]+)\b/g, '$1');
                            const isCurrent = activeTab === tab.id;
                            const pal = getTabPalette(idx + 1);
                            return (
                                <div
                                    key={tab.id}
                                    className={`tab ${isCurrent ? 'active' : ''}`}
                                    onClick={() => setActiveTab(tab.id)}
                                    style={isCurrent ? {
                                        background: pal.activeBg,
                                        borderColor: pal.activeBorder,
                                        color: '#ffffff'
                                    } : {
                                        borderLeft: `3px solid ${pal.accent}`
                                    }}
                                >
                                    <span style={{ display: 'inline-flex', alignItems: 'center', flexShrink: 0, color: isCurrent ? '#ffffff' : pal.accent }}>
                                        {tab.isProjection ? (
                                            <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
                                                <rect x="3" y="3" width="18" height="18" rx="2" />
                                                <path d="M3 9h18M3 15h18M9 3v18" />
                                            </svg>
                                        ) : (
                                            <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
                                                <path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z" />
                                                <polyline points="14 2 14 8 20 8" />
                                                <line x1="16" y1="13" x2="8" y2="13" />
                                                <line x1="16" y1="17" x2="8" y2="17" />
                                            </svg>
                                        )}
                                    </span>
                                    <span>{clean}</span>
                                    <button
                                        type="button"
                                        className="tab-close"
                                        title={t('workspace.closeTab')}
                                        onClick={(e) => closeTab(e, tab.id)}
                                        aria-label={t('workspace.closeTab')}
                                    >
                                        <svg width="11" height="11" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.5" strokeLinecap="round">
                                            <line x1="18" y1="6" x2="6" y2="18" />
                                            <line x1="6" y1="6" x2="18" y2="18" />
                                        </svg>
                                    </button>
                                </div>
                            );
                        })}
                    </div>
                </div>

                {/* Master Dashboard Tab Pane */}
                <div className={`tab-pane ${activeTab === 'master' ? 'active' : ''}`}>
                    <ErrorBoundary title="Master Dashboard Error">
                    <div className="dashboard-pane-header" style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', marginBottom: '1rem', flexWrap: 'wrap', gap: '0.75rem' }}>
                        <div>
                            <h2 style={{ color: 'var(--text-primary)', margin: 0, fontSize: '1.35rem', fontWeight: 700 }}>
                                {uiModels.dashboardView.titleKey ? t(uiModels.dashboardView.titleKey) : uiModels.dashboardView.title}
                            </h2>
                            <span style={{ fontSize: '0.82rem', color: 'var(--text-secondary)' }}>
                                Showing tasks currently assigned to {session?.user || 'you'}.
                            </span>
                        </div>
                        <div style={{ display: 'flex', alignItems: 'center', gap: '0.5rem' }}>
                            <button
                                type="button"
                                onClick={() => fetchPendingServiceRequests()}
                                disabled={srLoading}
                                title="Refresh task queue"
                                style={{
                                    display: 'inline-flex',
                                    alignItems: 'center',
                                    justifyContent: 'center',
                                    background: 'var(--bg-secondary)',
                                    border: '1px solid var(--border-color)',
                                    borderRadius: '6px',
                                    padding: '5px 10px',
                                    fontSize: '0.75rem',
                                    fontWeight: 600,
                                    color: 'var(--text-primary)',
                                    cursor: srLoading ? 'not-allowed' : 'pointer',
                                    gap: '5px'
                                }}
                            >
                                <svg
                                    width="13"
                                    height="13"
                                    viewBox="0 0 24 24"
                                    fill="none"
                                    stroke="currentColor"
                                    strokeWidth="2.2"
                                    strokeLinecap="round"
                                    strokeLinejoin="round"
                                    style={{ animation: srLoading ? 'spin 1s linear infinite' : 'none' }}
                                >
                                    <path d="M21.5 2v6h-6M21.34 15.57a10 10 0 1 1-.57-8.38l5.67-5.67" />
                                </svg>
                                <span>{srLoading ? 'Refreshing...' : 'Refresh'}</span>
                            </button>
                            <span className="badge-pill">
                                {sortedServiceRequests.length} Active Work Items
                            </span>
                        </div>
                    </div>

                    <div className="dashboard-table-container">
                    {sortedServiceRequests.length === 0 ? (
                        <div style={{
                            padding: '2.5rem 1rem',
                            textAlign: 'center',
                            background: 'var(--bg-secondary)',
                            borderRadius: '8px',
                            border: '1px dashed var(--border-color)',
                            color: 'var(--text-muted)'
                        }}>
                            <div style={{ marginBottom: '0.5rem', display: 'flex', justifyContent: 'center' }}>
                                <svg width="32" height="32" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round" style={{ opacity: 0.6 }}>
                                    <path d="M9 11l3 3L22 4" />
                                    <path d="M21 12v7a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h11" />
                                </svg>
                            </div>
                            <div style={{ fontWeight: 600, fontSize: '0.95rem', color: 'var(--text-primary)', marginBottom: '0.25rem' }}>
                                {srLoading
                                    ? 'Querying database repository for pending tasks...'
                                    : `No Pending Service Requests Assigned to ${session?.user || 'You'}`}
                            </div>
                            <div style={{ fontSize: '0.8rem' }}>
                                {srLoading
                                    ? 'Filtering at server database layer by user identity...'
                                    : 'All tasks assigned to your user account are currently resolved or closed.'}
                            </div>
                        </div>
                    ) : (
                        <table className="dynamic-table">
                            <thead>
                                <tr>
                                    <th
                                        onClick={() => { setSortField('id'); setSortAsc(sortField === 'id' ? !sortAsc : true); }}
                                        style={{ cursor: 'pointer', userSelect: 'none' }}
                                        title="Sort by System ID"
                                    >
                                        <span style={{ display: 'inline-flex', alignItems: 'center', gap: '4px' }}>
                                            {t('models.colSystemId')}
                                            {sortField === 'id' && (sortAsc ? ' ↑' : ' ↓')}
                                        </span>
                                    </th>
                                    <th
                                        onClick={() => { setSortField('priority'); setSortAsc(sortField === 'priority' ? !sortAsc : true); }}
                                        style={{ cursor: 'pointer', userSelect: 'none' }}
                                        title="Sort by Priority"
                                    >
                                        <span style={{ display: 'inline-flex', alignItems: 'center', gap: '4px' }}>
                                            {t('models.colPriority')}
                                            {sortField === 'priority' && (sortAsc ? ' ↑' : ' ↓')}
                                        </span>
                                    </th>
                                    <th>{t('models.colDesc')}</th>
                                    <th
                                        onClick={() => { setSortField('user'); setSortAsc(sortField === 'user' ? !sortAsc : true); }}
                                        style={{ cursor: 'pointer', userSelect: 'none' }}
                                        title="Sort by Assigned User"
                                    >
                                        <span style={{ display: 'inline-flex', alignItems: 'center', gap: '4px' }}>
                                            {t('models.colAssignedUser') || 'Assigned User'}
                                            {sortField === 'user' && (sortAsc ? ' ↑' : ' ↓')}
                                        </span>
                                    </th>
                                    <th
                                        onClick={() => { setSortField('age'); setSortAsc(sortField === 'age' ? !sortAsc : true); }}
                                        style={{ cursor: 'pointer', userSelect: 'none' }}
                                        title="Sort by Age"
                                    >
                                        <span style={{ display: 'inline-flex', alignItems: 'center', gap: '4px' }}>
                                            {t('models.colAge')}
                                            {sortField === 'age' && (sortAsc ? ' ↑' : ' ↓')}
                                        </span>
                                    </th>
                                </tr>
                            </thead>
                            <tbody>
                                {sortedServiceRequests.map((sr) => {
                                    const srId = sr.RequestNumber || (sr.Id ? `SR-${sr.Id}` : 'SR');
                                    const priority = sr.Priority || sr.Severity || 'P3';
                                    const age = formatAge(sr.OpeningDate || sr.CreatedAt);
                                    const targetText = sr.EntityTypeName ? `Target: ${sr.EntityTypeName}${sr.EntityId ? ` #${sr.EntityId}` : ''}` : null;
                                    const assignedUser = formatAssignedUser(sr);
                                    return (
                                        <tr key={sr.Id || sr.RequestNumber || Math.random()}>
                                            <td>
                                                <button
                                                    type="button"
                                                    onClick={() => handleOpenTask(sr)}
                                                    style={{
                                                        background: 'none',
                                                        border: 'none',
                                                        padding: 0,
                                                        margin: 0,
                                                        fontFamily: 'monospace',
                                                        fontWeight: 700,
                                                        fontSize: '0.85rem',
                                                        color: 'var(--accent, #2563eb)',
                                                        textDecoration: 'underline',
                                                        cursor: 'pointer',
                                                        textAlign: 'left',
                                                        display: 'inline-flex',
                                                        alignItems: 'center',
                                                        gap: '4px'
                                                    }}
                                                    title={`Open ${srId} in a new tab`}
                                                >
                                                    <span>{srId}</span>
                                                    <svg width="10" height="10" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.5" strokeLinecap="round" strokeLinejoin="round" style={{ opacity: 0.7 }}>
                                                        <path d="M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6" />
                                                        <polyline points="15 3 21 3 21 9" />
                                                        <line x1="10" y1="14" x2="21" y2="3" />
                                                    </svg>
                                                </button>
                                            </td>
                                            <td>
                                                <span style={getPriorityBadgeStyle(priority)}>
                                                    {priority}
                                                </span>
                                            </td>
                                            <td>
                                                <div style={{ fontWeight: 600 }}>{sr.Title || sr.Description || 'Service Request'}</div>
                                                {targetText && (
                                                    <div style={{ fontSize: '11px', color: 'var(--text-muted)' }}>{targetText}</div>
                                                )}
                                                {sr.Status && (
                                                    <span style={{ fontSize: '10px', textTransform: 'uppercase', color: 'var(--text-muted)', letterSpacing: '0.5px' }}>
                                                        Status: {sr.Status}
                                                    </span>
                                                )}
                                            </td>
                                            <td>
                                                {assignedUser ? (
                                                    <span style={{
                                                        display: 'inline-flex',
                                                        alignItems: 'center',
                                                        gap: '5px',
                                                        fontSize: '11px',
                                                        fontWeight: 600,
                                                        color: 'var(--text-primary)'
                                                    }}>
                                                        <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" style={{ color: 'var(--accent)' }}>
                                                            <path d="M20 21v-2a4 4 0 0 0-4-4H8a4 4 0 0 0-4 4v2" />
                                                            <circle cx="12" cy="7" r="4" />
                                                        </svg>
                                                        <span>{assignedUser}</span>
                                                    </span>
                                                ) : (
                                                    <span style={{
                                                        color: 'var(--text-muted)',
                                                        fontSize: '11px',
                                                        fontStyle: 'italic'
                                                    }}>
                                                        Unassigned
                                                    </span>
                                                )}
                                            </td>
                                            <td>{age}</td>
                                        </tr>
                                    );
                                })}
                            </tbody>
                        </table>
                    )}
                    </div>

                    <h2 style={{ marginTop: '2.5rem', color: 'var(--text-primary)', marginBottom: '0.5rem', fontSize: '1.35rem', fontWeight: 700 }}>
                        {uiModels.searchView.titleKey ? t(uiModels.searchView.titleKey) : uiModels.searchView.title}
                    </h2>
                    <ModelDrivenForm schema={uiModels.searchView} mnemonic={session?.tenantMnemonic} />
                    </ErrorBoundary>
                </div>

                {/* Contextual / Entity Tab Panes */}
                {openTabs.map(tab => (
                    <div key={tab.id} className={`tab-pane ${activeTab === tab.id ? 'active' : ''}`}>
                        <ErrorBoundary
                            title={`Error in ${tab.data ? (tab.title || tab.id) : (tab.titleKey ? t(tab.titleKey) : tab.title)}`}
                            onClose={(e) => closeTab(e || { stopPropagation: () => {} }, tab.id)}
                        >
                            <div className="tab-pane-header">
                                <h2 style={{ color: 'var(--text-primary)', margin: 0, fontSize: '1.15rem', fontWeight: 700, letterSpacing: '-0.2px' }}>
                                    {tab.data
                                        ? (tab.title || tab.id)
                                        : (tab.titleKey ? t(tab.titleKey) : tab.title)}
                                </h2>
                                {tab.module && (
                                    <span style={{
                                        fontFamily: 'monospace',
                                        fontSize: '11px',
                                        padding: '2px 8px',
                                        borderRadius: '4px',
                                        background: 'var(--bg-secondary, #f1f5f9)',
                                        color: 'var(--text-secondary, #475569)',
                                        border: '1px solid var(--border-color, #cbd5e1)'
                                    }}>
                                        MODULE: {tab.module.toUpperCase()}
                                    </span>
                                )}
                            </div>

                            {/* Render ProjectionGridView for /library search results, DynamicEntityForm for CRUD records, otherwise ModelDrivenForm */}
                            {tab.isProjection || tab.type === 'projection' || Array.isArray(tab.rows) ? (
                                <ProjectionGridView
                                    rows={tab.rows || tab.data}
                                    pagedData={tab.pagedData}
                                    currentSort={tab.sort || tab.currentSort}
                                    searchSpec={tab.searchSpec}
                                    criteria={tab.criteria}
                                    module={tab.module || session?.activeModule}
                                    mnemonic={session?.tenantMnemonic}
                                    rootEntity={tab.rootEntity}
                                    onBatchUpdate={(newRows, newPagedData) => {
                                        const count = Array.isArray(newRows) ? newRows.length : 0;
                                        const total = (newPagedData && newPagedData.total_records !== undefined) ? newPagedData.total_records : count;
                                        const entityName = tab.rootEntity || 'Record';
                                        handleTabUpdated(tab.id, {
                                            rows: newRows,
                                            pagedData: newPagedData,
                                            title: `${entityName} Results (${count} records of ${total})`
                                        });
                                    }}
                                />
                            ) : tab.data ? (
                                <DynamicEntityForm
                                    record={tab.data}
                                    entityName={tab.entity || ''}
                                    module={tab.module || session?.activeModule}
                                    mnemonic={session?.tenantMnemonic}
                                    onSaveSuccess={(updated) => handleTabRecordSaved(tab.id, updated)}
                                />
                            ) : (
                                <ModelDrivenForm schema={tab} mnemonic={session?.tenantMnemonic} />
                            )}
                        </ErrorBoundary>
                    </div>
                ))}
            </main>

            {/* Column 3: Jeeboombaa Chat (Third Column, minimized tray, or fullscreen) */}
            {chatOpen && (
                <LocalAgentChat
                    session={session}
                    activeModule={session?.activeModule}
                    isOpen={chatOpen}
                    setIsOpen={setChatOpen}
                    isMinimized={chatMinimized}
                    setIsMinimized={setChatMinimized}
                    isFullscreen={chatFullscreen}
                    setIsFullscreen={setChatFullscreen}
                />
            )}

            {/* Bottom Floating Chat Launcher Icon (visible only when chat is closed) */}
            {!chatOpen && (
                <button
                    className="floating-chat-trigger"
                    onClick={() => {
                        setChatOpen(true);
                        setChatMinimized(false);
                    }}
                    title={t('workspace.openJeeboombaaTitle')}
                    aria-label="Open Jeeboombaa"
                >
                    <svg width="22" height="22" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round" strokeLinejoin="round">
                        <path d="M21 15a2 2 0 0 1-2 2H7l-4 4V5a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2z" />
                    </svg>
                </button>
            )}
        </div>
    );
}