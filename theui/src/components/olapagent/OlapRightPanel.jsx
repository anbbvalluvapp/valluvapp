import React, { useMemo, useState } from 'react';
import { useI18n } from '../../services/i18n.jsx';

const ACRONYMS = new Set(['kpi', 'sql', 'olap', 'icd', 'scd2']);
const CONNECTORS = new Set(['by', 'and', 'of', 'vs', 'in', 'for']);

function humanizeToolName(name) {
  const parts = String(name || '').split('_').filter(Boolean);
  return parts
    .map((part, idx) => {
      const low = part.toLowerCase();
      if (ACRONYMS.has(low)) return low.toUpperCase();
      if (idx > 0 && CONNECTORS.has(low)) return low;
      return low.charAt(0).toUpperCase() + low.slice(1);
    })
    .join(' ');
}

function ScopeChipGroup({ label, values }) {
  const items = Array.isArray(values) && values.length > 0 ? values : ['ALL'];
  return (
    <div className="olap-scope-row">
      <span className="olap-scope-label">{label}</span>
      <div className="olap-chip-group">
        {items.map((v) => (
          <span key={v} className={`olap-scope-chip ${v === 'ALL' ? 'all' : ''}`}>
            {v}
          </span>
        ))}
      </div>
    </div>
  );
}

export default function OlapRightPanel({
  activeView,
  entitlements,
  tenant,
  user,
  tools,
  onUseSamplePrompt,
}) {
  const { t } = useI18n();
  const [metricFilter, setMetricFilter] = useState('');
  const [expandedMap, setExpandedMap] = useState({});

  const activeEnt = entitlements || {};
  const displayName = user?.username || activeEnt.name || activeEnt.user_id || t('olap.signedInUser');
  const userId = activeEnt.user_id || user?.user_id || user?.username || '-';
  const tenantName = activeEnt.tenant || tenant || '-';
  const enabledModules = Array.isArray(activeEnt.modules) ? activeEnt.modules : [];
  const roles = Array.isArray(activeEnt.roles) && activeEnt.roles.length
    ? activeEnt.roles
    : (user?.role ? [user.role] : []);
  const roleGrants = Array.isArray(activeEnt.role_grants) ? activeEnt.role_grants : [];

  const filteredTools = useMemo(() => {
    const q = metricFilter.trim().toLowerCase();
    if (!q) return tools || [];
    return (tools || []).filter((tool) => {
      const title = (tool.title || humanizeToolName(tool.name)).toLowerCase();
      return (
        title.includes(q) ||
        (tool.name || '').toLowerCase().includes(q) ||
        (tool.category || '').toLowerCase().includes(q) ||
        (tool.description || '').toLowerCase().includes(q)
      );
    });
  }, [tools, metricFilter]);

  const toggleTool = (toolName) => {
    setExpandedMap((prev) => ({
      ...prev,
      [toolName]: !prev[toolName],
    }));
  };

  const handleExpandAll = () => {
    setExpandedMap((prev) => {
      const next = { ...prev };
      for (const tool of filteredTools) {
        next[tool.name] = true;
      }
      return next;
    });
  };

  const handleCollapseAll = () => {
    setExpandedMap({});
  };

  const allVisibleExpanded = filteredTools.length > 0 && filteredTools.every((tool) => Boolean(expandedMap[tool.name]));
  const anyVisibleExpanded = filteredTools.some((tool) => Boolean(expandedMap[tool.name]));

  return (
    <div
      className="olap-tab-body"
      aria-label={activeView === 'metrics' ? t('olap.configuredTools') : t('olap.rolesAndAccess')}
    >
      <div className="olap-rp-body">
        {activeView === 'entitlements' && (
          <div className="olap-ent-sections">
            <section className="olap-rp-section">
              <div className="olap-rp-section-title">{t('olap.identitySection')}</div>
              <div className="olap-ent-card">
                <div className="olap-ent-kv">
                  <span className="olap-ent-k">{t('olap.signedInUser')}</span>
                  <span className="olap-ent-v olap-ent-strong">{displayName}</span>
                </div>
                <div className="olap-ent-kv">
                  <span className="olap-ent-k">{t('olap.userIdLabel')}</span>
                  <code className="olap-ent-code">{userId}</code>
                </div>
                <div className="olap-ent-kv">
                  <span className="olap-ent-k">{t('olap.tenantLabel')}</span>
                  <span className="olap-ent-v">{tenantName}</span>
                </div>
                {enabledModules.length > 0 && (
                  <div className="olap-ent-kv olap-ent-kv-stack">
                    <span className="olap-ent-k">{t('olap.modulesLabel')}</span>
                    <div className="olap-chip-group">
                      {enabledModules.map((mod) => (
                        <span key={mod} className="olap-scope-chip">{mod}</span>
                      ))}
                    </div>
                  </div>
                )}
              </div>
            </section>

            <section className="olap-rp-section">
              <div className="olap-rp-section-title">{t('olap.rolesSection')}</div>
              <div className="olap-chip-group">
                {roles.map((r) => (
                  <span key={r} className="olap-badge">{r}</span>
                ))}
              </div>
            </section>

            <section className="olap-rp-section">
              <div className="olap-rp-section-title">{t('olap.effectiveScopeSection')}</div>
              <div className="olap-ent-card olap-scope-stack">
                <ScopeChipGroup label={t('olap.statesLabel')} values={activeEnt.states} />
                <ScopeChipGroup label={t('olap.branchesLabel')} values={activeEnt.branches} />
                <ScopeChipGroup label={t('olap.facilitiesLabel')} values={activeEnt.facilities} />
              </div>
            </section>

            {roleGrants.length > 0 && (
              <section className="olap-rp-section">
                <div className="olap-rp-section-title">{t('olap.roleGrantsSection')}</div>
                <div className="olap-grant-list">
                  {roleGrants.map((g, idx) => {
                    const since = g.since || t('olap.openEnded');
                    const till = g.till || t('olap.openEnded');
                    const subScopes = Array.isArray(g.sub_scopes) ? g.sub_scopes : [];
                    return (
                      <div key={`${g.role}-${g.scope_code || 'all'}-${idx}`} className="olap-ent-card olap-grant-card">
                        <div className="olap-grant-top">
                          <span className="olap-badge">{g.role}</span>
                          <span className="olap-grant-scope">
                            {g.scope_name || g.scope_code || 'ALL'}
                            {g.scope_code && g.scope_name && g.scope_name !== g.scope_code ? ` (${g.scope_code})` : ''}
                          </span>
                          {g.scope_mode && <span className="olap-pill-muted">{g.scope_mode}</span>}
                        </div>
                        <div className="olap-grant-tenure">
                          <span className="olap-ent-k">{t('olap.effectiveTenure')}:</span>{' '}
                          <span>{since} → {till}</span>
                        </div>
                        <div className="olap-scope-stack">
                          <ScopeChipGroup label={t('olap.statesLabel')} values={g.states} />
                          <ScopeChipGroup label={t('olap.branchesLabel')} values={g.branches} />
                          <ScopeChipGroup label={t('olap.facilitiesLabel')} values={g.facilities} />
                        </div>
                        {subScopes.length > 0 && (
                          <details className="olap-subscopes-details">
                            <summary>{t('olap.scopeHierarchy', { count: subScopes.length })}</summary>
                            <div className="olap-subscopes-list">
                              {subScopes.map((sn) => (
                                <div key={`${sn.kind}-${sn.code}`} className="olap-subscope-node">
                                  <div className="olap-subscope-head">
                                    <span className="olap-pill-muted">{sn.kind || 'NODE'}</span>
                                    <strong>{sn.name || sn.code}</strong>
                                    <code className="olap-ent-code">{sn.code}</code>
                                    {sn.parent_code && (
                                      <span className="olap-meta-text">↳ {sn.parent_code}</span>
                                    )}
                                  </div>
                                  <div className="olap-subscope-values">
                                    {Array.isArray(sn.states) && sn.states.length > 0 && (
                                      <span>{t('olap.statesLabel')}: {sn.states.join(', ')}</span>
                                    )}
                                    {Array.isArray(sn.branches) && sn.branches.length > 0 && (
                                      <span>{t('olap.branchesLabel')}: {sn.branches.join(', ')}</span>
                                    )}
                                    {Array.isArray(sn.facilities) && sn.facilities.length > 0 && (
                                      <span>{t('olap.facilitiesLabel')}: {sn.facilities.join(', ')}</span>
                                    )}
                                  </div>
                                </div>
                              ))}
                            </div>
                          </details>
                        )}
                      </div>
                    );
                  })}
                </div>
              </section>
            )}
          </div>
        )}

        {activeView === 'metrics' && (
          <div className="olap-metrics-pane">
            <div className="olap-metrics-toolbar">
              <input
                type="text"
                className="olap-search-input olap-metrics-filter"
                placeholder={t('olap.filterMetrics')}
                value={metricFilter}
                onChange={(e) => setMetricFilter(e.target.value)}
              />
              <div className="olap-metrics-bulk-actions">
                <button
                  type="button"
                  className="olap-btn-ghost"
                  onClick={handleExpandAll}
                  disabled={filteredTools.length === 0 || allVisibleExpanded}
                >
                  {t('olap.expandAll')}
                </button>
                <button
                  type="button"
                  className="olap-btn-ghost"
                  onClick={handleCollapseAll}
                  disabled={!anyVisibleExpanded}
                >
                  {t('olap.collapseAll')}
                </button>
              </div>
            </div>

            {filteredTools.length === 0 ? (
              <div className="olap-empty-sidebar">{t('olap.noMetricsFound')}</div>
            ) : (
              <div className="olap-metrics-list">
                {filteredTools.map((tool) => {
                  const isExpanded = Boolean(expandedMap[tool.name]);
                  const title = tool.title || humanizeToolName(tool.name);
                  const params = Array.isArray(tool.parameters) ? tool.parameters : [];
                  const paramMeta = tool.param_meta || {};
                  const defaults = tool.defaults || {};
                  const scopeBindings = tool.scope_bindings || {};
                  const tags = Array.isArray(tool.tags) ? tool.tags : [];

                  return (
                    <div key={tool.name} className={`olap-metric-card ${isExpanded ? 'expanded' : ''}`}>
                      <button
                        type="button"
                        className="olap-metric-header"
                        aria-expanded={isExpanded}
                        onClick={() => toggleTool(tool.name)}
                      >
                        <svg
                          className={`olap-metric-chevron ${isExpanded ? 'rotated' : ''}`}
                          width="13"
                          height="13"
                          viewBox="0 0 24 24"
                          fill="none"
                          stroke="currentColor"
                          strokeWidth="2.2"
                          strokeLinecap="round"
                          strokeLinejoin="round"
                        >
                          <polyline points="9 18 15 12 9 6" />
                        </svg>
                        <span className="olap-metric-title">{title}</span>
                        <span className="olap-metric-badges">
                          {tool.category && <span className="olap-pill-muted">{tool.category}</span>}
                          {tool.ui_representation && <span className="olap-badge">{tool.ui_representation}</span>}
                        </span>
                      </button>

                      {isExpanded && (
                        <div className="olap-metric-body">
                          <p className="olap-metric-desc">{tool.description}</p>

                          <div className="olap-metric-meta-strip">
                            <span>
                              {t('olap.toolIdLabel')}: <code className="olap-ent-code">{tool.name}</code>
                            </span>
                            {tool.module && <span className="olap-pill-muted">{tool.module}</span>}
                            {tool.grain && <span className="olap-pill-muted">grain:{tool.grain}</span>}
                            {tool.period_policy && tool.period_policy !== 'none' && (
                              <span className="olap-pill-muted">period:{tool.period_policy}</span>
                            )}
                            {tags.map((tag) => (
                              <span key={tag} className="olap-pill-muted">#{tag}</span>
                            ))}
                          </div>

                          <div className="olap-metric-params-section">
                            <div className="olap-rp-subsection-title">{t('olap.parametersLabel')}</div>
                            {params.length === 0 ? (
                              <div className="olap-meta-text">{t('olap.noParameters')}</div>
                            ) : (
                              <div className="olap-param-list">
                                {params.map((pName) => {
                                  const pm = paramMeta[pName] || {};
                                  const defVal = defaults[pName];
                                  const scopeBind = scopeBindings[pName];
                                  const enumVals = Array.isArray(pm.values) ? pm.values : [];
                                  return (
                                    <div key={pName} className="olap-param-item">
                                      <div className="olap-param-head">
                                        <code className="olap-ent-code">{pName}</code>
                                        {pm.type && <span className="olap-pill-muted">{pm.type}</span>}
                                        {pm.role && <span className="olap-pill-muted">{pm.role}</span>}
                                        {scopeBind && (
                                          <span className="olap-pill-muted">
                                            {t('olap.scopeBoundLabel')}:{scopeBind}
                                          </span>
                                        )}
                                        {defVal && (
                                          <span className="olap-pill-muted">
                                            {t('olap.defaultLabel')}={defVal}
                                          </span>
                                        )}
                                      </div>
                                      {enumVals.length > 0 && (
                                        <div className="olap-meta-text">
                                          [{enumVals.join(' | ')}]
                                        </div>
                                      )}
                                      {pm.desc && <div className="olap-meta-text">{pm.desc}</div>}
                                    </div>
                                  );
                                })}
                              </div>
                            )}
                          </div>

                          {tool.sample_prompt && (
                            <div className="olap-metric-sample">
                              <div className="olap-metric-sample-text">
                                <span className="olap-rp-subsection-title">{t('olap.samplePromptLabel')}:</span>{' '}
                                <span>&ldquo;{tool.sample_prompt}&rdquo;</span>
                              </div>
                              {onUseSamplePrompt && (
                                <button
                                  type="button"
                                  className="olap-btn-ghost"
                                  onClick={() => onUseSamplePrompt(tool.sample_prompt)}
                                >
                                  {t('olap.usePrompt')}
                                </button>
                              )}
                            </div>
                          )}
                        </div>
                      )}
                    </div>
                  );
                })}
              </div>
            )}
          </div>
        )}
      </div>
    </div>
  );
}
