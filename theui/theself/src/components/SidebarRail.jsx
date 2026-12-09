import React, { useState } from 'react';
import { useI18n } from '../services/i18n.jsx';
import { SUPPORTED_LOCALES } from '../locales/index.js';
import ThemeBar from './ThemeBar.jsx';
import { CloseIcon, PlusIcon, ChevronIcon, TrashIcon, SignOutIcon } from './Icons.jsx';

export default function SidebarRail({
  brandName,
  me,
  conversations,
  activeView,
  activeConversationId,
  activeEntity,
  ttlSeconds,
  theme,
  onChangeTheme,
  onNewChat,
  onSelectConversation,
  onDeleteConversation,
  onSelectEntity,
  onOpenSupport,
  onOpenRaiseSR,
  onOpenProfile,
  onCollapse,
  onLogout
}) {
  const { t, locale, setLocale, resolveGridLabel } = useI18n();
  const [chatsOpen, setChatsOpen] = useState(true);
  const [recordsOpen, setRecordsOpen] = useState(true);

  const navItems = Array.isArray(me?.navigation) ? me.navigation : [];
  const tier1Items = navItems.filter((n) => n.tier !== 'tier2');
  const tier2Items = navItems.filter((n) => n.tier === 'tier2');
  const chatEnabled = Boolean(me?.chat?.enabled);
  const displayName = me?.user?.displayName || me?.user?.loginId || '';
  const initials = displayName
    .split(/\s+/)
    .filter(Boolean)
    .slice(0, 2)
    .map((p) => p.charAt(0).toUpperCase())
    .join('') || 'U';

  const formatTTL = (sec) => {
    if (sec === null || sec === undefined) return '';
    const m = Math.floor(sec / 60);
    const s = sec % 60;
    return `${m}:${String(s).padStart(2, '0')}`;
  };

  return (
    <aside className="sc-rail" aria-label={t('app.title')}>
      <div className="sc-rail-header">
        <div className="sc-brand">
          <div className="sc-brand-mark">{(brandName || 'S').charAt(0).toUpperCase()}</div>
          <div className="sc-brand-text">
            <span className="sc-brand-name">{brandName || t('app.title')}</span>
            <span className="sc-brand-sub">{t('app.poweredBy')}</span>
          </div>
        </div>
        <button
          type="button"
          className="sc-icon-btn"
          onClick={onCollapse}
          title={t('nav.collapseSidebar')}
          aria-label={t('nav.collapseSidebar')}
        >
          <CloseIcon size={15} />
        </button>
      </div>

      <div className="sc-rail-scroll">
        {chatEnabled && (
          <button type="button" className="sc-new-chat-btn" onClick={onNewChat}>
            <PlusIcon size={15} />
            <span>{t('nav.newChat')}</span>
          </button>
        )}

        {chatEnabled && (
          <div>
            <button
              type="button"
              className="sc-rail-section-title"
              onClick={() => setChatsOpen((v) => !v)}
              aria-expanded={chatsOpen}
            >
              <span>{t('nav.recentChats')}</span>
              <ChevronIcon size={13} direction={chatsOpen ? 'down' : 'right'} />
            </button>
            {chatsOpen && (
              <div className="sc-rail-list">
                {(!conversations || conversations.length === 0) ? (
                  <div className="sc-muted" style={{ padding: '0.35rem 0.65rem', fontSize: '0.8rem' }}>
                    {t('nav.noChats')}
                  </div>
                ) : (
                  conversations.map((conv) => {
                    const cid = conv.ConversationId || conv.Id;
                    const isActive = activeView === 'chat' && activeConversationId === cid;
                    return (
                      <div key={cid} className="sc-rail-chat-row">
                        <button
                          type="button"
                          className={`sc-rail-item ${isActive ? 'active' : ''}`}
                          onClick={() => onSelectConversation(cid)}
                          title={conv.Title || cid}
                        >
                          <span className="sc-rail-item-label">{conv.Title || cid}</span>
                        </button>
                        <button
                          type="button"
                          className="sc-rail-chat-del"
                          aria-label={t('common.close')}
                          title={t('common.close')}
                          onClick={(e) => {
                            e.stopPropagation();
                            onDeleteConversation(cid);
                          }}
                        >
                          <TrashIcon size={13} />
                        </button>
                      </div>
                    );
                  })
                )}
              </div>
            )}
          </div>
        )}

        <div>
          <button
            type="button"
            className="sc-rail-section-title"
            onClick={() => setRecordsOpen((v) => !v)}
            aria-expanded={recordsOpen}
          >
            <span>{t('nav.myRecords')}</span>
            <ChevronIcon size={13} direction={recordsOpen ? 'down' : 'right'} />
          </button>
          {recordsOpen && (
            <div className="sc-rail-list">
              {me?.root?.entity && (
                <button
                  type="button"
                  className={`sc-rail-item ${activeView === 'records' && activeEntity === me.root.entity ? 'active' : ''}`}
                  onClick={() => onSelectEntity(me.root.entity, me.root.id)}
                >
                  <span className="sc-rail-item-label">
                    {resolveGridLabel(me.root.i18nKey, me.root.entity)}
                  </span>
                  <span className="sc-badge">{t('nav.accountOverview')}</span>
                </button>
              )}

              {tier1Items.map((item) => {
                const isActive = activeView === 'records' && activeEntity === item.entity;
                return (
                  <button
                    key={item.entity}
                    type="button"
                    className={`sc-rail-item ${isActive ? 'active' : ''}`}
                    onClick={() => onSelectEntity(item.entity)}
                  >
                    <span className="sc-rail-item-label">
                      {resolveGridLabel(item.i18nKey, item.entity)}
                    </span>
                    <span className="sc-badge">{item.count}{item.truncated ? '+' : ''}</span>
                  </button>
                );
              })}

              {tier2Items.length > 0 && (
                <div className="sc-muted" style={{ fontSize: '0.72rem', padding: '0.4rem 0.65rem 0.15rem' }}>
                  {t('nav.referenceInfo')}
                </div>
              )}
              {tier2Items.map((item) => {
                const isActive = activeView === 'records' && activeEntity === item.entity;
                return (
                  <button
                    key={item.entity}
                    type="button"
                    className={`sc-rail-item ${isActive ? 'active' : ''}`}
                    onClick={() => onSelectEntity(item.entity)}
                  >
                    <span className="sc-rail-item-label">
                      {resolveGridLabel(item.i18nKey, item.entity)}
                    </span>
                    <span className="sc-badge">{item.count}</span>
                  </button>
                );
              })}
            </div>
          )}
        </div>

        <div>
          <div className="sc-rail-section-title" style={{ cursor: 'default' }}>
            <span>{t('nav.support')}</span>
          </div>
          <div className="sc-rail-list">
            <button
              type="button"
              className={`sc-rail-item ${activeView === 'support' ? 'active' : ''}`}
              onClick={onOpenSupport}
            >
              <span className="sc-rail-item-label">{t('nav.support')}</span>
              {Number(me?.openSrCount || 0) > 0 && (
                <span className="sc-badge sc-badge-accent">{me.openSrCount}</span>
              )}
            </button>
            <button type="button" className="sc-rail-item" onClick={onOpenRaiseSR}>
              <span className="sc-rail-item-label" style={{ display: 'inline-flex', alignItems: 'center', gap: '0.45rem' }}>
                <PlusIcon size={14} />
                <span>{t('nav.raiseRequest')}</span>
              </span>
            </button>
          </div>
        </div>
      </div>

      <div className="sc-rail-footer">
        <button
          type="button"
          className={`sc-user-pill ${activeView === 'profile' ? 'active' : ''}`}
          onClick={onOpenProfile}
        >
          <span className="sc-avatar">{initials}</span>
          <div style={{ flex: 1, minWidth: 0 }}>
            <div style={{ fontWeight: 600, fontSize: '0.86rem', whiteSpace: 'nowrap', overflow: 'hidden', textOverflow: 'ellipsis' }}>
              {displayName}
            </div>
            <div className="sc-muted" style={{ fontSize: '0.73rem' }}>
              {t('nav.profile')} {ttlSeconds ? `· ${formatTTL(ttlSeconds)}` : ''}
            </div>
          </div>
        </button>

        <div className="sc-utility-row">
          <ThemeBar theme={theme} onChangeTheme={onChangeTheme} popover />
          <select
            className="sc-locale-select"
            aria-label={t('nav.localeLabel')}
            value={locale}
            onChange={(e) => setLocale(e.target.value)}
          >
            {SUPPORTED_LOCALES.map((loc) => (
              <option key={loc.id} value={loc.id}>
                {loc.native}
              </option>
            ))}
          </select>
          <button
            type="button"
            className="sc-icon-btn sc-icon-btn-danger"
            onClick={onLogout}
            title={t('auth.signOut')}
            aria-label={t('auth.signOut')}
          >
            <SignOutIcon size={16} />
          </button>
        </div>
      </div>
    </aside>
  );
}
