import React, { useState } from 'react';
import { apiService } from '../services/apiClient.js';
import { getTenantMnemonic } from '../services/tenant.js';
import { useI18n } from '../services/i18n.jsx';
import { emitOpenEntityTab } from '../services/workspaceEvents.js';

export default function ModelDrivenForm({ schema, mnemonic }) {
    const { t } = useI18n();
    const [formData, setFormData] = useState({});
    const [loading, setLoading] = useState(false);
    const [result, setResult] = useState(null);
    const [error, setError] = useState('');

    if (!schema) return null;

    const tenantMnemonic = mnemonic || getTenantMnemonic();

    const handleFieldChange = (fieldId, val) => {
        setFormData(prev => ({ ...prev, [fieldId]: val }));
    };

    const handleSubmit = async (e) => {
        e.preventDefault();
        setError('');
        setResult(null);
        setLoading(true);

        const targetModule = schema.module;
        if (!targetModule) {
            setError(t('forms.restFailed', { error: 'Schema is missing required "module" specification.' }));
            setLoading(false);
            return;
        }
        const targetPath = schema.path || 'library';

        try {
            const resp = await apiService(targetModule, targetPath, {
                method: 'POST',
                mnemonic: tenantMnemonic,
                body: {
                    ...formData,
                    submitted_at: new Date().toISOString()
                }
            });

            if (resp.ok) {
                const data = await resp.json();
                setResult(data);
            } else {
                let errText = t('forms.statusReturned', { status: resp.status });
                try {
                    const errJson = await resp.json();
                    if (errJson?.error) errText = errJson.error;
                } catch (_) {}
                setError(errText);
            }
        } catch (err) {
            setError(t('forms.restFailed', { error: err.message }));
        } finally {
            setLoading(false);
        }
    };

    return (
        <div className="model-driven-card">
            <form onSubmit={handleSubmit}>
                <div style={{ fontSize: '0.8rem', color: 'var(--text-secondary)', marginBottom: '0.75rem', fontFamily: 'monospace' }}>
                    {t('forms.restTarget', { path: `/api/${tenantMnemonic}/s/${schema.module}/${schema.path || 'library'}` })}
                </div>
                <div className="dynamic-form">
                    {schema.fields && schema.fields.map((f, i) => (
                        <div className="form-group" key={i}>
                            <label>{f.labelKey ? t(f.labelKey) : (t(f.label) || f.label)}</label>
                            {f.type === 'select' ? (
                                <select
                                    className="form-control"
                                    value={formData[f.id] || ''}
                                    onChange={e => handleFieldChange(f.id, e.target.value)}
                                >
                                    <option value="">{t('forms.selectPlaceholder')}</option>
                                    {f.options.map((opt, idx) => (
                                        <option key={idx} value={opt}>
                                            {f.optionKeys && f.optionKeys[idx] ? t(f.optionKeys[idx]) : opt}
                                        </option>
                                    ))}
                                </select>
                            ) : (
                                <input
                                    type={f.type}
                                    className="form-control"
                                    placeholder={f.placeholderKey ? t(f.placeholderKey) : (f.placeholder || '')}
                                    value={formData[f.id] || ''}
                                    onChange={e => handleFieldChange(f.id, e.target.value)}
                                />
                            )}
                        </div>
                    ))}
                </div>
                {schema.actions ? (
                    schema.actions.map((act, i) => (
                        <button key={i} type="submit" className="btn form-submit-btn" disabled={loading} style={{ opacity: loading ? 0.7 : 1 }}>
                            {loading ? t('forms.submitting') : (act.labelKey ? t(act.labelKey) : (t(act.label) || act.label))}
                        </button>
                    ))
                ) : (
                    <button type="submit" className="btn form-submit-btn" disabled={loading} style={{ opacity: loading ? 0.7 : 1 }}>
                        {loading ? t('forms.submitting') : t('forms.processTransaction')}
                    </button>
                )}
            </form>

            {error && (
                <div style={{
                    marginTop: '1rem',
                    padding: '0.75rem',
                    borderRadius: '4px',
                    background: 'var(--danger-bg, #fef2f2)',
                    border: '1px solid var(--danger-border, #fecaca)',
                    color: 'var(--danger, #dc2626)',
                    fontSize: '0.85rem'
                }}>
                    ❌ {error}
                </div>
            )}

            {result && (
                <div style={{
                    marginTop: '1rem',
                    padding: '0.75rem',
                    borderRadius: '6px',
                    background: 'var(--success-bg, #f0fdf4)',
                    border: '1px solid var(--success-border, #86efac)'
                }}>
                    <div style={{
                        fontSize: '0.8rem',
                        color: 'var(--success, #16a34a)',
                        fontWeight: 'bold',
                        marginBottom: '0.5rem'
                    }}>
                        ✅ {t('forms.responseSuccess')}
                    </div>
                    {((result && Array.isArray(result.records)) || Array.isArray(result)) && (
                        <div style={{ marginBottom: '0.75rem' }}>
                            <button
                                type="button"
                                className="btn"
                                style={{
                                    fontSize: '0.8rem',
                                    padding: '6px 14px',
                                    display: 'inline-flex',
                                    alignItems: 'center',
                                    gap: '6px',
                                    background: 'var(--accent, #2563eb)',
                                    color: '#ffffff',
                                    border: 'none',
                                    borderRadius: '4px',
                                    cursor: 'pointer'
                                }}
                                onClick={() => {
                                    const records = Array.isArray(result.records) ? result.records : result;
                                    emitOpenEntityTab({
                                        id: `grid_${schema.id || 'search'}_${Date.now()}`,
                                        title: `${schema.title || 'Search Results'} (${records.length})`,
                                        type: 'projection',
                                        isProjection: true,
                                        rows: records,
                                        pagedData: result.total_records !== undefined ? result : null,
                                        module: schema.module
                                    });
                                }}
                            >
                                📊 Open in Grid View ({result.total_records !== undefined ? result.total_records : (result.records || result).length} records)
                            </button>
                        </div>
                    )}
                    <pre style={{
                        margin: 0,
                        fontSize: '0.75rem',
                        maxHeight: '180px',
                        overflow: 'auto',
                        background: 'var(--bg-primary, #ffffff)',
                        border: '1px solid var(--border-subtle, #e2e8f0)',
                        color: 'var(--text-primary, #0f172a)',
                        padding: '0.75rem',
                        borderRadius: '4px'
                    }}>
                        {JSON.stringify(result, null, 2)}
                    </pre>
                </div>
            )}
        </div>
    );
}