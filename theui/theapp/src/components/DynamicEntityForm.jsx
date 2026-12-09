import React, { useState, useEffect, useRef } from 'react';
import { useI18n } from '../services/i18n.jsx';
import { partitionEntityRecord, getEntityId, deriveRecordPresentation, formatFieldLabel, ATTACHMENT, SERVICE_REQUEST, getLinkedToSpec, getCachedTableSchema, getFileMimeType, canEntityAction } from '../services/entityMetadata.js';
import InlineRelationsView from './InlineRelationsView.jsx';
import { emitOpenEntityTab } from '../services/workspaceEvents.js';
import { getCurrentUser } from '../services/apiClient.js';

export default function DynamicEntityForm({
    record = {},
    entityName = '',
    module = '',
    mnemonic = '',
    onSaveSuccess
}) {
    const { t, formatDate, formatNumber, resolveGridLabel } = useI18n();

    // Baseline record reference for tracking changes across relations and scalar fields
    const initialRecordRef = useRef(record);

    // Partition initial record into system info, business fields, and relations
    const [partition, setPartition] = useState(() => partitionEntityRecord(record, entityName));
    const [formData, setFormData] = useState({});
    const [dirty, setDirty] = useState(false);
    const [saving, setSaving] = useState(false);
    const [message, setMessage] = useState(null);

    // Dynamic attached records (Service Requests & direct Attachments)
    const [attachedRequests, setAttachedRequests] = useState([]);
    const [attachedFiles, setAttachedFiles] = useState([]);
    const [showRaiseModal, setShowRaiseModal] = useState(false);
    const [raisingSR, setRaisingSR] = useState(false);
    const [srForm, setSrForm] = useState({
        title: '',
        kind: 'REQUEST',
        priority: 'P3',
        severity: 'MEDIUM',
        groupId: '',
        description: '',
        file: null
    });

    // Group & User Assignment / Transfer state
    const [availableGroups, setAvailableGroups] = useState([]);
    const [availableUsers, setAvailableUsers] = useState([]);
    const [showReassignModal, setShowReassignModal] = useState(false);
    const [reassigning, setReassigning] = useState(false);
    const [reassignForm, setReassignForm] = useState({ groupId: '', userId: '' });
    const [groupMembers, setGroupMembers] = useState([]);
    const [showTransferModal, setShowTransferModal] = useState(false);
    const [transferring, setTransferring] = useState(false);
    const [transferForm, setTransferForm] = useState({ toUserId: '', groupId: '', reason: '' });

    const currentEntityId = getEntityId(record) || getEntityId(partition.systemInfo) || record.Id || record.id || '';
    const rawTypeName = record.TypeName || entityName || '';
    const cleanTypeName = rawTypeName.includes('.') ? rawTypeName.split('.').pop() : rawTypeName;
    let qualifiedTypeName = (record.TypeName && record.TypeName.includes('.')) ? record.TypeName : '';
    if (!qualifiedTypeName) {
        const tbl = getCachedTableSchema(rawTypeName) || getCachedTableSchema(entityName);
        if (tbl && tbl.typeName && tbl.typeName.includes('.')) {
            qualifiedTypeName = tbl.typeName;
        } else if (cleanTypeName.toLowerCase() === 'servicerequest') {
            qualifiedTypeName = 'coremodel.ServiceRequest';
        } else if (cleanTypeName.toLowerCase() === 'attachment') {
            qualifiedTypeName = 'coremodel.Attachment';
        } else if (module) {
            qualifiedTypeName = `${module}model.${cleanTypeName}`;
        } else {
            qualifiedTypeName = `coremodel.${cleanTypeName}`;
        }
    }
    const entityTypeVersion = record.TypeVersion || 1;

    const tableSchema = getCachedTableSchema(rawTypeName) || getCachedTableSchema(entityName);
    const hasAttachments = Boolean(
        tableSchema?.relations?.some(r =>
            r.relType === 'linked_to' && (r.targetTypeName === 'Attachment' || r.fieldName === 'Attachments')
        ) ||
        partition.relations?.some(r =>
            r.relType === 'linked_to' && (r.targetTypeName === 'Attachment' || r.key?.toLowerCase().includes('attachment'))
        )
    );

    const loadAttachedData = async () => {
        const curId = getEntityId(record) || getEntityId(partition.systemInfo) || record.Id || record.id || '';
        if (!curId || curId === '0' || !mnemonic) return;

        const srSpec = getLinkedToSpec(SERVICE_REQUEST);

        // 1. Fetch attached service requests via POST to /<srModule>/library (no data leaked in URL)
        try {
            const srResp = await fetch(`/api/${mnemonic}/s/${srSpec.module}/library`, {
                method: 'POST',
                headers: { 'Content-Type': 'application/json', 'Accept': 'application/json' },
                credentials: 'include',
                body: JSON.stringify({
                    root: {
                        type: 'ServiceRequest',
                        where: {
                            and: [
                                { op: 'eq', field: 'EntityTypeName', value: qualifiedTypeName },
                                { op: 'eq', field: 'EntityTypeVersion', value: entityTypeVersion },
                                { op: 'eq', field: 'EntityId', value: parseInt(curId, 10) }
                            ]
                        }
                    }
                })
            });
            if (srResp.ok) {
                const srData = await srResp.json();
                const list = Array.isArray(srData) ? srData : (srData?.records || srData?.Records || []);
                const openList = list.filter(r => r && r.Status !== 'CLOSED' && r.Active !== false);
                setAttachedRequests(openList);
            }
        } catch (e) {
            console.warn('Failed to fetch attached service requests:', e);
        }

        // 2. Fetch direct attachments ONLY if the entity defines WithAttachments
        if (hasAttachments) {
            try {
                const attSpec = getLinkedToSpec(ATTACHMENT);
                const attResp = await fetch(`/api/${mnemonic}/s/${attSpec.module}/library`, {
                    method: 'POST',
                    headers: { 'Content-Type': 'application/json', 'Accept': 'application/json' },
                    credentials: 'include',
                    body: JSON.stringify({
                        root: {
                            type: 'Attachment',
                            where: {
                                and: [
                                    { op: 'eq', field: 'EntityTypeName', value: qualifiedTypeName },
                                    { op: 'eq', field: 'EntityTypeVersion', value: entityTypeVersion },
                                    { op: 'eq', field: 'EntityId', value: parseInt(curId, 10) }
                                ]
                            }
                        }
                    })
                });
                if (attResp.ok) {
                    const attData = await attResp.json();
                    const list = Array.isArray(attData) ? attData : (attData?.records || attData?.Records || []);
                    setAttachedFiles(list.filter(r => r && r.Active !== false));
                }
            } catch (e) {
                console.warn('Failed to fetch direct attachments:', e);
            }
        }
    };

    useEffect(() => {
        loadAttachedData();
    }, [record, entityName, mnemonic]);

    const isServiceRequestEntity = cleanTypeName.toLowerCase() === 'servicerequest';
    const isUserEntity = cleanTypeName.toLowerCase() === 'user';

    const loadGroupsAndUsers = async () => {
        if (!mnemonic) return;
        try {
            const grpResp = await fetch(`/api/${mnemonic}/s/core/library`, {
                method: 'POST',
                headers: { 'Content-Type': 'application/json', 'Accept': 'application/json' },
                credentials: 'include',
                body: JSON.stringify({
                    root: {
                        type: 'UserGroup',
                        projection: ['Id', 'Code', 'Name', 'Description', 'AssignmentStrategy', 'Active']
                    }
                })
            });
            if (grpResp.ok) {
                const grpData = await grpResp.json();
                const list = Array.isArray(grpData) ? grpData : (grpData?.records || grpData?.Records || []);
                setAvailableGroups(list.filter(g => g && g.Active !== false));
            }
        } catch (e) {
            console.warn('Failed to fetch user groups:', e);
        }

        if (showReassignModal || showTransferModal) {
            try {
                const usrResp = await fetch(`/api/${mnemonic}/s/core/library`, {
                    method: 'POST',
                    headers: { 'Content-Type': 'application/json', 'Accept': 'application/json' },
                    credentials: 'include',
                    body: JSON.stringify({
                        root: {
                            type: 'User',
                            projection: ['Id', 'UserId', 'FirstName', 'LastName', 'Email', 'Active']
                        }
                    })
                });
                if (usrResp.ok) {
                    const usrData = await usrResp.json();
                    const list = Array.isArray(usrData) ? usrData : (usrData?.records || usrData?.Records || []);
                    setAvailableUsers(list.filter(u => u && u.Active !== false));
                }
            } catch (e) {
                console.warn('Failed to fetch users:', e);
            }
        }
    };

    useEffect(() => {
        if (showRaiseModal || showReassignModal || showTransferModal) {
            loadGroupsAndUsers();
        }
    }, [showRaiseModal, showReassignModal, showTransferModal, mnemonic]);

    const loadMembersForGroup = async (groupId) => {
        if (!groupId || !mnemonic) {
            setGroupMembers([]);
            return;
        }
        try {
            const resp = await fetch(`/api/${mnemonic}/s/core/ug/${encodeURIComponent(groupId)}?depth=1`, {
                headers: { 'Accept': 'application/json', 'Cache-Control': 'no-cache' },
                credentials: 'include'
            });
            if (resp.ok) {
                const grp = await resp.json();
                const users = Array.isArray(grp?.Users) ? grp.Users.filter(u => u && u.Active !== false) : [];
                setGroupMembers(users);
            }
        } catch (e) {
            console.warn('Failed to load group members:', e);
            setGroupMembers([]);
        }
    };

    const handleSelfAssignSR = async () => {
        const curUser = getCurrentUser();
        if (!curUser || !currentEntityId) return;
        let userPk = curUser.id || curUser.Id;
        if (!userPk && curUser.userId) {
            const matched = availableUsers.find(u => String(u.UserId || '').toLowerCase() === String(curUser.userId).toLowerCase());
            if (matched) userPk = matched.Id || matched.id;
        }
        setReassigning(true);
        setMessage(null);
        try {
            const srSpec = getLinkedToSpec(SERVICE_REQUEST);
            const payload = {
                Id: parseInt(currentEntityId, 10),
                AssignedUser: userPk ? { Id: parseInt(userPk, 10) } : { UserId: curUser.userId }
            };
            const resp = await fetch(`/api/${mnemonic}/s/${srSpec.module}/${srSpec.targetEntity}/${currentEntityId}`, {
                method: 'POST',
                headers: { 'Content-Type': 'application/json', 'Accept': 'application/json' },
                credentials: 'include',
                body: JSON.stringify(payload)
            });
            if (!resp.ok) {
                let errMsg = `Failed to self-assign (${resp.status})`;
                try {
                    const ej = await resp.json();
                    if (ej?.error) errMsg = ej.error;
                } catch (_) {}
                setMessage({ type: 'error', text: errMsg });
                return;
            }
            const freshResp = await fetch(`/api/${mnemonic}/s/${srSpec.module}/${srSpec.targetEntity}/${currentEntityId}`, {
                headers: { 'Accept': 'application/json', 'Cache-Control': 'no-cache' },
                credentials: 'include'
            });
            const updated = freshResp.ok ? await freshResp.json() : await resp.json();
            initialRecordRef.current = updated;
            const p = partitionEntityRecord(updated, entityName);
            setPartition(p);
            const refreshedForm = {};
            p.businessFields.forEach(f => { refreshedForm[f.key] = f.value ?? ''; });
            setFormData(refreshedForm);
            setMessage({ type: 'success', text: `Service Request assigned to ${curUser.userId}.` });
            onSaveSuccess && onSaveSuccess(updated);
        } catch (err) {
            setMessage({ type: 'error', text: `Self-assign failed: ${err.message}` });
        } finally {
            setReassigning(false);
        }
    };

    const handleOpenReassignModal = () => {
        const curGrpId = record?.AssignedGroup?.Id || record?.AssignedGroup?.id || '';
        const curUsrId = record?.AssignedUser?.Id || record?.AssignedUser?.id || '';
        setReassignForm({
            groupId: curGrpId ? String(curGrpId) : '',
            userId: curUsrId ? String(curUsrId) : ''
        });
        if (curGrpId) {
            loadMembersForGroup(curGrpId);
        } else {
            setGroupMembers([]);
        }
        setShowReassignModal(true);
    };

    const computedRelations = React.useMemo(() => {
        const baseRelations = [...(partition.relations || [])];

        // Attachments relation: ONLY if the entity carries WithAttachments (rel: "linked_to")
        if (hasAttachments) {
            const attIdx = baseRelations.findIndex(r => r.key?.toLowerCase().includes('attachment') || r.targetTypeName === 'Attachment');
            if (attIdx >= 0) {
                const existing = baseRelations[attIdx].records || [];
                const merged = [...existing];
                attachedFiles.forEach(af => {
                    if (!merged.some(m => String(m.Id || m.id) === String(af.Id || af.id))) {
                        merged.unshift(af);
                    }
                });
                baseRelations[attIdx] = {
                    ...baseRelations[attIdx],
                    count: merged.length,
                    records: merged
                };
            } else {
                baseRelations.push({
                    key: 'Attachments',
                    label: 'Attachments',
                    count: attachedFiles.length,
                    records: attachedFiles,
                    relType: 'linked_to',
                    targetTypeName: 'Attachment'
                });
            }
        }

        // Service Requests relation (always supported as universal standalone ticket / triage entity)
        const srIdx = baseRelations.findIndex(r => r.key?.toLowerCase().includes('servicerequest') || r.targetTypeName === 'ServiceRequest');
        if (srIdx >= 0) {
            baseRelations[srIdx] = {
                ...baseRelations[srIdx],
                count: attachedRequests.length,
                records: attachedRequests
            };
        } else {
            baseRelations.push({
                key: 'ServiceRequests',
                label: 'Service Requests',
                count: attachedRequests.length,
                records: attachedRequests,
                relType: 'linked_to',
                targetTypeName: 'ServiceRequest'
            });
        }

        return baseRelations;
    }, [partition.relations, attachedFiles, attachedRequests, hasAttachments]);

    useEffect(() => {
        initialRecordRef.current = record;
        const p = partitionEntityRecord(record, entityName);
        setPartition(p);
        const initialForm = {};
        p.businessFields.forEach(f => {
            initialForm[f.key] = f.value ?? '';
        });
        setFormData(initialForm);
        setDirty(false);
        setMessage(null);
    }, [record, entityName]);

    const handleFieldChange = (key, val) => {
        setFormData(prev => ({ ...prev, [key]: val }));
        setDirty(true);
        setMessage(null);
    };

    const handleReset = () => {
        const initialForm = {};
        partition.businessFields.forEach(f => {
            initialForm[f.key] = f.value ?? '';
        });
        setFormData(initialForm);
        setDirty(false);
        setMessage(null);
    };

    /**
     * Determines whether an object has changed compared to its baseline.
     */
    const isObjectUnchanged = (curr, orig) => {
        if (curr === orig) return true;
        if (!curr || !orig) return false;
        if (typeof curr !== 'object' || typeof orig !== 'object') return curr === orig;

        const currKeys = Object.keys(curr).filter(k => !k.startsWith('_'));
        const origKeys = Object.keys(orig).filter(k => !k.startsWith('_'));
        if (currKeys.length !== origKeys.length) return false;

        for (const k of currKeys) {
            const v1 = curr[k];
            const v2 = orig[k];
            if (v1 === v2) continue;
            if (v1 === null || v1 === undefined || v2 === null || v2 === undefined) return false;

            if (typeof v1 === 'object' && typeof v2 === 'object') {
                if (v1 instanceof Date || v2 instanceof Date) {
                    if (new Date(v1).getTime() !== new Date(v2).getTime()) return false;
                } else if (Array.isArray(v1) && Array.isArray(v2)) {
                    if (v1.length !== v2.length) return false;
                    for (let i = 0; i < v1.length; i++) {
                        if (!isObjectUnchanged(v1[i], v2[i])) return false;
                    }
                } else if (!isObjectUnchanged(v1, v2)) {
                    return false;
                }
            } else {
                return false;
            }
        }
        return true;
    };

    /**
     * Preserves ID-only references for unchanged relations and full objects for changed or new children.
     */
    const processRelationForPayload = (val, originalVal) => {
        if (val === null || val === undefined) return val;

        if (Array.isArray(val)) {
            return val.map((item, idx) => {
                if (!item || typeof item !== 'object') return item;
                const itemId = getEntityId(item) || item.Id || item.id;

                // New child without ID -> include full object
                if (!itemId) {
                    return item;
                }

                // Match original child by ID or index
                const origItem = Array.isArray(originalVal)
                    ? originalVal.find(o => String(getEntityId(o) || o.Id || o.id) === String(itemId)) || originalVal[idx]
                    : null;

                // Unchanged child -> send ID-only reference
                if (origItem && isObjectUnchanged(item, origItem)) {
                    const numId = parseInt(itemId, 10);
                    return { Id: !isNaN(numId) ? numId : itemId };
                }

                // Changed child -> include full object
                return item;
            });
        }

        if (typeof val === 'object' && !(val instanceof Date)) {
            const relId = getEntityId(val) || val.Id || val.id;
            if (!relId) {
                return val;
            }
            if (originalVal && isObjectUnchanged(val, originalVal)) {
                const numId = parseInt(relId, 10);
                return { Id: !isNaN(numId) ? numId : relId };
            }
            return val;
        }

        return val;
    };

    /**
     * Builds the complete entity payload for saving: full root entity with edited business fields,
     * ID-only references for unchanged relations, and full representations for modified children.
     */
    const buildSavePayload = () => {
        const orig = initialRecordRef.current || record;
        const entityId = getEntityId(record) || getEntityId(partition.systemInfo) || record.Id || record.id || '';

        // 1. Full root entity overlaying updated business formData
        const payload = {
            ...record,
            ...formData
        };

        if (entityId) {
            const numId = parseInt(entityId, 10);
            payload.Id = !isNaN(numId) ? numId : entityId;
        }

        // 2. Discover all relation attributes
        const relationKeys = new Set((partition.relations || []).map(r => r.key));
        Object.keys(record).forEach(k => {
            if (k.startsWith('_')) return;
            const val = record[k];
            if (val && typeof val === 'object' && !(val instanceof Date)) {
                if (k.toLowerCase() !== 'tenant' && k.toLowerCase() !== 'tenantid') {
                    relationKeys.add(k);
                }
            }
        });

        // 3. Normalize relations: ID-only for unchanged, full for changed/new
        relationKeys.forEach(relKey => {
            if (payload[relKey] !== undefined) {
                payload[relKey] = processRelationForPayload(payload[relKey], orig[relKey]);
            }
        });

        // 4. Ensure Tenant is purely an ID-only reference
        if (payload.Tenant && typeof payload.Tenant === 'object') {
            const tId = getEntityId(payload.Tenant) || payload.Tenant.Id || payload.Tenant.id;
            if (tId) {
                const numTId = parseInt(tId, 10);
                payload.Tenant = { Id: !isNaN(numTId) ? numTId : tId };
            }
        }

        // 5. Remove transient client-only timestamp (server manages audit timestamps)
        delete payload.updated_at;

        return payload;
    };

    /**
     * Reconciles the server's update response with the baseline record.
     * Unchanged children returned as ID-only references preserve their original full attributes.
     * Deleted children (omitted by the server) are naturally dropped.
     */
    const mergeSavedRecord = (orig, updated) => {
        if (!orig || !updated) return updated || orig;
        const merged = { ...orig, ...updated };

        const relationKeys = new Set((partition.relations || []).map(r => r.key));
        Object.keys(orig).forEach(k => {
            if (k.startsWith('_')) return;
            const val = orig[k];
            if (val && typeof val === 'object' && !(val instanceof Date)) {
                if (k.toLowerCase() !== 'tenant' && k.toLowerCase() !== 'tenantid') {
                    relationKeys.add(k);
                }
            }
        });

        relationKeys.forEach(relKey => {
            const updatedVal = updated[relKey];
            const origVal = orig[relKey];

            if (updatedVal === undefined) return;
            if (updatedVal === null) {
                merged[relKey] = null;
                return;
            }

            if (Array.isArray(updatedVal)) {
                const origList = Array.isArray(origVal) ? origVal : [];
                merged[relKey] = updatedVal.map((item, idx) => {
                    if (!item || typeof item !== 'object') return item;
                    const itemId = getEntityId(item) || item.Id || item.id;
                    const keys = Object.keys(item).filter(k => !k.startsWith('_'));
                    const isIdOnly = keys.length === 1 && (keys[0] === 'Id' || keys[0] === 'id');
                    if (isIdOnly && itemId) {
                        const existing = origList.find(o => String(getEntityId(o) || o.Id || o.id) === String(itemId)) || origList[idx];
                        if (existing) {
                            return { ...existing };
                        }
                    }
                    return item;
                });
            } else if (typeof updatedVal === 'object' && !(updatedVal instanceof Date)) {
                const relId = getEntityId(updatedVal) || updatedVal.Id || updatedVal.id;
                const keys = Object.keys(updatedVal).filter(k => !k.startsWith('_'));
                const isIdOnly = keys.length === 1 && (keys[0] === 'Id' || keys[0] === 'id');
                if (isIdOnly && relId && origVal) {
                    merged[relKey] = { ...origVal };
                } else {
                    merged[relKey] = updatedVal;
                }
            }
        });

        return merged;
    };

    const handleSave = async (e) => {
        e.preventDefault();
        setSaving(true);
        setMessage(null);

        const entityId = getEntityId(record) || getEntityId(partition.systemInfo) || record.Id || record.id || '';
        const schema = getCachedTableSchema(entityName);
        const targetModule = module || schema?.module;
        if (!targetModule) {
            setMessage({ type: 'error', text: `Cannot save record: missing module context for entity "${entityName}".` });
            setSaving(false);
            return;
        }
        const targetEntity = (entityName || 'entity').toLowerCase();

        try {
            // Save payload to REST endpoint
            const endpoint = entityId
                ? `/api/${mnemonic}/s/${targetModule}/${targetEntity}/${entityId}`
                : `/api/${mnemonic}/s/${targetModule}/${targetEntity}`;

            const payload = buildSavePayload();

            const resp = await fetch(endpoint, {
                method: 'POST',
                headers: {
                    'Content-Type': 'application/json',
                    'Accept': 'application/json'
                },
                credentials: 'include',
                body: JSON.stringify(payload)
            });

            if (resp.ok) {
                const updated = await resp.json();
                const orig = initialRecordRef.current || record;
                const merged = mergeSavedRecord(orig, updated);
                setMessage({ type: 'success', text: 'Record updated successfully.' });
                setDirty(false);
                initialRecordRef.current = merged;
                const p = partitionEntityRecord(merged, entityName);
                setPartition(p);
                const refreshedForm = {};
                p.businessFields.forEach(f => {
                    refreshedForm[f.key] = f.value ?? '';
                });
                setFormData(refreshedForm);
                onSaveSuccess && onSaveSuccess(merged);
            } else {
                let errText = `Server returned status ${resp.status}`;
                try {
                    const errJson = await resp.json();
                    if (errJson?.error) errText = errJson.error;
                } catch (_) { }
                setMessage({ type: 'error', text: errText });
            }
        } catch (err) {
            setMessage({ type: 'error', text: `Save failed: ${err.message}` });
        } finally {
            setSaving(false);
        }
    };

    const handleOpenChild = async (childRecord, relationKey) => {
        const isSR = relationKey?.toLowerCase().includes('servicerequest') || (childRecord?.TypeName && childRecord.TypeName.toLowerCase().includes('servicerequest'));
        const srSpec = isSR ? getLinkedToSpec(SERVICE_REQUEST) : null;
        const childSchema = !isSR ? getCachedTableSchema(childRecord?.TypeName || relationKey) : null;
        const targetModule = isSR ? srSpec.module : (childSchema?.module || module);
        if (!targetModule) {
            throw new Error(`Cannot open relation "${relationKey}": missing module context in schema and props.`);
        }
        const childEntity = isSR ? srSpec.targetEntity : (childSchema?.tableName || relationKey.replace(/s$/, '')).toLowerCase();
        const presentation = deriveRecordPresentation(childRecord, isSR ? 'ServiceRequest' : childEntity);
        const childId = presentation.id;
        let freshChild = childRecord;

        // Whenever an entity is looked up, fetch it afresh from the server
        if (childId && mnemonic) {
            try {
                const resp = await fetch(`/api/${mnemonic}/s/${targetModule}/${childEntity}/${encodeURIComponent(childId)}`, {
                    headers: { 'Accept': 'application/json', 'Cache-Control': 'no-cache' },
                    credentials: 'include'
                });
                if (resp.ok) {
                    freshChild = await resp.json();
                }
            } catch (err) {
                console.warn('Failed to fetch fresh child record, using embedded:', err);
            }
        }

        emitOpenEntityTab({
            id: `${isSR ? 'sr' : presentation.entity}_${presentation.id}`,
            title: presentation.title || (isSR ? `SR #${childId}` : presentation.id),
            entity: isSR ? 'servicerequest' : presentation.entity,
            module: targetModule,
            data: freshChild
        });
    };

    const formatSystemTimestamp = (val) => {
        if (!val) return null;
        try {
            const d = new Date(val);
            if (isNaN(d.getTime())) return String(val);
            const yyyy = d.getFullYear();
            const mm = String(d.getMonth() + 1).padStart(2, '0');
            const dd = String(d.getDate()).padStart(2, '0');
            const hh = String(d.getHours()).padStart(2, '0');
            const min = String(d.getMinutes()).padStart(2, '0');
            const ss = String(d.getSeconds()).padStart(2, '0');
            return `${yyyy}-${mm}-${dd} ${hh}:${min}:${ss}`;
        } catch (_) {
            return String(val);
        }
    };

    // Format contrasted read-only system header strip hugging top border
    const renderSystemStripElements = () => {
        const info = partition.systemInfo;
        const entityId = getEntityId(info) || getEntityId(record) || record.id || '';
        const rawType = info.Type || record.TypeName || entityName || 'DomainObject';
        const cleanType = formatFieldLabel(rawType.includes('.') ? rawType.split('.').pop() : rawType);
        const typeVer = info.TypeVersion ?? record.TypeVersion ?? 1;
        const createdBy = info.CreatedBy || info.created_by || record.CreatedBy || record.created_by;
        const createdAt = info.CreatedAt || info.created_at || record.CreatedAt || record.created_at;
        const updatedAt = info.LastUpdatedAt || info.last_updated_at || info.UpdatedAt || info.updated_at || record.LastUpdatedAt || record.last_updated_at;
        const deact = info.DeactivatedOn || info.deactivated_on || record.DeactivatedOn || record.deactivated_on;

        // Polymorphic linked entity information
        const linkedTypeName = info.EntityTypeName || record.EntityTypeName;
        const linkedTypeVer = info.EntityTypeVersion ?? record.EntityTypeVersion;
        const linkedEntityId = info.EntityId || record.EntityId;
        const cleanLinkedType = linkedTypeName ? formatFieldLabel(linkedTypeName.includes('.') ? linkedTypeName.split('.').pop() : linkedTypeName) : '';

        return (
            <div style={{ display: 'flex', alignItems: 'center', gap: '8px', flexWrap: 'nowrap' }}>
                {entityId && (
                    <span>
                        <span style={{ color: '#94a3b8', fontWeight: 600 }}>ID: </span>
                        <strong style={{ color: '#38bdf8', fontWeight: 700 }}>{entityId}</strong>
                    </span>
                )}
                <span style={{ color: '#475569' }}>•</span>
                <span>
                    <span style={{ color: '#94a3b8', fontWeight: 600 }}>Type: </span>
                    <strong style={{ color: '#f1f5f9', fontWeight: 600 }}>{cleanType}:v{typeVer}</strong>
                </span>
                <span style={{ color: '#475569' }}>•</span>
                <span>
                    <span style={{ color: '#94a3b8', fontWeight: 600 }}>Tenant: </span>
                    <strong style={{ color: '#34d399', fontWeight: 700 }}>{(mnemonic || '—').toUpperCase()}</strong>
                </span>
                {createdBy && (
                    <>
                        <span style={{ color: '#475569' }}>•</span>
                        <span>
                            <span style={{ color: '#94a3b8', fontWeight: 600 }}>By: </span>
                            <span style={{ color: '#e2e8f0' }}>{createdBy}</span>
                        </span>
                    </>
                )}
                {createdAt && (
                    <>
                        <span style={{ color: '#475569' }}>•</span>
                        <span>
                            <span style={{ color: '#94a3b8', fontWeight: 600 }}>Created: </span>
                            <span style={{ color: '#e2e8f0' }}>{formatSystemTimestamp(createdAt)}</span>
                        </span>
                    </>
                )}
                {linkedTypeName && linkedEntityId && (
                    <>
                        <span style={{ color: '#475569' }}>•</span>
                        <span>
                            <span style={{ color: '#94a3b8', fontWeight: 600 }}>Linked To: </span>
                            <strong style={{ color: '#a78bfa', fontWeight: 600 }}>
                                {cleanLinkedType}{linkedTypeVer ? `:v${linkedTypeVer}` : ''} #{linkedEntityId}
                            </strong>
                        </span>
                    </>
                )}
                {updatedAt && (
                    <>
                        <span style={{ color: '#475569' }}>•</span>
                        <span>
                            <span style={{ color: '#94a3b8', fontWeight: 600 }}>LastUpdated: </span>
                            <span style={{ color: '#e2e8f0' }}>{formatSystemTimestamp(updatedAt)}</span>
                        </span>
                    </>
                )}
                {deact && (
                    <>
                        <span style={{ color: '#475569' }}>•</span>
                        <span>
                            <span style={{ color: '#ef4444', fontWeight: 600 }}>Deactivated: </span>
                            <span style={{ color: '#fca5a5' }}>{formatSystemTimestamp(deact)}</span>
                        </span>
                    </>
                )}
            </div>
        );
    };

    const renderInput = (field) => {
        const val = formData[field.key] ?? '';

        if (field.type === 'boolean') {
            return (
                <label style={{ display: 'inline-flex', alignItems: 'center', gap: '8px', cursor: 'pointer', marginTop: '6px' }}>
                    <input
                        type="checkbox"
                        checked={Boolean(val)}
                        onChange={e => handleFieldChange(field.key, e.target.checked)}
                        style={{ width: '16px', height: '16px', cursor: 'pointer' }}
                    />
                    <span style={{ fontSize: '13px', fontWeight: 600 }}>{val ? 'Enabled / Yes' : 'Disabled / No'}</span>
                </label>
            );
        }

        if (field.type === 'date') {
            let dateStr = '';
            if (val) {
                if (typeof val === 'string' && /^\d{4}-\d{2}-\d{2}/.test(val)) {
                    dateStr = val.slice(0, 10);
                } else {
                    try {
                        dateStr = new Date(val).toISOString().split('T')[0];
                    } catch (_) {
                        dateStr = String(val);
                    }
                }
            }
            return (
                <input
                    type="date"
                    className="form-control"
                    value={dateStr}
                    onChange={e => handleFieldChange(field.key, e.target.value)}
                    required={field.nullable === false}
                />
            );
        }

        if (field.type === 'currency' || field.type === 'number') {
            const stepVal = field.scale > 0 ? (1 / Math.pow(10, field.scale)).toString() : (field.type === 'currency' ? '0.01' : '1');
            return (
                <div style={{ position: 'relative', display: 'flex', alignItems: 'center' }}>
                    {field.type === 'currency' && (
                        <span style={{ position: 'absolute', left: '10px', color: 'var(--text-muted)', fontWeight: 600 }}>$</span>
                    )}
                    <input
                        type="number"
                        step={stepVal}
                        className="form-control"
                        style={{ paddingLeft: field.type === 'currency' ? '24px' : '12px' }}
                        value={val}
                        onChange={e => handleFieldChange(field.key, parseFloat(e.target.value) || 0)}
                        required={field.nullable === false}
                    />
                </div>
            );
        }

        if (field.type === 'status') {
            return (
                <input
                    type="text"
                    className="form-control"
                    maxLength={field.size > 0 ? field.size : undefined}
                    value={val}
                    onChange={e => handleFieldChange(field.key, e.target.value)}
                    style={{ fontWeight: 700 }}
                    required={field.nullable === false}
                />
            );
        }

        if (field.type === 'textarea') {
            return (
                <textarea
                    className="form-control"
                    rows={3}
                    maxLength={field.size > 0 ? field.size : undefined}
                    value={val}
                    onChange={e => handleFieldChange(field.key, e.target.value)}
                    style={{ resize: 'vertical' }}
                    required={field.nullable === false}
                />
            );
        }

        return (
            <input
                type={field.type === 'email' ? 'email' : 'text'}
                className="form-control"
                maxLength={field.size > 0 ? field.size : undefined}
                value={val}
                onChange={e => handleFieldChange(field.key, e.target.value)}
                required={field.nullable === false}
            />
        );
    };

    return (
        <div className="entity-card">
            {/* 1. Monospace Read-Only System Strip hugging top border */}
            <div className="entity-system-strip">
                {renderSystemStripElements()}
            </div>

            <div className="entity-card-body">

                {/* Notification Banner */}
                {message && (
                    <div style={{
                        padding: '0.75rem 1rem',
                        marginBottom: '1.25rem',
                        borderRadius: '6px',
                        fontSize: '0.85rem',
                        background: message.type === 'success' ? 'var(--success-bg, #f0fdf4)' : 'var(--danger-bg, #fef2f2)',
                        border: message.type === 'success' ? '1px solid var(--success-border, #86efac)' : '1px solid var(--danger-border, #fecaca)',
                        color: message.type === 'success' ? 'var(--success, #16a34a)' : 'var(--danger, #dc2626)',
                        fontWeight: 500
                    }}>
                        {message.type === 'success' ? '✅ ' : '❌ '}{message.text}
                    </div>
                )}

                {/* ServiceRequest Assignment & Routing Control Bar */}
                {isServiceRequestEntity && currentEntityId && (
                    <div style={{
                        display: 'flex',
                        alignItems: 'center',
                        justifyContent: 'space-between',
                        flexWrap: 'wrap',
                        gap: '12px',
                        padding: '0.75rem 1rem',
                        marginBottom: '1.25rem',
                        borderRadius: '8px',
                        background: 'var(--bg-secondary, #f8fafc)',
                        border: '1px solid var(--border-color, #e2e8f0)'
                    }}>
                        <div style={{ display: 'flex', alignItems: 'center', gap: '16px', flexWrap: 'wrap', fontSize: '0.82rem' }}>
                            <div>
                                <span style={{ color: 'var(--text-muted)', fontWeight: 600, marginRight: '6px' }}>👥 Assigned Group:</span>
                                {initialRecordRef.current?.AssignedGroup?.Id || record?.AssignedGroup?.Id ? (
                                    <strong style={{ color: 'var(--accent, #2563eb)' }}>
                                        {(initialRecordRef.current?.AssignedGroup?.Code || record?.AssignedGroup?.Code)
                                            ? `[${initialRecordRef.current?.AssignedGroup?.Code || record?.AssignedGroup?.Code}] ${initialRecordRef.current?.AssignedGroup?.Name || record?.AssignedGroup?.Name || ''}`
                                            : `Group #${initialRecordRef.current?.AssignedGroup?.Id || record?.AssignedGroup?.Id}`}
                                    </strong>
                                ) : (
                                    <span style={{ color: 'var(--text-muted)', fontStyle: 'italic' }}>Unassigned</span>
                                )}
                            </div>
                            <span style={{ color: 'var(--border-color, #cbd5e1)' }}>|</span>
                            <div>
                                <span style={{ color: 'var(--text-muted)', fontWeight: 600, marginRight: '6px' }}>👤 Assigned User:</span>
                                {initialRecordRef.current?.AssignedUser?.Id || record?.AssignedUser?.Id ? (
                                    <strong style={{ color: 'var(--text-primary)' }}>
                                        {initialRecordRef.current?.AssignedUser?.UserId || record?.AssignedUser?.UserId || `User #${initialRecordRef.current?.AssignedUser?.Id || record?.AssignedUser?.Id}`}
                                    </strong>
                                ) : (
                                    <span style={{ color: '#d97706', fontWeight: 600 }}>Queued for Assignment</span>
                                )}
                            </div>
                        </div>
                        <div style={{ display: 'flex', alignItems: 'center', gap: '8px' }}>
                            {getCurrentUser() && (
                                <button
                                    type="button"
                                    className="btn-secondary"
                                    disabled={reassigning}
                                    onClick={handleSelfAssignSR}
                                    style={{ fontSize: '0.78rem', padding: '5px 10px' }}
                                    title="Claim this service request for yourself"
                                >
                                    🙋 Assign to Me
                                </button>
                            )}
                            <button
                                type="button"
                                className="btn-primary"
                                disabled={reassigning}
                                onClick={handleOpenReassignModal}
                                style={{ fontSize: '0.78rem', padding: '5px 10px' }}
                                title="Route to another group or reassign user"
                            >
                                🔄 Reassign / Route
                            </button>
                        </div>
                    </div>
                )}

                {/* 2. Editable Business Fields Form */}
                {(() => {
                    const targetEntityKey = cleanTypeName || entityName;
                    const isNewRecord = !currentEntityId || currentEntityId === '0';
                    const canSaveEntity = canEntityAction(targetEntityKey, isNewRecord ? 'CREATE' : 'UPDATE');
                    const canCreateSR = canEntityAction(SERVICE_REQUEST, 'CREATE');
                    const schemaKeyPrefix = (qualifiedTypeName && qualifiedTypeName.includes('.'))
                        ? qualifiedTypeName.split('.')[0].replace(/model$/i, '') + '.' + qualifiedTypeName.split('.').pop()
                        : cleanTypeName;
                    return (
                        <form onSubmit={handleSave}>
                            <div className="entity-fields-grid">
                                {partition.businessFields.map(field => {
                                    const fieldLabel = resolveGridLabel(schemaKeyPrefix ? `${schemaKeyPrefix}.${field.key}` : field.key, field.key);
                                    return (
                                        <div
                                            key={field.key}
                                            className="form-group"
                                            style={{
                                                margin: 0,
                                                gridColumn: field.type === 'textarea' ? '1 / -1' : 'auto'
                                            }}
                                        >
                                            <label style={{ fontSize: 'var(--font-size-sm, 0.75rem)', fontWeight: 600, color: 'var(--text-secondary)', display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
                                                <span>
                                                    {fieldLabel}
                                                    {field.nullable === false && <span style={{ color: '#ef4444', marginLeft: '4px' }}>*</span>}
                                                </span>
                                                {field.goType && (
                                                    <span style={{ fontSize: 'var(--font-size-xs, 0.6875rem)', color: 'var(--text-muted)', fontFamily: 'Consolas, Monaco, monospace', fontWeight: 400 }}>
                                                        {field.goType}{field.size > 0 ? `(${field.size})` : ''}
                                                    </span>
                                                )}
                                            </label>
                                            {renderInput(field)}
                                        </div>
                                    );
                                })}
                            </div>

                            {/* Form Action Controls */}
                            <div className="entity-form-actions">
                                {canSaveEntity && (
                                    <button
                                        type="submit"
                                        className="btn"
                                        disabled={saving || !dirty}
                                        style={{
                                            maxWidth: '180px',
                                            opacity: (!dirty || saving) ? 0.6 : 1,
                                            cursor: (!dirty || saving) ? 'not-allowed' : 'pointer',
                                            display: 'flex',
                                            alignItems: 'center',
                                            justifyContent: 'center',
                                            gap: '6px'
                                        }}
                                    >
                                        <span>💾</span>
                                        <span>{saving ? 'Saving...' : 'Save Changes'}</span>
                                    </button>
                                )}
                                {canSaveEntity && dirty && (
                                    <button
                                        type="button"
                                        onClick={handleReset}
                                        className="btn-secondary"
                                    >
                                        Discard
                                    </button>
                                )}

                                {/* Right-aligned Entity Action: Raise Service Request & User Bulk Transfer */}
                                <div style={{ marginLeft: 'auto', display: 'flex', alignItems: 'center', gap: '8px' }}>
                                    {isUserEntity && currentEntityId && canEntityAction(SERVICE_REQUEST, 'UPDATE') && (
                                        <button
                                            type="button"
                                            onClick={() => {
                                                setTransferForm({ toUserId: '', groupId: '', reason: '' });
                                                setShowTransferModal(true);
                                            }}
                                            className="btn-secondary"
                                            title="Bulk transfer all open service requests assigned to this user"
                                        >
                                            <span>📤</span>
                                            <span>Transfer Open Requests</span>
                                        </button>
                                    )}
                                    {attachedRequests.length > 0 && (
                                        <span className="badge-counter">
                                            <span>🔔</span>
                                            <span>{attachedRequests.length} Open Request{attachedRequests.length > 1 ? 's' : ''}</span>
                                        </span>
                                    )}
                                    {canCreateSR && (
                                        <button
                                            type="button"
                                            onClick={() => setShowRaiseModal(true)}
                                            disabled={!currentEntityId || currentEntityId === '0'}
                                            className="btn-primary"
                                            title={(!currentEntityId || currentEntityId === '0') ? 'Save record first to raise requests' : 'Raise service request for this entity'}
                                        >
                                            <span>🎫</span>
                                            <span>Raise Request</span>
                                        </button>
                                    )}
                                </div>
                            </div>
                        </form>
                    );
                })()}

                {/* 3. Inline Navigable Relations Section */}
                <InlineRelationsView
                    relations={computedRelations}
                    entity={cleanTypeName}
                    targetTypeName={qualifiedTypeName}
                    targetTypeVersion={entityTypeVersion}
                    entityId={currentEntityId}
                    module={module || getCachedTableSchema(entityName)?.module}
                    mnemonic={mnemonic}
                    parentPath={`/api/${mnemonic}/s/${module || getCachedTableSchema(entityName)?.module}/${(entityName || cleanTypeName || 'entity').toLowerCase()}/${currentEntityId}`}
                    onOpenChild={handleOpenChild}
                    onRaiseRequest={() => setShowRaiseModal(true)}
                    onAttachmentAdded={() => loadAttachedData()}
                />
            </div>

            {/* 4. Raise Service Request Modal */}
            {showRaiseModal && (
                <div className="modal-overlay">
                    <div className="responsive-modal-card">
                        <div className="modal-header">
                            <div style={{ display: 'flex', alignItems: 'center', gap: '8px' }}>
                                <span style={{ fontSize: '1.2rem' }}>🎫</span>
                                <h3 style={{ margin: 0, fontSize: '1.05rem', fontWeight: 700 }}>Raise Service Request</h3>
                            </div>
                            <button
                                type="button"
                                onClick={() => setShowRaiseModal(false)}
                                className="modal-close-btn"
                                aria-label="Close dialog"
                            >
                                ✕
                            </button>
                        </div>

                        <form onSubmit={async (e) => {
                            e.preventDefault();
                            setRaisingSR(true);

                            const curId = getEntityId(record) || getEntityId(partition.systemInfo) || record.Id || record.id || '';
                            const rawType = record.TypeName || entityName || '';
                            const cleanType = rawType.includes('.') ? rawType.split('.').pop() : rawType;

                            try {
                                const srPayload = {
                                    RequestNumber: `SR-${Date.now().toString().slice(-6)}`,
                                    Title: srForm.title.trim(),
                                    Description: srForm.description.trim(),
                                    Kind: srForm.kind,
                                    Status: 'OPEN',
                                    Priority: srForm.priority,
                                    Severity: srForm.severity,
                                    OpeningDate: new Date().toISOString(),
                                    EntityTypeName: qualifiedTypeName,
                                    EntityTypeVersion: entityTypeVersion,
                                    EntityId: curId ? parseInt(curId, 10) : undefined,
                                    AssignedGroup: srForm.groupId ? { Id: parseInt(srForm.groupId, 10) } : undefined,
                                    TypeName: getLinkedToSpec(SERVICE_REQUEST).typeName,
                                    TypeVersion: getLinkedToSpec(SERVICE_REQUEST).typeVersion
                                };

                                const srSpec = getLinkedToSpec(SERVICE_REQUEST);
                                const resp = await fetch(`/api/${mnemonic}/s/${srSpec.module}/${srSpec.targetEntity}`, {
                                    method: 'POST',
                                    headers: { 'Content-Type': 'application/json' },
                                    credentials: 'include',
                                    body: JSON.stringify(srPayload)
                                });

                                if (!resp.ok) {
                                    const errTxt = await resp.text();
                                    throw new Error(`Failed to raise service request: ${errTxt}`);
                                }

                                const createdData = await resp.json();
                                const createdSR = Array.isArray(createdData) ? createdData[0] : (createdData.records ? createdData.records[0] : (createdData.Records ? createdData.Records[0] : createdData));
                                const srId = createdSR?.Id || createdSR?.id;

                                // If file attachment was provided, upload descriptor via parent SR path, then upload binary content
                                if (srForm.file && srId) {
                                    const attSpec = getLinkedToSpec(ATTACHMENT);
                                    const mimeType = getFileMimeType(srForm.file);
                                    const attResp = await fetch(`/api/${mnemonic}/s/${srSpec.module}/${srSpec.targetEntity}/${srId}/att`, {
                                        method: 'POST',
                                        headers: { 'Content-Type': 'application/json' },
                                        credentials: 'include',
                                        body: JSON.stringify({
                                            TypeName: attSpec.typeName,
                                            TypeVersion: attSpec.typeVersion,
                                            Name: srForm.file.name,
                                            MimeType: mimeType,
                                            Size: srForm.file.size
                                        })
                                    });
                                    if (attResp.ok) {
                                        const attData = await attResp.json();
                                        const createdAtt = Array.isArray(attData) ? attData[0] : (attData.records ? attData.records[0] : (attData.Records ? attData.Records[0] : attData));
                                        const attId = createdAtt?.Id || createdAtt?.id;
                                        if (attId) {
                                            await fetch(`/api/${mnemonic}/s/${attSpec.module}/attachment/${attId}/content`, {
                                                method: 'POST',
                                                headers: { 'Content-Type': mimeType },
                                                credentials: 'include',
                                                body: srForm.file
                                            });
                                        }
                                    }
                                }

                                setShowRaiseModal(false);
                                setSrForm({
                                    title: '',
                                    kind: 'REQUEST',
                                    priority: 'P3',
                                    severity: 'MEDIUM',
                                    groupId: '',
                                    description: '',
                                    file: null
                                });

                                setMessage({
                                    type: 'success',
                                    text: `Service Request ${createdSR.RequestNumber || srId} created successfully for ${cleanType} #${curId}!`
                                });

                                await loadAttachedData();
                            } catch (err) {
                                alert(`Failed to raise request: ${err.message}`);
                            } finally {
                                setRaisingSR(false);
                            }
                        }} style={{ padding: '1.25rem' }}>
                            <div style={{ marginBottom: '1rem' }}>
                                <label style={{ fontSize: 'var(--font-size-xs, 0.6875rem)', fontWeight: 700, color: 'var(--text-muted)', textTransform: 'uppercase' }}>
                                    Attached Target Entity
                                </label>
                                <div style={{
                                    marginTop: '4px',
                                    padding: '6px 12px',
                                    borderRadius: '6px',
                                    background: 'var(--bg-secondary, #f1f5f9)',
                                    border: '1px solid var(--border-color, #cbd5e1)',
                                    fontFamily: 'monospace',
                                    fontSize: 'var(--font-size-sm, 0.75rem)',
                                    fontWeight: 600,
                                    color: 'var(--accent, #1d4ed8)',
                                    display: 'flex',
                                    alignItems: 'center',
                                    gap: '6px'
                                }}>
                                    <span>🔗</span>
                                    <span>{cleanTypeName} #{currentEntityId}</span>
                                </div>
                            </div>

                            <div style={{ marginBottom: '1rem' }}>
                                <label style={{ fontSize: 'var(--font-size-sm, 0.75rem)', fontWeight: 600, display: 'block', marginBottom: '4px' }}>
                                    Title <span style={{ color: '#ef4444' }}>*</span>
                                </label>
                                <input
                                    type="text"
                                    className="form-control"
                                    required
                                    value={srForm.title}
                                    onChange={e => setSrForm(p => ({ ...p, title: e.target.value }))}
                                    placeholder="Brief summary of request or issue..."
                                />
                            </div>

                            <div className="modal-grid-3">
                                <div>
                                    <label style={{ fontSize: 'var(--font-size-sm, 0.75rem)', fontWeight: 600, display: 'block', marginBottom: '4px' }}>Kind</label>
                                    <select
                                        className="form-control"
                                        value={srForm.kind}
                                        onChange={e => setSrForm(p => ({ ...p, kind: e.target.value }))}
                                    >
                                        <option value="REQUEST">Request</option>
                                        <option value="INCIDENT">Incident</option>
                                        <option value="TASK">Task</option>
                                        <option value="CHANGE">Change</option>
                                    </select>
                                </div>
                                <div>
                                    <label style={{ fontSize: 'var(--font-size-sm, 0.75rem)', fontWeight: 600, display: 'block', marginBottom: '4px' }}>Priority</label>
                                    <select
                                        className="form-control"
                                        value={srForm.priority}
                                        onChange={e => setSrForm(p => ({ ...p, priority: e.target.value }))}
                                    >
                                        <option value="P1">P1 - Urgent</option>
                                        <option value="P2">P2 - High</option>
                                        <option value="P3">P3 - Medium</option>
                                        <option value="P4">P4 - Low</option>
                                    </select>
                                </div>
                                <div>
                                    <label style={{ fontSize: 'var(--font-size-sm, 0.75rem)', fontWeight: 600, display: 'block', marginBottom: '4px' }}>Severity</label>
                                    <select
                                        className="form-control"
                                        value={srForm.severity}
                                        onChange={e => setSrForm(p => ({ ...p, severity: e.target.value }))}
                                    >
                                        <option value="CRITICAL">Critical</option>
                                        <option value="HIGH">High</option>
                                        <option value="MEDIUM">Medium</option>
                                        <option value="LOW">Low</option>
                                    </select>
                                </div>
                            </div>

                            <div style={{ marginBottom: '1rem' }}>
                                <label style={{ fontSize: 'var(--font-size-sm, 0.75rem)', fontWeight: 600, display: 'block', marginBottom: '4px' }}>
                                    👥 Target Group (Routing & Triage)
                                </label>
                                <select
                                    className="form-control"
                                    value={srForm.groupId}
                                    onChange={e => setSrForm(p => ({ ...p, groupId: e.target.value }))}
                                >
                                    <option value="">✨ Auto-Triage via AI (Recommended)</option>
                                    {availableGroups.map(g => (
                                        <option key={g.Id || g.id} value={g.Id || g.id}>
                                            [{g.Code}] {g.Name} ({g.AssignmentStrategy || 'SELF_ASSIGN'})
                                        </option>
                                    ))}
                                </select>
                            </div>

                            <div style={{ marginBottom: '1rem' }}>
                                <label style={{ fontSize: 'var(--font-size-sm, 0.75rem)', fontWeight: 600, display: 'block', marginBottom: '4px' }}>Description</label>
                                <textarea
                                    className="form-control"
                                    rows={3}
                                    value={srForm.description}
                                    onChange={e => setSrForm(p => ({ ...p, description: e.target.value }))}
                                    placeholder="Detailed background or steps to reproduce..."
                                />
                            </div>

                            {canEntityAction(ATTACHMENT, 'CREATE') && (
                                <div style={{ marginBottom: '1.25rem' }}>
                                    <label style={{ fontSize: 'var(--font-size-sm, 0.75rem)', fontWeight: 600, display: 'block', marginBottom: '4px' }}>
                                        📎 Optional File Attachment
                                    </label>
                                    <input
                                        type="file"
                                        className="form-control"
                                        onChange={e => setSrForm(p => ({ ...p, file: e.target.files?.[0] || null }))}
                                    />
                                </div>
                            )}

                            <div className="modal-footer">
                                <button
                                    type="button"
                                    onClick={() => setShowRaiseModal(false)}
                                    disabled={raisingSR}
                                    className="btn-secondary"
                                >
                                    Cancel
                                </button>
                                <button
                                    type="submit"
                                    className="btn-primary"
                                    disabled={raisingSR || !srForm.title.trim()}
                                >
                                    {raisingSR ? 'Raising Request...' : 'Submit Request'}
                                </button>
                            </div>
                        </form>
                    </div>
                </div>
            )}

            {/* 5. Reassign / Route Service Request Modal */}
            {showReassignModal && (
                <div className="modal-overlay">
                    <div className="responsive-modal-card">
                        <div className="modal-header">
                            <div style={{ display: 'flex', alignItems: 'center', gap: '8px' }}>
                                <span style={{ fontSize: '1.2rem' }}>🔄</span>
                                <h3 style={{ margin: 0, fontSize: '1.05rem', fontWeight: 700 }}>Reassign / Route Service Request</h3>
                            </div>
                            <button
                                type="button"
                                onClick={() => setShowReassignModal(false)}
                                className="modal-close-btn"
                                aria-label="Close dialog"
                            >
                                ✕
                            </button>
                        </div>

                        <form onSubmit={async (e) => {
                            e.preventDefault();
                            setReassigning(true);
                            try {
                                const srSpec = getLinkedToSpec(SERVICE_REQUEST);
                                const payload = {
                                    Id: parseInt(currentEntityId, 10),
                                    AssignedGroup: reassignForm.groupId ? { Id: parseInt(reassignForm.groupId, 10) } : null,
                                    AssignedUser: reassignForm.userId ? { Id: parseInt(reassignForm.userId, 10) } : null
                                };
                                const resp = await fetch(`/api/${mnemonic}/s/${srSpec.module}/${srSpec.targetEntity}/${currentEntityId}`, {
                                    method: 'POST',
                                    headers: { 'Content-Type': 'application/json', 'Accept': 'application/json' },
                                    credentials: 'include',
                                    body: JSON.stringify(payload)
                                });
                                if (!resp.ok) {
                                    let errMsg = `Reassignment failed (${resp.status})`;
                                    try {
                                        const ej = await resp.json();
                                        if (ej?.error) errMsg = ej.error;
                                    } catch (_) {}
                                    throw new Error(errMsg);
                                }
                                const freshResp = await fetch(`/api/${mnemonic}/s/${srSpec.module}/${srSpec.targetEntity}/${currentEntityId}`, {
                                    headers: { 'Accept': 'application/json', 'Cache-Control': 'no-cache' },
                                    credentials: 'include'
                                });
                                const updated = freshResp.ok ? await freshResp.json() : await resp.json();
                                initialRecordRef.current = updated;
                                const p = partitionEntityRecord(updated, entityName);
                                setPartition(p);
                                const refreshedForm = {};
                                p.businessFields.forEach(f => { refreshedForm[f.key] = f.value ?? ''; });
                                setFormData(refreshedForm);
                                setShowReassignModal(false);
                                setMessage({ type: 'success', text: 'Service Request routing & assignment updated.' });
                                onSaveSuccess && onSaveSuccess(updated);
                            } catch (err) {
                                alert(err.message);
                            } finally {
                                setReassigning(false);
                            }
                        }} style={{ padding: '1.25rem' }}>
                            <div style={{ marginBottom: '1rem' }}>
                                <label style={{ fontSize: 'var(--font-size-sm, 0.75rem)', fontWeight: 600, display: 'block', marginBottom: '4px' }}>
                                    👥 Assigned Group
                                </label>
                                <select
                                    className="form-control"
                                    value={reassignForm.groupId}
                                    onChange={e => {
                                        const newGid = e.target.value;
                                        setReassignForm({ groupId: newGid, userId: '' });
                                        loadMembersForGroup(newGid);
                                    }}
                                >
                                    <option value="">-- Unassigned Group --</option>
                                    {availableGroups.map(g => (
                                        <option key={g.Id || g.id} value={g.Id || g.id}>
                                            [{g.Code}] {g.Name} ({g.AssignmentStrategy || 'SELF_ASSIGN'})
                                        </option>
                                    ))}
                                </select>
                            </div>

                            <div style={{ marginBottom: '1.25rem' }}>
                                <label style={{ fontSize: 'var(--font-size-sm, 0.75rem)', fontWeight: 600, display: 'block', marginBottom: '4px' }}>
                                    👤 Assigned User (within Group)
                                </label>
                                <select
                                    className="form-control"
                                    value={reassignForm.userId}
                                    onChange={e => setReassignForm(p => ({ ...p, userId: e.target.value }))}
                                >
                                    <option value="">-- Release to Group Queue / Apply Group Strategy --</option>
                                    {(reassignForm.groupId ? groupMembers : availableUsers).map(u => (
                                        <option key={u.Id || u.id} value={u.Id || u.id}>
                                            {u.UserId} — {u.FirstName} {u.LastName}
                                        </option>
                                    ))}
                                </select>
                            </div>

                            <div className="modal-footer">
                                <button
                                    type="button"
                                    onClick={() => setShowReassignModal(false)}
                                    disabled={reassigning}
                                    className="btn-secondary"
                                >
                                    Cancel
                                </button>
                                <button
                                    type="submit"
                                    className="btn-primary"
                                    disabled={reassigning}
                                >
                                    {reassigning ? 'Updating...' : 'Apply Assignment'}
                                </button>
                            </div>
                        </form>
                    </div>
                </div>
            )}

            {/* 6. Bulk Transfer User's Open Service Requests Modal */}
            {showTransferModal && (
                <div className="modal-overlay">
                    <div className="responsive-modal-card">
                        <div className="modal-header">
                            <div style={{ display: 'flex', alignItems: 'center', gap: '8px' }}>
                                <span style={{ fontSize: '1.2rem' }}>📤</span>
                                <h3 style={{ margin: 0, fontSize: '1.05rem', fontWeight: 700 }}>
                                    Transfer Open Requests ({record.UserId || `#${currentEntityId}`})
                                </h3>
                            </div>
                            <button
                                type="button"
                                onClick={() => setShowTransferModal(false)}
                                className="modal-close-btn"
                                aria-label="Close dialog"
                            >
                                ✕
                            </button>
                        </div>

                        <form onSubmit={async (e) => {
                            e.preventDefault();
                            setTransferring(true);
                            try {
                                const payload = {
                                    from_user_id: record.UserId || String(currentEntityId),
                                    to_user_id: transferForm.toUserId.trim(),
                                    user_group_id: transferForm.groupId ? parseInt(transferForm.groupId, 10) : 0,
                                    reason: transferForm.reason.trim()
                                };
                                const resp = await fetch(`/api/${mnemonic}/s/core/sr/transfer`, {
                                    method: 'POST',
                                    headers: { 'Content-Type': 'application/json', 'Accept': 'application/json' },
                                    credentials: 'include',
                                    body: JSON.stringify(payload)
                                });
                                if (!resp.ok) {
                                    let errMsg = `Transfer failed (${resp.status})`;
                                    try {
                                        const ej = await resp.json();
                                        if (ej?.error) errMsg = ej.error;
                                    } catch (_) {}
                                    throw new Error(errMsg);
                                }
                                const resData = await resp.json();
                                setShowTransferModal(false);
                                setMessage({
                                    type: 'success',
                                    text: `Transferred ${resData.transferred_count ?? 0} open service request(s) from ${record.UserId || currentEntityId}.`
                                });
                            } catch (err) {
                                alert(err.message);
                            } finally {
                                setTransferring(false);
                            }
                        }} style={{ padding: '1.25rem' }}>
                            <div style={{ marginBottom: '1rem' }}>
                                <label style={{ fontSize: 'var(--font-size-sm, 0.75rem)', fontWeight: 600, display: 'block', marginBottom: '4px' }}>
                                    Target Assignee
                                </label>
                                <select
                                    className="form-control"
                                    value={transferForm.toUserId}
                                    onChange={e => setTransferForm(p => ({ ...p, toUserId: e.target.value }))}
                                >
                                    <option value="">-- Release to Group Queue / Auto-Redistribute by Group Strategy --</option>
                                    {availableUsers
                                        .filter(u => String(u.UserId || '') !== String(record.UserId || ''))
                                        .map(u => (
                                            <option key={u.Id || u.id} value={u.UserId}>
                                                {u.UserId} — {u.FirstName} {u.LastName}
                                            </option>
                                        ))}
                                </select>
                            </div>

                            <div style={{ marginBottom: '1rem' }}>
                                <label style={{ fontSize: 'var(--font-size-sm, 0.75rem)', fontWeight: 600, display: 'block', marginBottom: '4px' }}>
                                    Filter by Group (Optional)
                                </label>
                                <select
                                    className="form-control"
                                    value={transferForm.groupId}
                                    onChange={e => setTransferForm(p => ({ ...p, groupId: e.target.value }))}
                                >
                                    <option value="">All Groups</option>
                                    {availableGroups.map(g => (
                                        <option key={g.Id || g.id} value={g.Id || g.id}>
                                            [{g.Code}] {g.Name}
                                        </option>
                                    ))}
                                </select>
                            </div>

                            <div style={{ marginBottom: '1.25rem' }}>
                                <label style={{ fontSize: 'var(--font-size-sm, 0.75rem)', fontWeight: 600, display: 'block', marginBottom: '4px' }}>
                                    Reason for Transfer
                                </label>
                                <input
                                    type="text"
                                    className="form-control"
                                    value={transferForm.reason}
                                    onChange={e => setTransferForm(p => ({ ...p, reason: e.target.value }))}
                                    placeholder="e.g. Employee departure, PTO coverage, workload rebalance..."
                                />
                            </div>

                            <div className="modal-footer">
                                <button
                                    type="button"
                                    onClick={() => setShowTransferModal(false)}
                                    disabled={transferring}
                                    className="btn-secondary"
                                >
                                    Cancel
                                </button>
                                <button
                                    type="submit"
                                    className="btn-primary"
                                    disabled={transferring}
                                >
                                    {transferring ? 'Transferring...' : 'Transfer Open Requests'}
                                </button>
                            </div>
                        </form>
                    </div>
                </div>
            )}
        </div>
    );
}
