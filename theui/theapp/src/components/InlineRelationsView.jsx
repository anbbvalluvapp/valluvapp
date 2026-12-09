import React, { useState, useRef } from 'react';
import { useI18n } from '../services/i18n.jsx';
import {
    getCachedTableSchema,
    formatFieldLabel,
    isGridExcludedField,
    prioritizeGridColumns,
    getNestedOrFlatValue,
    isRecordDeactivated,
    getRecordDeactivatedOn,
    ATTACHMENT,
    SERVICE_REQUEST,
    getLinkedToSpec,
    getFileMimeType,
    canEntityAction
} from '../services/entityMetadata.js';

export default function InlineRelationsView({
    relations = [],
    entity,
    targetTypeName,
    targetTypeVersion,
    entityId,
    module,
    mnemonic,
    parentPath,
    onOpenChild,
    onRaiseRequest,
    onAttachmentAdded
}) {
    const { t, formatDate, formatNumber, resolveGridLabel, formatGridValue } = useI18n();
    const canUploadAttachment = canEntityAction(ATTACHMENT, 'CREATE');
    const canCreateServiceRequest = canEntityAction(SERVICE_REQUEST, 'CREATE');
    const [activeRelKey, setActiveRelKey] = useState(() => relations[0]?.key || '');
    const [uploading, setUploading] = useState(false);
    const fileInputRef = useRef(null);

    if (!relations || relations.length === 0) {
        return null;
    }

    const currentRel = relations.find(r => r.key === activeRelKey) || relations[0];
    const isAttachmentRel = currentRel?.key?.toLowerCase().includes('attachment') || currentRel?.targetTypeName === 'Attachment';
    const isServiceRequestRel = currentRel?.key?.toLowerCase().includes('servicerequest') || currentRel?.targetTypeName === 'ServiceRequest';

    const handleFileSelect = async (e) => {
        const file = e.target.files?.[0];
        if (!file) return;

        if (!entityId || entityId === '0') {
            alert('Record must be saved before uploading attachments.');
            if (e.target) e.target.value = '';
            return;
        }

        if (!parentPath && !module) {
            alert('Operation failed: module context is required.');
            return;
        }

        const entitySlug = (entity || '').toLowerCase();
        const parentBase = parentPath || `/api/${mnemonic}/s/${module}/${entitySlug}/${entityId}`;
        const createEndpoint = `${parentBase}/att`;

        setUploading(true);
        try {
            const spec = getLinkedToSpec(ATTACHMENT);
            if (!spec?.module) {
                throw new Error('Attachment specification is missing target module in schema.');
            }
            // 1. Create attachment metadata descriptor via parent REST path
            const mimeType = getFileMimeType(file);
            const attPayload = {
                TypeName: spec.typeName,
                TypeVersion: spec.typeVersion,
                Name: file.name,
                MimeType: mimeType,
                Size: file.size
            };

            const createResp = await fetch(createEndpoint, {
                method: 'POST',
                headers: { 'Content-Type': 'application/json' },
                credentials: 'include',
                body: JSON.stringify(attPayload)
            });

            if (!createResp.ok) {
                const errBody = await createResp.text();
                throw new Error(`Failed to create attachment descriptor: ${errBody}`);
            }

            const createdData = await createResp.json();
            const attRecord = Array.isArray(createdData)
                ? createdData[0]
                : (createdData.records ? createdData.records[0] : (createdData.Records ? createdData.Records[0] : createdData));
            const attId = attRecord?.Id || attRecord?.id;

            if (!attId) {
                throw new Error('Created attachment is missing Id');
            }

            // 2. Upload raw binary payload via POST
            const uploadResp = await fetch(`/api/${mnemonic}/s/${spec.module}/attachment/${attId}/content`, {
                method: 'POST',
                headers: { 'Content-Type': mimeType },
                credentials: 'include',
                body: file
            });

            if (!uploadResp.ok) {
                const errBody = await uploadResp.text();
                throw new Error(`Failed to upload attachment binary: ${errBody}`);
            }

            // 3. Notify parent or update current relation's records
            if (onAttachmentAdded) {
                onAttachmentAdded(attRecord);
            } else if (currentRel) {
                if (!Array.isArray(currentRel.records)) {
                    currentRel.records = [];
                }
                currentRel.records.unshift(attRecord);
                currentRel.count = currentRel.records.length;
            }
        } catch (err) {
            alert(`Attachment upload failed: ${err.message}`);
        } finally {
            setUploading(false);
            if (e.target) e.target.value = '';
        }
    };

    // Extract table column keys from child records, omitting system internals (except ID)
    const getColumns = (records = []) => {
        if (!records || records.length === 0) {
            if (isAttachmentRel) {
                return ['Id', 'Name', 'MimeType', 'Size', 'CreatedAt'];
            }
            if (isServiceRequestRel) {
                return ['Id', 'RequestNumber', 'Title', 'Status', 'Priority', 'OpeningDate'];
            }
            return [];
        }
        const colSet = new Set();
        const targetType = currentRel?.targetTypeName || currentRel?.key;
        const targetSchema = getCachedTableSchema(targetType);

        records.forEach(rec => {
            if (rec && typeof rec === 'object') {
                Object.keys(rec).forEach(k => {
                    if (k.startsWith('_')) return;
                    const val = rec[k];
                    // Skip nested objects and arrays
                    if (Array.isArray(val) || (typeof val === 'object' && val !== null && !(val instanceof Date))) return;
                    // Only include business attributes plus ID (omit CreatedAt, Tenant, Deletable, etc.)
                    const isId = k.toLowerCase() === 'id';
                    if (isId || !isGridExcludedField(k)) {
                        colSet.add(k);
                    }
                });
            }
        });

        // Add read-only virtual fields defined on child entity schema
        const virtualFields = targetSchema?.virtualFields || targetSchema?.VirtualFields || [];
        virtualFields.forEach(vf => {
            colSet.add(`${vf.relationName}.${vf.sourceField}`);
        });

        return prioritizeGridColumns(Array.from(colSet), targetSchema);
    };

    const columns = currentRel ? getColumns(currentRel.records) : [];

    const getHoverInfo = (row) => {
        if (!row || typeof row !== 'object') return '';
        const info = [];
        if (row.TypeName) info.push(`Type: ${row.TypeName.split('.').pop()}`);
        if (row.Version !== undefined) info.push(`v${row.Version}`);
        if (row.EntityTypeName && row.EntityId) {
            const cleanTarget = row.EntityTypeName.split('.').pop();
            info.push(`Linked: ${cleanTarget}${row.EntityTypeVersion ? `:v${row.EntityTypeVersion}` : ''} #${row.EntityId}`);
        }
        if (row.CreatedAt) info.push(`Created: ${formatDate(row.CreatedAt)}`);
        if (row.LastUpdatedAt || row.UpdatedAt) info.push(`Updated: ${formatDate(row.LastUpdatedAt || row.UpdatedAt)}`);
        return info.join('  •  ');
    };

    const renderCell = (key, rawVal, row) => {
        let val = getNestedOrFlatValue(row, key);
        if (val === undefined || val === null) {
            val = rawVal;
        }
        if (val === null || val === undefined) return <span style={{ color: 'var(--text-muted)' }}>—</span>;
        const lower = key.toLowerCase();

        // Make ID a clean clickable link to open the child record
        if (lower === 'id') {
            const isDeact = isRecordDeactivated(row);
            const deactOn = getRecordDeactivatedOn(row);
            return (
                <span style={{ display: 'inline-flex', alignItems: 'center', gap: '6px' }}>
                    <a
                        href={`#${currentRel?.key || 'child'}/${val}`}
                        onClick={(e) => {
                            e.preventDefault();
                            onOpenChild && onOpenChild(row, currentRel.key);
                        }}
                        style={{
                            color: 'var(--accent, #1d4ed8)',
                            textDecoration: 'none',
                            fontWeight: 600,
                            fontFamily: 'monospace',
                            cursor: 'pointer'
                        }}
                        onMouseEnter={(e) => e.currentTarget.style.textDecoration = 'underline'}
                        onMouseLeave={(e) => e.currentTarget.style.textDecoration = 'none'}
                        title={`Open ${currentRel?.label || 'child'} #${val}`}
                    >
                        {val}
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

        if (typeof val === 'boolean') {
            return (
                <span style={{
                    padding: '2px 8px',
                    borderRadius: '10px',
                    fontSize: '11px',
                    fontWeight: 600,
                    background: val ? 'var(--success-bg, #dcfce7)' : 'var(--danger-bg, #fee2e2)',
                    color: val ? 'var(--success, #16a34a)' : 'var(--danger, #dc2626)'
                }}>
                    {val ? 'YES' : 'NO'}
                </span>
            );
        }

        if (typeof val === 'object') {
            return null;
        }

        if (lower === 'status' || lower === 'priority') {
            const strVal = String(val).toUpperCase();
            const isDanger = strVal.includes('CRIT') || strVal.includes('FAIL') || strVal.includes('DENI');
            const isSuccess = strVal.includes('APP') || strVal.includes('PAID') || strVal.includes('ACT');
            return (
                <span style={{
                    padding: '2px 8px',
                    borderRadius: '4px',
                    fontSize: '11px',
                    fontWeight: 700,
                    background: isDanger ? 'var(--danger-bg, #fee2e2)' : (isSuccess ? 'var(--success-bg, #dcfce7)' : 'var(--warning-bg, #fef3c7)'),
                    color: isDanger ? 'var(--danger, #dc2626)' : (isSuccess ? 'var(--success, #16a34a)' : 'var(--warning-text, #92400e)')
                }}>
                    {strVal}
                </span>
            );
        }

        if (lower.includes('amount') || lower.includes('deductible') || lower.includes('balance')) {
            const num = parseFloat(val);
            if (!isNaN(num)) {
                return <span style={{ fontFamily: 'monospace', fontWeight: 600 }}>$ {formatNumber(num, { minimumFractionDigits: 2 })}</span>;
            }
        }

        // Attachment download / preview link
        if ((currentRel?.key?.toLowerCase().includes('attachment') || row?.MimeType) && lower === 'name') {
            const attId = row.Id || row.id;
            const contentUrl = `/api/${mnemonic}/s/core/attachment/${attId}/content`;
            const downloadUrl = `/api/${mnemonic}/s/core/attachment/${attId}/download`;
            return (
                <span style={{ display: 'inline-flex', alignItems: 'center', gap: '8px' }}>
                    <a
                        href={contentUrl}
                        target="_blank"
                        rel="noopener noreferrer"
                        style={{
                            color: 'var(--accent, #1d4ed8)',
                            textDecoration: 'none',
                            fontWeight: 600,
                            display: 'inline-flex',
                            alignItems: 'center',
                            gap: '4px'
                        }}
                        onMouseEnter={(e) => e.currentTarget.style.textDecoration = 'underline'}
                        onMouseLeave={(e) => e.currentTarget.style.textDecoration = 'none'}
                        title={`View ${val} in new tab`}
                    >
                        📎 {val}
                    </a>
                    <a
                        href={downloadUrl}
                        style={{
                            color: 'var(--text-muted, #64748b)',
                            textDecoration: 'none',
                            fontSize: '12px',
                            padding: '1px 5px',
                            borderRadius: '4px',
                            background: 'var(--bg-secondary, #f1f5f9)'
                        }}
                        onMouseEnter={(e) => {
                            e.currentTarget.style.color = 'var(--accent, #1d4ed8)';
                            e.currentTarget.style.background = '#e2e8f0';
                        }}
                        onMouseLeave={(e) => {
                            e.currentTarget.style.color = 'var(--text-muted, #64748b)';
                            e.currentTarget.style.background = 'var(--bg-secondary, #f1f5f9)';
                        }}
                        title={`Download ${val}`}
                    >
                        ⬇️
                    </a>
                    <button
                        type="button"
                        onClick={async (e) => {
                            e.stopPropagation();
                            if (!window.confirm(`Are you sure you want to delete attachment "${val}"?`)) return;
                            try {
                                const delResp = await fetch(`/api/${mnemonic}/s/core/att/${attId}`, {
                                    method: 'DELETE',
                                    credentials: 'include'
                                });
                                if (delResp.ok) {
                                    if (onAttachmentAdded) onAttachmentAdded();
                                } else {
                                    const errTxt = await delResp.text();
                                    alert(`Failed to delete attachment: ${errTxt}`);
                                }
                            } catch (err) {
                                alert(`Error deleting attachment: ${err.message}`);
                            }
                        }}
                        style={{
                            background: 'transparent',
                            border: 'none',
                            color: 'var(--text-muted, #64748b)',
                            cursor: 'pointer',
                            fontSize: '12px',
                            padding: '1px 4px',
                            borderRadius: '4px'
                        }}
                        onMouseEnter={(e) => e.currentTarget.style.color = 'var(--danger, #dc2626)'}
                        onMouseLeave={(e) => e.currentTarget.style.color = 'var(--text-muted, #64748b)'}
                        title={`Delete ${val}`}
                    >
                        <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
                            <polyline points="3 6 5 6 21 6" />
                            <path d="M19 6v14a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V6m3 0V4a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2" />
                        </svg>
                    </button>
                </span>
            );
        }

        if (lower === 'size' && typeof val === 'number') {
            if (val < 1024) return `${val} B`;
            if (val < 1024 * 1024) return `${(val / 1024).toFixed(1)} KB`;
            return `${(val / (1024 * 1024)).toFixed(1)} MB`;
        }

        if (lower.includes('date') || lower.includes('dob') || (typeof val === 'string' && /^\d{4}-\d{2}-\d{2}/.test(val))) {
            return <span style={{ fontSize: '12px', color: 'var(--text-secondary)' }}>{formatGridValue(val, 'date')}</span>;
        }

        if (typeof val === 'number') {
            return formatGridValue(val, 'float64');
        }

        return String(val);
    };

    return (
        <div className="rel-card">
            {/* Relational Tabs Header */}
            <div className="rel-tabs-header">
                <div className="rel-tabs-label" style={{ display: 'inline-flex', alignItems: 'center', gap: '5px' }}>
                    <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round" strokeLinejoin="round">
                        <path d="M10 13a5 5 0 0 0 7.54.54l3-3a5 5 0 0 0-7.07-7.07l-1.72 1.71" />
                        <path d="M14 11a5 5 0 0 0-7.54-.54l-3 3a5 5 0 0 0 7.07 7.07l1.71-1.71" />
                    </svg>
                    <span>Relations:</span>
                </div>
                {relations.map(rel => {
                    const isActive = rel.key === activeRelKey;
                    return (
                        <button
                            key={rel.key}
                            onClick={() => setActiveRelKey(rel.key)}
                            className={`rel-tab-btn ${isActive ? 'active' : ''}`}
                        >
                            <span>{rel.label}</span>
                            <span className="rel-tab-badge">
                                {rel.count}
                            </span>
                        </button>
                    );
                })}

                {/* Right-aligned action buttons */}
                <div style={{ marginLeft: 'auto', display: 'flex', alignItems: 'center', gap: '8px', paddingRight: '6px' }}>
                    {isAttachmentRel && canUploadAttachment && (
                        <>
                            <input
                                type="file"
                                ref={fileInputRef}
                                style={{ display: 'none' }}
                                onChange={handleFileSelect}
                            />
                            <button
                                type="button"
                                className="btn-action-sm"
                                onClick={() => fileInputRef.current?.click()}
                                disabled={uploading || !entityId || entityId === '0'}
                                title={(!entityId || entityId === '0') ? 'Save record first to upload attachments' : 'Upload attachment'}
                            >
                                <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
                                    <path d="M21.44 11.05l-9.19 9.19a6 6 0 0 1-8.49-8.49l9.19-9.19a4 4 0 0 1 5.66 5.66l-9.2 9.19a2 2 0 0 1-2.83-2.83l8.49-8.48" />
                                </svg>
                                <span>{uploading ? 'Uploading...' : 'Upload Attachment'}</span>
                            </button>
                        </>
                    )}
                    {isServiceRequestRel && onRaiseRequest && canCreateServiceRequest && (
                        <button
                            type="button"
                            className="btn-action-sm"
                            onClick={onRaiseRequest}
                        >
                            <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
                                <path d="M2 9a3 3 0 0 1 0 6v2a2 2 0 0 0 2 2h16a2 2 0 0 0 2-2v-2a3 3 0 0 1 0-6V7a2 2 0 0 0-2-2H4a2 2 0 0 0-2 2z" />
                                <line x1="13" y1="5" x2="13" y2="19" strokeDasharray="2 2" />
                            </svg>
                            <span>Raise Request</span>
                        </button>
                    )}
                </div>
            </div>

            {/* Relational Content Area */}
            <div className="rel-card-body">
                {(!currentRel?.records || currentRel.records.length === 0) ? (
                    <div className="empty-state-box">
                        <div>No {currentRel?.label || 'related'} records linked to this {entity || 'object'}.</div>
                        {isAttachmentRel && canUploadAttachment && (
                            <div style={{ marginTop: '0.75rem' }}>
                                <button
                                    type="button"
                                    className="btn-primary"
                                    onClick={() => fileInputRef.current?.click()}
                                    disabled={uploading || !entityId || entityId === '0'}
                                    title={(!entityId || entityId === '0') ? 'Save record first to upload attachments' : 'Upload attachment'}
                                >
                                    📎 {uploading ? 'Uploading...' : 'Upload First Attachment'}
                                </button>
                            </div>
                        )}
                        {isServiceRequestRel && onRaiseRequest && canCreateServiceRequest && (
                            <div style={{ marginTop: '0.75rem' }}>
                                <button
                                    type="button"
                                    className="btn-primary"
                                    onClick={onRaiseRequest}
                                >
                                    🎫 Raise Service Request
                                </button>
                            </div>
                        )}
                    </div>
                ) : (
                    <div className="rel-table-container">
                        <table className="dynamic-table rel-table">
                            <thead>
                                <tr>
                                    {columns.map(col => {
                                        const relTarget = currentRel?.targetTypeName || currentRel?.key || '';
                                        const relSchema = getCachedTableSchema(relTarget);
                                        const relPrefix = relSchema?.typeName?.includes('.')
                                            ? relSchema.typeName.split('.')[0].replace(/model$/i, '') + '.' + relSchema.typeName.split('.').pop()
                                            : '';
                                        const label = col.includes('.')
                                            ? `${resolveGridLabel(col.split('.')[0], col.split('.')[0])}: ${resolveGridLabel(col.split('.')[1], col.split('.')[1])}`
                                            : resolveGridLabel(relPrefix ? `${relPrefix}.${col}` : col, col);
                                        return (
                                            <th key={col} style={{ whiteSpace: 'nowrap' }}>
                                                {label}
                                            </th>
                                        );
                                    })}
                                </tr>
                            </thead>
                            <tbody>
                                {currentRel.records.map((row, idx) => {
                                    const isDeact = isRecordDeactivated(row);
                                    return (
                                        <tr
                                            key={idx}
                                            title={getHoverInfo(row)}
                                            style={{
                                                background: isDeact ? 'var(--danger-subtle-bg, #fff5f5)' : undefined,
                                                opacity: isDeact ? 0.85 : 1
                                            }}
                                        >
                                            {columns.map(col => (
                                                <td key={col} style={{ whiteSpace: 'nowrap' }}>
                                                    {renderCell(col, row[col], row)}
                                                </td>
                                            ))}
                                        </tr>
                                    );
                                })}
                            </tbody>
                        </table>
                    </div>
                )}
            </div>
        </div>
    );
}
