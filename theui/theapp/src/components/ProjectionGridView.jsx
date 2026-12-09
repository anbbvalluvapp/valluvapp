import React, { useState, useMemo, useEffect } from 'react';
import {
    formatFieldLabel,
    getCachedTableSchema,
    isGridExcludedField,
    prioritizeGridColumns,
    getNestedOrFlatValue,
    isRecordDeactivated,
    getRecordDeactivatedOn
} from '../services/entityMetadata.js';
import { emitOpenEntityTab } from '../services/workspaceEvents.js';
import { useI18n } from '../services/i18n.jsx';
import {
    getTenantLimitPerFetch,
    getTenantDefaultPageSize,
    getTenantMnemonic
} from '../services/tenant.js';

/**
 * Grid display for /library cross-table search projections.
 * - Displays 8-10 columns with column selection toggle when column count exceeds limit.
 * - Provides a "..." action per row to inspect all fields in full detail.
 * - Turns any id or _id into a clickable link that deterministically loads that entity via CRUD.
 * - Provides sliding-window telemetry and pagination controls (first/prev/page/next/last).
 * - Supports multi-table alias column sorting with sort indicator.
 */
export default function ProjectionGridView({
    rows = [],
    pagedData = null,
    module = '',
    mnemonic = '',
    rootEntity = '',
    searchSpec = null,
    criteria = null,
    onPageChange = null,
    onBatchUpdate = null,
    currentSort = ''
}) {
    const { formatDate, resolveGridLabel, formatGridValue } = useI18n();
    const [selectedRow, setSelectedRow] = useState(null);
    const [columnSelectorOpen, setColumnSelectorOpen] = useState(false);
    const [loadingEntity, setLoadingEntity] = useState(null);

    // 1. Resolve raw rows array from either rows, rows.records, or pagedData.records
    const dataRows = useMemo(() => {
        if (Array.isArray(rows)) return rows;
        if (rows && Array.isArray(rows.records)) return rows.records;
        if (pagedData && Array.isArray(pagedData.records)) return pagedData.records;
        return [];
    }, [rows, pagedData]);

    const columnMetaMap = useMemo(() => {
        const map = new Map();
        const metaCols = pagedData?.columns || pagedData?.Columns || (!Array.isArray(rows) ? (rows?.columns || rows?.Columns) : null) || [];
        if (Array.isArray(metaCols)) {
            metaCols.forEach(c => {
                if (c && typeof c === 'object' && c.field) {
                    map.set(c.field, c);
                }
            });
        }
        return map;
    }, [pagedData, rows]);

    const getColumnLabel = (col) => {
        const meta = columnMetaMap.get(col);
        if (meta?.i18n_key) {
            return resolveGridLabel(meta.i18n_key, col);
        }
        const rootSchema = rootEntity ? (getCachedTableSchema(rootEntity) || getCachedTableSchema(`${rootEntity}s`)) : null;
        if (col.includes('.')) {
            const [rel, fld] = col.split('.');
            return `${resolveGridLabel(rel, rel)}: ${resolveGridLabel(fld, fld)}`;
        }
        if (rootSchema?.typeName && rootSchema.typeName.includes('.') && !col.includes('_')) {
            const [pkg, typ] = rootSchema.typeName.split('.');
            const schemaName = pkg.replace(/model$/i, '');
            return resolveGridLabel(`${schemaName}.${typ}.${col}`, col);
        }
        return resolveGridLabel(col, col);
    };

    // 2. Resolve pagination telemetry (from pagedData or rows object, or client-side fallback)
    const serverPagination = useMemo(() => {
        const source = (pagedData && pagedData.total_records !== undefined) ? pagedData
            : (rows && !Array.isArray(rows) && rows.total_records !== undefined) ? rows
            : null;

        if (source) {
            return {
                page: source.page || 1,
                pageSize: source.page_size || dataRows.length,
                totalRecords: source.total_records,
                totalPages: source.total_pages || 1,
                startRecord: source.start_record !== undefined ? source.start_record : (dataRows.length > 0 ? 1 : 0),
                endRecord: source.end_record !== undefined ? source.end_record : dataRows.length,
                hasNext: !!source.has_next,
                hasPrev: !!source.has_prev,
                sort: source.sort || currentSort || ''
            };
        }
        return null;
    }, [pagedData, rows, dataRows.length, currentSort]);

    const defaultPageSize = getTenantDefaultPageSize() || 20;
    const limitPerFetch = getTenantLimitPerFetch() || 200;

    const [clientPage, setClientPage] = useState(1);
    const [clientPageSize, setClientPageSize] = useState(defaultPageSize);
    const [sortState, setSortState] = useState(currentSort || '');
    const [isBatchFetching, setIsBatchFetching] = useState(false);
    const [serverOffset, setServerOffset] = useState(() => {
        if (pagedData?.starting_row !== undefined) return pagedData.starting_row;
        if (pagedData?.offset !== undefined) return pagedData.offset;
        if (pagedData && pagedData.page && pagedData.page_size) {
            return (pagedData.page - 1) * pagedData.page_size;
        }
        return 0;
    });

    useEffect(() => {
        if (pagedData?.starting_row !== undefined) {
            setServerOffset(pagedData.starting_row);
        } else if (pagedData?.offset !== undefined) {
            setServerOffset(pagedData.offset);
        } else if (pagedData && pagedData.page && pagedData.page_size) {
            setServerOffset((pagedData.page - 1) * pagedData.page_size);
        }
    }, [pagedData]);

    const totalInDB = useMemo(() => {
        if (pagedData && pagedData.total_records !== undefined) return pagedData.total_records;
        if (rows && !Array.isArray(rows) && rows.total_records !== undefined) return rows.total_records;
        return dataRows.length;
    }, [pagedData, rows, dataRows.length]);

    const startBatch = totalInDB > 0 ? serverOffset + 1 : 0;
    const endBatch = Math.min(serverOffset + dataRows.length, totalInDB);
    const hasServerPrev = serverOffset > 0;
    const hasServerNext = (serverOffset + dataRows.length) < totalInDB;

    const pageSizeOptions = useMemo(() => {
        return Array.from(new Set([10, 20, 50, 100, defaultPageSize, limitPerFetch])).sort((a, b) => a - b);
    }, [defaultPageSize, limitPerFetch]);

    const handleFetchBatch = async (direction) => {
        if (isBatchFetching) return;
        const targetMnemonic = mnemonic || getTenantMnemonic();
        if (!targetMnemonic || !module) return;

        let nextOffset = 0;
        if (direction === 'next') {
            nextOffset = serverOffset + limitPerFetch;
            if (nextOffset >= totalInDB) return;
        } else if (direction === 'prev') {
            nextOffset = Math.max(0, serverOffset - limitPerFetch);
        } else if (typeof direction === 'number') {
            nextOffset = direction;
        }

        setIsBatchFetching(true);
        try {
            const payload = {
                ...(searchSpec || {}),
                starting_row: nextOffset,
                limit: limitPerFetch,
                page_size: limitPerFetch
            };
            delete payload.page;
            if (criteria && !payload.criteria) {
                payload.criteria = criteria;
            }
            if (sortState) {
                payload.sort = sortState;
            }
            if (!payload.root && rootEntity) {
                payload.root = { type: rootEntity };
            }

            const resp = await fetch(`/api/${targetMnemonic}/s/${module}/library`, {
                method: 'POST',
                headers: {
                    'Content-Type': 'application/json',
                    'Accept': 'application/json',
                    'Cache-Control': 'no-cache'
                },
                credentials: 'include',
                body: JSON.stringify(payload)
            });

            if (resp.ok) {
                const resData = await resp.json();
                const newRecords = resData.records || resData.Records || (Array.isArray(resData) ? resData : (Array.isArray(resData?.Payload) ? resData.Payload : []));
                setServerOffset(nextOffset);
                setClientPage(1);
                if (onBatchUpdate) {
                    onBatchUpdate(newRecords, resData);
                }
            } else {
                console.error('Failed to fetch batch from server:', resp.statusText);
            }
        } catch (err) {
            console.error('Error fetching batch:', err);
        } finally {
            setIsBatchFetching(false);
        }
    };

    const isServerPaging = Boolean(onPageChange && serverPagination);

    const activePagination = useMemo(() => {
        if (isServerPaging) return serverPagination;
        const total = dataRows.length;
        const totalPages = Math.max(1, Math.ceil(total / clientPageSize));
        const safePage = Math.min(Math.max(1, clientPage), totalPages);
        const start = total > 0 ? (safePage - 1) * clientPageSize + 1 : 0;
        const end = Math.min(start + clientPageSize - 1, total);
        return {
            page: safePage,
            pageSize: clientPageSize,
            totalRecords: total,
            totalPages: totalPages,
            startRecord: start,
            endRecord: end,
            hasNext: safePage < totalPages,
            hasPrev: safePage > 1,
            sort: sortState
        };
    }, [isServerPaging, serverPagination, dataRows.length, clientPage, clientPageSize, sortState]);

    // 3. Resolve visible rows for current page display (server-paginated list vs client-side slice/sort)
    const visibleRows = useMemo(() => {
        if (!Array.isArray(dataRows)) return [];
        let list = dataRows;
        if (!isServerPaging && sortState) {
            const desc = sortState.startsWith('-');
            const field = desc ? sortState.slice(1) : sortState;
            list = [...dataRows].sort((a, b) => {
                const valA = a ? a[field] : undefined;
                const valB = b ? b[field] : undefined;
                if (valA === valB) return 0;
                if (valA === null || valA === undefined) return 1;
                if (valB === null || valB === undefined) return -1;
                if (typeof valA === 'number' && typeof valB === 'number') {
                    return desc ? valB - valA : valA - valB;
                }
                return desc
                    ? String(valB).localeCompare(String(valA))
                    : String(valA).localeCompare(String(valB));
            });
        }
        if (isServerPaging) return list;
        const start = (activePagination.page - 1) * activePagination.pageSize;
        return list.slice(start, start + activePagination.pageSize);
    }, [isServerPaging, dataRows, sortState, activePagination.page, activePagination.pageSize]);

    const handleSortClick = (col) => {
        let newSort = col;
        if (activePagination.sort === col) {
            newSort = `-${col}`;
        } else if (activePagination.sort === `-${col}`) {
            newSort = '';
        }
        setSortState(newSort);
        if (onPageChange) {
            onPageChange({
                page: 1,
                pageSize: activePagination.pageSize,
                sort: newSort
            });
        } else {
            setClientPage(1);
        }
    };

    const handlePageChange = (newPage, newSize = activePagination.pageSize) => {
        if (onPageChange) {
            onPageChange({
                page: newPage,
                pageSize: newSize,
                sort: activePagination.sort
            });
        } else {
            setClientPage(newPage);
            setClientPageSize(newSize);
        }
    };

    // Extract all unique column keys across all projection rows (excluding system audit, tenant, deletable, and object fields)
    const allColumns = useMemo(() => {
        if (!Array.isArray(dataRows) || dataRows.length === 0) return [];
        const set = new Set();
        const rootSchema = rootEntity ? (getCachedTableSchema(rootEntity) || getCachedTableSchema(`${rootEntity}s`)) : null;

        for (const r of dataRows) {
            if (r && typeof r === 'object') {
                Object.keys(r).forEach(k => {
                    if (k.startsWith('_')) return;
                    const val = r[k];
                    // Skip nested objects and arrays from grid columns (grids only show scalars and projected relations)
                    if (Array.isArray(val) || (typeof val === 'object' && val !== null && !(val instanceof Date))) {
                        return;
                    }
                    if (!isGridExcludedField(k)) {
                        set.add(k);
                    }
                });
            }
        }

        // Add read-only virtual fields defined on root entity schema
        const virtualFields = rootSchema?.virtualFields || rootSchema?.VirtualFields || [];
        virtualFields.forEach(vf => {
            set.add(`${vf.relationName}.${vf.sourceField}`);
        });

        return prioritizeGridColumns(Array.from(set), rootSchema);
    }, [dataRows, rootEntity]);

    // Initial visible columns: cap at first 9 columns if total > 9
    const [visibleColumns, setVisibleColumns] = useState(() => {
        if (allColumns.length <= 9) return new Set(allColumns);
        return new Set(allColumns.slice(0, 9));
    });

    useEffect(() => {
        if (allColumns.length > 0 && visibleColumns.size === 0) {
            setVisibleColumns(new Set(allColumns.slice(0, 9)));
        }
    }, [allColumns]);

    const isIdColumn = (col) => {
        if (!col) return false;
        const lower = col.toLowerCase();
        return (
            lower === 'id' ||
            lower.endsWith('.id') ||
            lower.endsWith('_id') ||
            (lower.endsWith('id') && !lower.endsWith('valid'))
        );
    };

    const deriveEntityFromColumn = (col, row) => {
        if (!col) return 'record';
        const lower = col.toLowerCase();
        // 1. Explicit table dot format: 'Subscriber.Id' or 'subscriber.id'
        if (col.includes('.')) {
            const tablePart = col.split('.')[0].toLowerCase();
            return tablePart.replace(/s$/, '');
        }
        // 2. Entity prefix format: 'Subscriber_Id', 'Policy_Id', 'Policy_PlanName'
        if (col.includes('_')) {
            const prefix = col.split('_')[0].toLowerCase();
            if (prefix !== 'root') {
                return prefix.replace(/s$/, '');
            }
        }
        // 3. Plain 'Id' or 'id' column -> belongs to root entity!
        if (lower === 'id') {
            if (rootEntity) return rootEntity.toLowerCase().replace(/s$/, '');
            if (row && (row.TypeName || row.type_name)) {
                const parts = (row.TypeName || row.type_name).split('.');
                return parts[parts.length - 1].toLowerCase();
            }
        }
        // 4. Fallback: rootEntity, row type, or record
        if (rootEntity) return rootEntity.toLowerCase().replace(/s$/, '');
        if (row && (row.TypeName || row.type_name)) {
            const parts = (row.TypeName || row.type_name).split('.');
            return parts[parts.length - 1].toLowerCase();
        }
        return 'record';
    };

    const handleLoadEntity = async (col, val, row) => {
        if (!val || !mnemonic) return;
        const entityName = deriveEntityFromColumn(col, row);
        const entityKey = `${entityName}_${val}`;
        setLoadingEntity(entityKey);

        try {
            // Determine module from cached schema or prop module
            const schema = getCachedTableSchema(entityName) || getCachedTableSchema(`${entityName}s`);
            const targetModule = schema?.module || module;
            if (!targetModule) {
                throw new Error(`Cannot open entity "${entityName}": missing module context in schema and props.`);
            }

            const resp = await fetch(`/api/${mnemonic}/s/${targetModule}/${entityName}/${encodeURIComponent(val)}`, {
                headers: { 'Accept': 'application/json', 'Cache-Control': 'no-cache' },
                credentials: 'include'
            });

            if (resp.ok) {
                const entityData = await resp.json();
                emitOpenEntityTab({
                    id: entityKey,
                    entity: entityName,
                    module: targetModule,
                    title: `${entityName.toUpperCase()} #${val}`,
                    data: entityData
                });
            } else {
                console.warn(`Failed to fetch ${entityName} #${val} via CRUD: HTTP ${resp.status}`);
            }
        } catch (err) {
            console.error(`Error loading entity ${entityName} #${val}:`, err);
        } finally {
            setLoadingEntity(null);
        }
    };

    const toggleColumn = (col) => {
        setVisibleColumns(prev => {
            const next = new Set(prev);
            if (next.has(col)) {
                if (next.size > 1) next.delete(col);
            } else {
                next.add(col);
            }
            return next;
        });
    };

    const getRowAuditHover = (row) => {
        if (!row || typeof row !== 'object') return '';
        const parts = [];
        if (row.TypeName) parts.push(`Type: ${row.TypeName.split('.').pop()}`);
        if (row.Version !== undefined) parts.push(`v${row.Version}`);
        if (row.CreatedAt) parts.push(`Created: ${formatDate(row.CreatedAt)}`);
        if (row.CreatedBy) parts.push(`By: ${row.CreatedBy}`);
        if (row.LastUpdatedAt) parts.push(`Updated: ${formatDate(row.LastUpdatedAt)}`);
        return parts.join('  •  ');
    };

    const formatCellValue = (col, rawVal, row) => {
        let val = getNestedOrFlatValue(row, col);
        if (val === undefined || val === null) {
            val = rawVal;
        }
        if (val === null || val === undefined || val === '') {
            return <span style={{ color: 'var(--text-muted, #94a3b8)' }}>—</span>;
        }

        // Clickable ID link for primary or foreign keys
        if (isIdColumn(col)) {
            const entityName = deriveEntityFromColumn(col, row);
            const isLoading = loadingEntity === `${entityName}_${val}`;
            const isDeact = isRecordDeactivated(row);
            const deactOn = getRecordDeactivatedOn(row);

            return (
                <span style={{ display: 'inline-flex', alignItems: 'center', gap: '6px' }}>
                    <a
                        href={`#${entityName}/${val}`}
                        onClick={(e) => {
                            e.preventDefault();
                            if (!isLoading) handleLoadEntity(col, val, row);
                        }}
                        style={{
                            color: 'var(--accent)',
                            textDecoration: 'none',
                            fontWeight: 600,
                            fontFamily: 'monospace',
                            cursor: isLoading ? 'wait' : 'pointer'
                        }}
                        onMouseEnter={(e) => e.currentTarget.style.textDecoration = 'underline'}
                        onMouseLeave={(e) => e.currentTarget.style.textDecoration = 'none'}
                        title={`Load ${entityName.toUpperCase()} #${val} via CRUD`}
                    >
                        {val} {isLoading ? '⏳' : ''}
                    </a>
                    {isDeact && (
                        <span
                            title={deactOn ? `Deactivated on: ${formatDate ? formatDate(deactOn) : deactOn}` : 'Inactive'}
                            style={{
                                display: 'inline-flex',
                                alignItems: 'center',
                                padding: '1px 5px',
                                borderRadius: '4px',
                                fontSize: '10px',
                                fontWeight: 700,
                                background: 'var(--danger-bg, #fee2e2)',
                                color: 'var(--danger, #dc2626)',
                                cursor: 'help'
                            }}
                        >
                            ✕ Inactive
                        </span>
                    )}
                </span>
            );
        }

        const colMeta = columnMetaMap.get(col);

        if (typeof val === 'boolean' || colMeta?.go_type === 'bool') {
            const boolVal = typeof val === 'boolean' ? val : String(val).toLowerCase() === 'true';
            return (
                <span style={{
                    padding: '2px 6px',
                    borderRadius: '4px',
                    fontSize: '11px',
                    fontWeight: 600,
                    background: boolVal ? 'var(--success-bg, #dcfce7)' : 'var(--danger-bg, #fee2e2)',
                    color: boolVal ? 'var(--success-text, #15803d)' : 'var(--danger-text, #b91c1c)'
                }}>
                    {formatGridValue(boolVal, 'bool')}
                </span>
            );
        }

        if (colMeta?.go_type) {
            const formatted = formatGridValue(val, colMeta.go_type);
            const isNum = ['int64', 'int32', 'int', 'uint64', 'uint32', 'uint', 'float64', 'float32', 'decimal'].includes(colMeta.go_type.toLowerCase());
            return isNum ? <span style={{ fontFamily: 'monospace' }}>{formatted}</span> : formatted;
        }

        if (typeof val === 'number') {
            return <span style={{ fontFamily: 'monospace' }}>{formatGridValue(val, 'float64')}</span>;
        }

        if (typeof val === 'string' && /^\d{4}-\d{2}-\d{2}(T|\b)/.test(val)) {
            return formatGridValue(val, 'date');
        }

        if (typeof val === 'object') {
            return null;
        }

        return String(val);
    };

    if (!Array.isArray(dataRows) || dataRows.length === 0) {
        return (
            <div style={{ padding: '2rem', textAlign: 'center', color: 'var(--text-muted, #64748b)' }}>
                No projection records returned by query.
            </div>
        );
    }

    const displayedColumns = allColumns.filter(c => visibleColumns.has(c));

    return (
        <div className="projection-grid-wrapper">
            {/* Header Strip: Controls, Telemetry, and Column Selector */}
            <div className="grid-header-strip">
                <div style={{ display: 'flex', alignItems: 'center', gap: '12px', flexWrap: 'wrap' }}>
                    <div style={{ fontSize: 'var(--font-size-md, 0.8125rem)', fontWeight: 600, color: 'var(--text-primary, #0f172a)', display: 'inline-flex', alignItems: 'center', gap: '6px' }}>
                        <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" style={{ color: 'var(--accent)' }}>
                            <rect x="3" y="3" width="18" height="18" rx="2" />
                            <path d="M3 9h18M3 15h18M9 3v18" />
                        </svg>
                        <span>Multi-Table Projection ({displayedColumns.length}/{allColumns.length} cols)</span>
                    </div>

                    {/* Server Batch Telemetry & Ingestion Controls: <prev 200/batchsize>|1-200 of 229|<next 200/batchsize> */}
                    {(totalInDB > limitPerFetch || serverOffset > 0 || (searchSpec && module)) && (
                        <div style={{
                            display: 'inline-flex',
                            alignItems: 'center',
                            gap: '6px',
                            padding: '3px 8px',
                            background: 'var(--bg-secondary, #f1f5f9)',
                            border: '1px solid var(--border-color, #cbd5e1)',
                            borderRadius: '5px',
                            fontSize: 'var(--font-size-xs, 0.6875rem)'
                        }}>
                            <button
                                type="button"
                                onClick={() => handleFetchBatch('prev')}
                                disabled={!hasServerPrev || isBatchFetching}
                                className="btn-secondary"
                                style={{ padding: '2px 8px', fontSize: 'var(--font-size-xs, 0.6875rem)', fontWeight: 600 }}
                                title={`Fetch previous ${limitPerFetch} records from server`}
                            >
                                ◀ Prev {limitPerFetch}
                            </button>
                            <span style={{ color: 'var(--border-color, #cbd5e1)', userSelect: 'none' }}>|</span>
                            <span style={{ padding: '0 4px', whiteSpace: 'nowrap', display: 'inline-flex', alignItems: 'center', gap: '4px' }}>
                                <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" style={{ color: 'var(--text-secondary)' }}>
                                    <ellipse cx="12" cy="5" rx="9" ry="3" />
                                    <path d="M21 12c0 1.66-4 3-9 3s-9-1.34-9-3" />
                                    <path d="M3 5v14c0 1.66 4 3 9 3s9-1.34 9-3V5" />
                                </svg>
                                <span><strong>{startBatch}–{endBatch}</strong> of <strong>{totalInDB}</strong> in DB</span>
                            </span>
                            <span style={{ color: 'var(--border-color, #cbd5e1)', userSelect: 'none' }}>|</span>
                            <button
                                type="button"
                                onClick={() => handleFetchBatch('next')}
                                disabled={!hasServerNext || isBatchFetching}
                                className="btn-secondary"
                                style={{ padding: '2px 8px', fontSize: 'var(--font-size-xs, 0.6875rem)', fontWeight: 600 }}
                                title={`Fetch next ${limitPerFetch} records from server`}
                            >
                                {isBatchFetching ? '⏳ Fetching...' : `Fetch Next ${limitPerFetch} ▶`}
                            </button>
                        </div>
                    )}
                </div>

                <div style={{ position: 'relative' }}>
                    <button
                        onClick={() => setColumnSelectorOpen(p => !p)}
                        className="btn-secondary"
                        style={{ padding: '0.25rem 0.6rem', fontSize: 'var(--font-size-xs, 0.6875rem)', fontWeight: 600, display: 'flex', alignItems: 'center', gap: '0.35rem' }}
                    >
                        <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
                            <line x1="4" y1="21" x2="4" y2="14" /><line x1="4" y1="10" x2="4" y2="3" />
                            <line x1="12" y1="21" x2="12" y2="12" /><line x1="12" y1="8" x2="12" y2="3" />
                            <line x1="20" y1="21" x2="20" y2="16" /><line x1="20" y1="12" x2="20" y2="3" />
                            <line x1="1" y1="14" x2="7" y2="14" /><line x1="9" y1="8" x2="15" y2="8" /><line x1="17" y1="16" x2="23" y2="16" />
                        </svg>
                        <span>Select Columns ({displayedColumns.length})</span>
                    </button>

                    {columnSelectorOpen && (
                        <div className="grid-col-picker-menu">
                            <div style={{ fontWeight: 700, fontSize: 'var(--font-size-xs, 0.6875rem)', marginBottom: '0.35rem', color: 'var(--text-secondary)' }}>
                                Visible Grid Columns:
                            </div>
                            {allColumns.map(col => (
                                <label
                                    key={col}
                                    className="grid-col-picker-item"
                                >
                                    <input
                                        type="checkbox"
                                        checked={visibleColumns.has(col)}
                                        onChange={() => toggleColumn(col)}
                                    />
                                    <span style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                                        {getColumnLabel(col)} ({col})
                                    </span>
                                </label>
                            ))}
                        </div>
                    )}
                </div>
            </div>

            {/* Projection Data Grid Table */}
            <div className="grid-table-container">
                <table className="grid-table">
                    <thead style={{ position: 'sticky', top: 0, background: 'var(--bg-secondary, #f8fafc)', zIndex: 2 }}>
                        <tr style={{ borderBottom: '2px solid var(--border-color, #cbd5e1)' }}>
                            <th style={{ padding: '8px 10px', width: '48px', textAlign: 'center', color: 'var(--text-muted)' }}>#</th>
                            {displayedColumns.map(col => {
                                const isSortedAsc = activePagination.sort === col;
                                const isSortedDesc = activePagination.sort === `-${col}`;
                                return (
                                    <th
                                        key={col}
                                        onClick={() => handleSortClick(col)}
                                        style={{
                                            padding: '8px 12px',
                                            fontWeight: 700,
                                            color: (isSortedAsc || isSortedDesc) ? 'var(--accent, #1d4ed8)' : 'var(--text-secondary, #334155)',
                                            whiteSpace: 'nowrap',
                                            cursor: 'pointer',
                                            userSelect: 'none'
                                        }}
                                        title={`Click to sort by ${col}`}
                                    >
                                        <span style={{ display: 'inline-flex', alignItems: 'center', gap: '4px' }}>
                                            {getColumnLabel(col)}
                                            <span style={{ fontSize: '10px', color: (isSortedAsc || isSortedDesc) ? 'var(--accent, #1d4ed8)' : 'var(--text-muted)' }}>
                                                {isSortedAsc ? '▲' : isSortedDesc ? '▼' : '⇅'}
                                            </span>
                                        </span>
                                    </th>
                                );
                            })}
                            <th style={{ padding: '8px 10px', width: '60px', textAlign: 'center', color: 'var(--text-muted)' }}>Actions</th>
                        </tr>
                    </thead>
                    <tbody>
                        {visibleRows.map((row, rowIdx) => {
                            const rowNum = serverOffset + (activePagination.startRecord > 0 ? activePagination.startRecord : 1) + rowIdx;
                            const auditHover = getRowAuditHover(row);
                            const isDeact = isRecordDeactivated(row);
                            return (
                                <tr
                                    key={rowIdx}
                                    title={auditHover}
                                    style={{
                                        borderBottom: '1px solid var(--border-subtle)',
                                        background: isDeact
                                            ? 'var(--danger-bg)'
                                            : (rowIdx % 2 === 0 ? 'transparent' : 'var(--bg-secondary)'),
                                        opacity: isDeact ? 0.85 : 1
                                    }}
                                >
                                    <td style={{ padding: '8px 10px', textAlign: 'center', color: 'var(--text-muted)', fontFamily: 'monospace' }}>
                                        {rowNum}
                                    </td>
                                    {displayedColumns.map(col => (
                                        <td key={col} style={{ padding: '8px 12px', whiteSpace: 'nowrap' }}>
                                            {formatCellValue(col, row[col], row)}
                                        </td>
                                    ))}
                                    <td style={{ padding: '8px 10px', textAlign: 'center' }}>
                                        <button
                                            onClick={() => setSelectedRow({ index: rowIdx, data: row })}
                                            className="btn-secondary"
                                            style={{
                                                padding: '1px 6px',
                                                fontSize: 'var(--font-size-xs, 0.6875rem)',
                                                fontWeight: 700,
                                                lineHeight: 1.2
                                            }}
                                            title={auditHover ? `${auditHover} • Click to inspect record` : 'View complete record properties (...)'}
                                        >
                                            ...
                                        </button>
                                    </td>
                                </tr>
                            );
                        })}
                    </tbody>
                </table>
            </div>

            {/* Sliding Window Pagination Footer */}
            <div className="grid-pagination-footer">
                <div style={{ display: 'flex', alignItems: 'center', gap: '12px' }}>
                    <span>
                        Showing <strong>{activePagination.startRecord}–{activePagination.endRecord}</strong> of <strong>{activePagination.totalRecords}</strong> records{totalInDB > activePagination.totalRecords ? ` (${totalInDB} in DB)` : ''}
                    </span>
                    <label style={{ display: 'inline-flex', alignItems: 'center', gap: '4px' }}>
                        <span>Page Size:</span>
                        <select
                            value={activePagination.pageSize}
                            onChange={(e) => handlePageChange(1, parseInt(e.target.value, 10))}
                            className="grid-pagesize-select"
                        >
                            {pageSizeOptions.map(size => (
                                <option key={size} value={size}>{size}</option>
                            ))}
                        </select>
                    </label>
                </div>

                <div style={{ display: 'flex', alignItems: 'center', gap: '6px' }}>
                    <button
                        onClick={() => handlePageChange(1)}
                        disabled={!activePagination.hasPrev}
                        className="btn-secondary"
                        style={{ padding: '0.2rem 0.5rem', fontSize: 'var(--font-size-xs, 0.6875rem)', fontWeight: 600 }}
                        title="First page"
                    >
                        ⏮
                    </button>
                    <button
                        onClick={() => handlePageChange(activePagination.page - 1)}
                        disabled={!activePagination.hasPrev}
                        className="btn-secondary"
                        style={{ padding: '0.2rem 0.6rem', fontSize: 'var(--font-size-xs, 0.6875rem)', fontWeight: 600 }}
                    >
                        ◀ Prev
                    </button>
                    <span style={{ fontWeight: 700, padding: '0 4px', fontSize: 'var(--font-size-xs, 0.6875rem)' }}>
                        Page {activePagination.page} of {activePagination.totalPages}
                    </span>
                    <button
                        onClick={() => handlePageChange(activePagination.page + 1)}
                        disabled={!activePagination.hasNext}
                        className="btn-secondary"
                        style={{ padding: '0.2rem 0.6rem', fontSize: 'var(--font-size-xs, 0.6875rem)', fontWeight: 600 }}
                    >
                        Next ▶
                    </button>
                    <button
                        onClick={() => handlePageChange(activePagination.totalPages)}
                        disabled={!activePagination.hasNext}
                        className="btn-secondary"
                        style={{ padding: '0.2rem 0.5rem', fontSize: 'var(--font-size-xs, 0.6875rem)', fontWeight: 600 }}
                        title="Last page"
                    >
                        ⏭
                    </button>
                </div>
            </div>

            {/* Record Inspector Drawer / Modal for '...' action */}
            {selectedRow && (
                <div className="grid-inspector-drawer">
                    <div style={{
                        padding: '14px 16px',
                        borderBottom: '1px solid var(--border-color, #cbd5e1)',
                        display: 'flex',
                        alignItems: 'center',
                        justifyContent: 'space-between',
                        background: 'var(--bg-secondary, #f8fafc)'
                    }}>
                        <div style={{ fontWeight: 700, fontSize: '13px' }}>
                            🔎 Row #{selectedRow.index + 1} All Attributes ({Object.keys(selectedRow.data).length})
                        </div>
                        <button
                            onClick={() => setSelectedRow(null)}
                            style={{ background: 'transparent', border: 'none', cursor: 'pointer', fontSize: '16px', fontWeight: 700 }}
                        >
                            ✕
                        </button>
                    </div>

                    <div style={{ flex: 1, overflowY: 'auto', padding: '16px', display: 'flex', flexDirection: 'column', gap: '10px' }}>
                        {Object.entries(selectedRow.data).map(([key, val]) => (
                            <div
                                key={key}
                                style={{
                                    padding: '8px 10px',
                                    borderRadius: '6px',
                                    background: 'var(--bg-secondary, #f8fafc)',
                                    border: '1px solid var(--border-subtle, #e2e8f0)'
                                }}
                            >
                                <div style={{ fontSize: '11px', color: 'var(--text-muted, #64748b)', fontWeight: 600 }}>
                                    {getColumnLabel(key)} <span style={{ fontFamily: 'monospace' }}>({key})</span>
                                </div>
                                <div style={{ marginTop: '4px', fontSize: '12.5px', wordBreak: 'break-word' }}>
                                    {formatCellValue(key, val, selectedRow.data)}
                                </div>
                            </div>
                        ))}
                    </div>
                </div>
            )}
        </div>
    );
}
