import React, { useState, useEffect, useMemo } from 'react';
import { loadTenantSchema, formatFieldLabel } from '../services/entityMetadata.js';
import { apiService } from '../services/apiClient.js';
import { getTenantLimitPerFetch } from '../services/tenant.js';
import { useI18n } from '../services/i18n.jsx';
import { emitOpenEntityTab } from '../services/workspaceEvents.js';

const MAX_ATTRIBUTES = 5;
const MAX_CONDITIONS = 5;

const OPERATORS_BY_TYPE = {
    text: [
        { value: 'ilike', labelKey: 'search.opContains' },
        { value: 'starts_with', labelKey: 'search.opStartsWith' },
        { value: 'ends_with', labelKey: 'search.opEndsWith' },
        { value: 'eq', label: '=' },
        { value: 'ne', label: '!=' }
    ],
    number: [
        { value: 'eq', label: '=' },
        { value: 'ne', label: '!=' },
        { value: 'gt', label: '>' },
        { value: 'gte', label: '>=' },
        { value: 'lt', label: '<' },
        { value: 'lte', label: '<=' }
    ],
    date: [
        { value: 'eq', label: '=' },
        { value: 'ne', label: '!=' },
        { value: 'gt', label: '>' },
        { value: 'gte', label: '>=' },
        { value: 'lt', label: '<' },
        { value: 'lte', label: '<=' }
    ],
    bool: [
        { value: 'eq', label: '=' },
        { value: 'ne', label: '!=' }
    ]
};

function getOperatorsForType(inputType) {
    return OPERATORS_BY_TYPE[inputType] || OPERATORS_BY_TYPE.text;
}

function simpleEntityName(typeName = '') {
    return typeName.includes('.') ? typeName.split('.').pop() : typeName;
}

function inferAttrInputType(col) {
    const gt = String(col?.goType || '').toLowerCase();
    const temp = String(col?.temporality || '').toLowerCase();
    if (gt.includes('time') || temp === 'date' || temp === 'datetime' || temp === 'timestamp') return 'date';
    if (gt.includes('int') || gt.includes('uint') || gt.includes('float')) return 'number';
    if (gt.includes('bool')) return 'bool';
    return 'text';
}

function isTimestampColumn(col) {
    const temp = String(col?.temporality || '').toLowerCase();
    return temp === 'timestamp' || temp === 'datetime';
}

function nextUtcDateISO(yyyyMmDd) {
    const [y, m, d] = yyyyMmDd.split('-').map(Number);
    return new Date(Date.UTC(y, m - 1, d + 1)).toISOString().slice(0, 10);
}

function findColumnByField(table, fieldName) {
    if (!table || !Array.isArray(table.columns) || !fieldName) return null;
    const target = fieldName.toLowerCase();
    return table.columns.find((c) => String(c.fieldName || '').toLowerCase() === target) || null;
}

/**
 * Resolves up to 5 searchable attributes strictly from the model's HasSearchParams metadata
 * (direct Go field names or 1-level Rel.Attr paths). Zero hardcoded field names or heuristics.
 */
function buildSearchAttributes(table, allTablesBySimple) {
    if (!table || !Array.isArray(table.searchParams) || table.searchParams.length === 0) return [];
    const attrs = [];

    for (const rawParam of table.searchParams) {
        if (attrs.length >= MAX_ATTRIBUTES) break;
        const param = String(rawParam || '').trim();
        if (!param) continue;

        if (param.includes('.')) {
            const parts = param.split('.');
            if (parts.length !== 2) continue;
            const [relName, attrName] = parts.map((p) => p.trim());
            if (!relName || !attrName) continue;

            const rel = (table.relations || []).find(
                (r) => String(r.fieldName || '').toLowerCase() === relName.toLowerCase()
            );
            if (!rel) continue;

            const targetSimple = simpleEntityName(rel.targetTypeName || rel.fieldName);
            const targetTbl = allTablesBySimple.get(targetSimple.toLowerCase());
            const col = findColumnByField(targetTbl, attrName);
            if (!col) continue;

            attrs.push({
                field: `${rel.fieldName}.${col.fieldName}`,
                label: `${formatFieldLabel(rel.fieldName)} ${formatFieldLabel(col.fieldName)}`,
                inputType: inferAttrInputType(col),
                isTimestamp: isTimestampColumn(col),
                joinAlias: rel.fieldName,
                joinType: targetSimple,
                joinField: col.fieldName
            });
        } else {
            const col = findColumnByField(table, param);
            if (!col) continue;

            attrs.push({
                field: col.fieldName,
                label: formatFieldLabel(col.fieldName),
                inputType: inferAttrInputType(col),
                isTimestamp: isTimestampColumn(col)
            });
        }
    }

    return attrs;
}

function makeRow(attrs) {
    const first = attrs[0];
    const defaultOp = getOperatorsForType(first?.inputType)[0].value;
    return {
        id: `${Date.now()}_${Math.random().toString(36).slice(2, 7)}`,
        field: first?.field || '',
        op: defaultOp,
        value: ''
    };
}

export default function DashboardSearch({ mnemonic }) {
    const { t } = useI18n();
    const [expanded, setExpanded] = useState(false);
    const [entities, setEntities] = useState([]);
    const [schemaReady, setSchemaReady] = useState(false);
    const [selectedKey, setSelectedKey] = useState('');
    const [combinator, setCombinator] = useState('and');
    const [conditions, setConditions] = useState([]);
    const [loading, setLoading] = useState(false);
    const [error, setError] = useState('');
    const [noResults, setNoResults] = useState(false);

    useEffect(() => {
        if (!mnemonic) return;
        let cancelled = false;
        loadTenantSchema(mnemonic).then((schema) => {
            if (cancelled || !schema) return;
            const allTablesBySimple = new Map();
            const searchableByKey = new Map();

            Object.entries(schema).forEach(([k, tbl]) => {
                if (k.startsWith('_') || !tbl || typeof tbl !== 'object' || !tbl.typeName) return;
                const simple = simpleEntityName(tbl.typeName);
                const simpleKey = simple.toLowerCase();
                if (!allTablesBySimple.has(simpleKey)) {
                    allTablesBySimple.set(simpleKey, tbl);
                }
                const mod = String(tbl.module || '').toLowerCase();
                if (!mod || !Array.isArray(tbl.searchParams) || tbl.searchParams.length === 0) return;
                const dedupKey = `${mod}:${simpleKey}`;
                if (!searchableByKey.has(dedupKey)) {
                    searchableByKey.set(dedupKey, { key: dedupKey, module: mod, simple, table: tbl });
                }
            });

            const list = Array.from(searchableByKey.values())
                .map((entry) => ({
                    ...entry,
                    label: `${formatFieldLabel(entry.simple)} (${entry.module})`,
                    attrs: buildSearchAttributes(entry.table, allTablesBySimple)
                }))
                .filter((e) => e.attrs.length > 0)
                .sort((a, b) => {
                    if (a.module === 'core' && b.module !== 'core') return 1;
                    if (b.module === 'core' && a.module !== 'core') return -1;
                    return a.simple.localeCompare(b.simple);
                });

            setEntities(list);
            setSchemaReady(true);
            if (list.length > 0) {
                setSelectedKey((prev) => prev || list[0].key);
            }
        });
        return () => { cancelled = true; };
    }, [mnemonic]);

    const activeEntity = useMemo(
        () => entities.find((e) => e.key === selectedKey) || null,
        [entities, selectedKey]
    );

    useEffect(() => {
        if (activeEntity) {
            setConditions([makeRow(activeEntity.attrs)]);
            setError('');
            setNoResults(false);
        }
    }, [activeEntity]);

    const updateCondition = (rowId, patch) => {
        setConditions((prev) => prev.map((row) => {
            if (row.id !== rowId) return row;
            const next = { ...row, ...patch };
            if (patch.field && activeEntity) {
                const prevAttr = activeEntity.attrs.find((a) => a.field === row.field);
                const nextAttr = activeEntity.attrs.find((a) => a.field === patch.field);
                if (nextAttr) {
                    const allowed = getOperatorsForType(nextAttr.inputType);
                    if (!allowed.some((o) => o.value === next.op)) {
                        next.op = allowed[0].value;
                    }
                    if (prevAttr && prevAttr.inputType !== nextAttr.inputType) {
                        next.value = '';
                    }
                }
            }
            return next;
        }));
    };

    const addCondition = () => {
        if (!activeEntity || conditions.length >= MAX_CONDITIONS) return;
        const used = new Set(conditions.map((c) => c.field));
        const nextAttr = activeEntity.attrs.find((a) => !used.has(a.field)) || activeEntity.attrs[0];
        setConditions((prev) => [
            ...prev,
            {
                id: `${Date.now()}_${Math.random().toString(36).slice(2, 7)}`,
                field: nextAttr.field,
                op: getOperatorsForType(nextAttr.inputType)[0].value,
                value: ''
            }
        ]);
    };

    const removeCondition = (rowId) => {
        setConditions((prev) => (prev.length > 1 ? prev.filter((r) => r.id !== rowId) : prev));
    };

    const handleClear = () => {
        if (activeEntity) setConditions([makeRow(activeEntity.attrs)]);
        setError('');
        setNoResults(false);
    };

    const handleSearch = async (e) => {
        e.preventDefault();
        if (!activeEntity || !mnemonic) return;
        setLoading(true);
        setError('');
        setNoResults(false);

        try {
            const attrMap = new Map(activeEntity.attrs.map((a) => [a.field, a]));
            const predicates = [];
            const joins = {};

            for (const cond of conditions) {
                const rawVal = String(cond.value ?? '').trim();
                if (!cond.field || rawVal === '') continue;
                const attr = attrMap.get(cond.field);

                if (attr?.joinAlias) {
                    if (!joins[attr.joinAlias]) {
                        const joinSpec = {
                            type: attr.joinType,
                            projection: ['Id', attr.joinField]
                        };
                        if (combinator === 'or') {
                            joinSpec.join_type = 'LEFT';
                        }
                        joins[attr.joinAlias] = joinSpec;
                    } else if (!joins[attr.joinAlias].projection.includes(attr.joinField)) {
                        joins[attr.joinAlias].projection.push(attr.joinField);
                    }
                }

                // For timestamp/datetime columns queried with a date-only picker value (YYYY-MM-DD),
                // expand using a half-open UTC calendar day interval [dayStart, nextDayStart) so
                // sub-second timestamps in the final second are never dropped or misclassified.
                if (attr?.isTimestamp && /^\d{4}-\d{2}-\d{2}$/.test(rawVal)) {
                    const dayStart = `${rawVal}T00:00:00Z`;
                    const nextDayStart = `${nextUtcDateISO(rawVal)}T00:00:00Z`;
                    if (cond.op === 'eq') {
                        predicates.push({
                            and: [
                                { field: cond.field, op: 'gte', value: dayStart },
                                { field: cond.field, op: 'lt', value: nextDayStart }
                            ]
                        });
                        continue;
                    }
                    if (cond.op === 'ne') {
                        predicates.push({
                            or: [
                                { field: cond.field, op: 'lt', value: dayStart },
                                { field: cond.field, op: 'gte', value: nextDayStart }
                            ]
                        });
                        continue;
                    }
                    if (cond.op === 'gt') {
                        predicates.push({ field: cond.field, op: 'gte', value: nextDayStart });
                        continue;
                    }
                    if (cond.op === 'gte') {
                        predicates.push({ field: cond.field, op: 'gte', value: dayStart });
                        continue;
                    }
                    if (cond.op === 'lt') {
                        predicates.push({ field: cond.field, op: 'lt', value: dayStart });
                        continue;
                    }
                    if (cond.op === 'lte') {
                        predicates.push({ field: cond.field, op: 'lt', value: nextDayStart });
                        continue;
                    }
                }

                let op = cond.op;
                let val = rawVal;
                if (cond.op === 'ilike') {
                    val = /[%_]/.test(rawVal) ? rawVal : `%${rawVal}%`;
                } else if (cond.op === 'starts_with') {
                    op = 'ilike';
                    val = `${rawVal}%`;
                } else if (cond.op === 'ends_with') {
                    op = 'ilike';
                    val = `%${rawVal}`;
                } else if (attr?.inputType === 'number') {
                    const num = Number(rawVal);
                    if (!Number.isNaN(num)) val = num;
                } else if (attr?.inputType === 'bool') {
                    val = rawVal.toLowerCase() === 'true';
                }

                predicates.push({ field: cond.field, op, value: val });
            }

            const root = { type: activeEntity.simple };
            if (Object.keys(joins).length > 0) {
                root.joins = joins;
            }
            if (predicates.length > 0) {
                root.where = { [combinator]: predicates };
            }

            const limit = getTenantLimitPerFetch() || 200;
            const searchSpec = { root, limit, page_size: limit };

            const resp = await apiService(activeEntity.module, 'library', {
                method: 'POST',
                mnemonic,
                body: searchSpec
            });
            if (!resp.ok) {
                let msg = t('search.failedStatus', { status: resp.status });
                try {
                    const ej = await resp.json();
                    if (ej?.error) msg = ej.error;
                } catch (_) {}
                setError(msg);
                return;
            }
            const data = await resp.json();
            const rows = Array.isArray(data) ? data : (data?.records || data?.Records || []);
            if (rows.length === 0) {
                setNoResults(true);
                return;
            }
            const pagedData = Array.isArray(data) ? null : data;
            const total = pagedData?.total_records !== undefined ? pagedData.total_records : rows.length;
            const entityTitle = formatFieldLabel(activeEntity.simple);
            emitOpenEntityTab({
                id: `search_${activeEntity.module}_${activeEntity.simple}_${Date.now()}`,
                isProjection: true,
                title: total > rows.length
                    ? `${entityTitle} (${rows.length}/${total})`
                    : `${entityTitle} (${rows.length})`,
                rows,
                pagedData,
                searchSpec,
                module: activeEntity.module,
                rootEntity: activeEntity.simple
            });
        } catch (err) {
            setError(err.message || t('search.requestFailed'));
        } finally {
            setLoading(false);
        }
    };

    if (!schemaReady || entities.length === 0) return null;

    return (
        <section
            style={{
                marginTop: '1.75rem',
                background: 'var(--bg-secondary)',
                border: '1px solid var(--border-color)',
                borderRadius: '10px',
                overflow: 'hidden'
            }}
        >
            <button
                type="button"
                onClick={() => setExpanded((v) => !v)}
                aria-expanded={expanded}
                style={{
                    width: '100%',
                    display: 'flex',
                    alignItems: 'center',
                    justifyContent: 'space-between',
                    padding: '0.85rem 1.1rem',
                    background: 'transparent',
                    border: 'none',
                    cursor: 'pointer',
                    color: 'var(--text-primary)',
                    textAlign: 'left'
                }}
            >
                <span style={{ display: 'inline-flex', alignItems: 'center', gap: '8px', fontWeight: 700, fontSize: '0.98rem' }}>
                    <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round" strokeLinejoin="round">
                        <circle cx="11" cy="11" r="8" />
                        <line x1="21" y1="21" x2="16.65" y2="16.65" />
                    </svg>
                    <span>{t('search.title')}</span>
                    <span style={{ fontSize: '0.78rem', fontWeight: 500, color: 'var(--text-secondary)' }}>
                        {t('search.entitiesCount', { count: entities.length })}
                    </span>
                </span>
                <svg
                    width="16"
                    height="16"
                    viewBox="0 0 24 24"
                    fill="none"
                    stroke="currentColor"
                    strokeWidth="2.2"
                    strokeLinecap="round"
                    strokeLinejoin="round"
                    style={{
                        transform: expanded ? 'rotate(180deg)' : 'rotate(0deg)',
                        transition: 'transform 0.15s ease',
                        color: 'var(--text-secondary)'
                    }}
                >
                    <polyline points="6 9 12 15 18 9" />
                </svg>
            </button>

            {expanded && (
                <div style={{ padding: '0 1.1rem 1.1rem', borderTop: '1px solid var(--border-color)' }}>
                    <form onSubmit={handleSearch} style={{ paddingTop: '0.9rem' }}>
                        <div style={{ display: 'flex', flexWrap: 'wrap', gap: '0.65rem', alignItems: 'center', marginBottom: '0.75rem' }}>
                            <label style={{ fontSize: '0.82rem', fontWeight: 600, color: 'var(--text-secondary)' }}>
                                {t('search.entityLabel')}
                            </label>
                            <select
                                className="form-control"
                                style={{ width: 'auto', minWidth: '210px', padding: '0.42rem 0.65rem', fontSize: '0.85rem' }}
                                value={selectedKey}
                                onChange={(e) => setSelectedKey(e.target.value)}
                            >
                                {entities.map((ent) => (
                                    <option key={ent.key} value={ent.key}>{ent.label}</option>
                                ))}
                            </select>

                            <label style={{ fontSize: '0.82rem', fontWeight: 600, color: 'var(--text-secondary)', marginLeft: '0.35rem' }}>
                                {t('search.matchLabel')}
                            </label>
                            <select
                                className="form-control"
                                style={{ width: 'auto', padding: '0.42rem 0.65rem', fontSize: '0.85rem' }}
                                value={combinator}
                                onChange={(e) => setCombinator(e.target.value)}
                            >
                                <option value="and">{t('search.matchAll')}</option>
                                <option value="or">{t('search.matchAny')}</option>
                            </select>

                            <button
                                type="button"
                                onClick={addCondition}
                                disabled={conditions.length >= MAX_CONDITIONS}
                                style={{
                                    padding: '0.42rem 0.7rem',
                                    fontSize: '0.8rem',
                                    fontWeight: 600,
                                    borderRadius: '6px',
                                    border: '1px solid var(--border-color)',
                                    background: 'var(--bg-primary)',
                                    color: 'var(--text-primary)',
                                    cursor: conditions.length >= MAX_CONDITIONS ? 'not-allowed' : 'pointer',
                                    opacity: conditions.length >= MAX_CONDITIONS ? 0.5 : 1
                                }}
                            >
                                {t('search.addCondition')}
                            </button>
                        </div>

                        <div style={{ display: 'flex', flexDirection: 'column', gap: '0.5rem', marginBottom: '0.85rem' }}>
                            {conditions.map((cond) => {
                                const attr = activeEntity?.attrs.find((a) => a.field === cond.field);
                                const ops = getOperatorsForType(attr?.inputType);
                                return (
                                    <div key={cond.id} style={{ display: 'flex', flexWrap: 'wrap', gap: '0.5rem', alignItems: 'center' }}>
                                        <select
                                            className="form-control"
                                            style={{ width: 'auto', minWidth: '185px', padding: '0.4rem 0.6rem', fontSize: '0.84rem' }}
                                            value={cond.field}
                                            onChange={(e) => updateCondition(cond.id, { field: e.target.value })}
                                        >
                                            {(activeEntity?.attrs || []).map((a) => (
                                                <option key={a.field} value={a.field}>{a.label}</option>
                                            ))}
                                        </select>

                                        <select
                                            className="form-control"
                                            style={{ width: 'auto', minWidth: '105px', padding: '0.4rem 0.6rem', fontSize: '0.84rem' }}
                                            value={cond.op}
                                            onChange={(e) => updateCondition(cond.id, { op: e.target.value })}
                                        >
                                            {ops.map((o) => (
                                                <option key={o.value} value={o.value}>{o.labelKey ? t(o.labelKey) : o.label}</option>
                                            ))}
                                        </select>

                                        {attr?.inputType === 'bool' ? (
                                            <select
                                                className="form-control"
                                                style={{ flex: '1 1 200px', maxWidth: '300px', padding: '0.4rem 0.6rem', fontSize: '0.84rem' }}
                                                value={cond.value}
                                                onChange={(e) => updateCondition(cond.id, { value: e.target.value })}
                                            >
                                                <option value="">{t('search.boolAny')}</option>
                                                <option value="true">{t('search.boolTrue')}</option>
                                                <option value="false">{t('search.boolFalse')}</option>
                                            </select>
                                        ) : (
                                            <input
                                                type={attr?.inputType === 'date' ? 'date' : (attr?.inputType === 'number' ? 'number' : 'text')}
                                                className="form-control"
                                                style={{ flex: '1 1 200px', maxWidth: '300px', padding: '0.4rem 0.6rem', fontSize: '0.84rem' }}
                                                placeholder={attr?.inputType === 'date' ? '' : t('search.enterValuePlaceholder', { label: attr?.label || t('search.valueFallback') })}
                                                value={cond.value}
                                                onChange={(e) => updateCondition(cond.id, { value: e.target.value })}
                                            />
                                        )}

                                        {conditions.length > 1 && (
                                            <button
                                                type="button"
                                                onClick={() => removeCondition(cond.id)}
                                                title={t('search.removeCondition')}
                                                style={{
                                                    padding: '0.35rem 0.6rem',
                                                    borderRadius: '6px',
                                                    border: '1px solid var(--border-color)',
                                                    background: 'transparent',
                                                    color: 'var(--text-secondary)',
                                                    cursor: 'pointer',
                                                    fontWeight: 700
                                                }}
                                            >
                                                ×
                                            </button>
                                        )}
                                    </div>
                                );
                            })}
                        </div>

                        <div style={{ display: 'flex', gap: '0.5rem', alignItems: 'center' }}>
                            <button
                                type="submit"
                                className="btn btn-primary"
                                disabled={loading}
                                style={{ width: 'auto', padding: '0.45rem 1rem', fontSize: '0.84rem' }}
                            >
                                {loading ? t('search.searching') : t('search.searchBtn')}
                            </button>
                            <button
                                type="button"
                                onClick={handleClear}
                                disabled={loading}
                                style={{
                                    padding: '0.45rem 0.85rem',
                                    fontSize: '0.84rem',
                                    borderRadius: '6px',
                                    border: '1px solid var(--border-color)',
                                    background: 'var(--bg-primary)',
                                    color: 'var(--text-primary)',
                                    cursor: 'pointer'
                                }}
                            >
                                {t('search.clearBtn')}
                            </button>
                        </div>
                    </form>

                    {error && (
                        <div className="alert-banner alert-danger" style={{ marginTop: '0.75rem' }}>
                            {error}
                        </div>
                    )}

                    {noResults && (
                        <div
                            style={{
                                marginTop: '0.75rem',
                                padding: '0.6rem 0.85rem',
                                borderRadius: '6px',
                                border: '1px solid var(--border-color)',
                                background: 'var(--bg-primary)',
                                color: 'var(--text-secondary)',
                                fontSize: '0.84rem'
                            }}
                        >
                            {t('search.noResults')}
                        </div>
                    )}
                </div>
            )}
        </section>
    );
}
