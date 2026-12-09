/**
 * Metadata introspection and type inference engine for domain entities.
 * Automatically identifies system-controlled fields, business editable attributes,
 * and relation collections without hardcoding.
 */

// Canonical system capabilities constant across all domain entities (Creatable, Updatable, Deletable, Effective, Tenant, Polymorphic)
// Strictly PascalCase over the wire. Initialized with defaults, dynamically synced from backend _system metadata.
let CREATABLE_FIELDS = new Set(['Id', 'TypeName', 'TypeVersion', 'CreatedAt', 'CreatedBy', 'Version']);
let UPDATABLE_FIELDS = new Set(['LastUpdatedAt', 'LastUpdatedBy']);
let DELETABLE_FIELDS = new Set(['DeactivatedOn', 'Active']);
let EFFECTIVE_FIELDS = new Set(['Since', 'Till']);
let TENANT_FIELDS = new Set(['Tenant', 'TenantId']);
let POLYMORPHIC_FIELDS = new Set(['EntityTypeName', 'EntityTypeVersion', 'EntityId']);

let AUDIT_FIELDS = new Set([
    'TypeName', 'TypeVersion', 'CreatedAt', 'CreatedBy', 'Version',
    'LastUpdatedAt', 'LastUpdatedBy', 'Tenant', 'TenantId'
]);

let CANONICAL_SYSTEM_KEYS = new Set([
    ...CREATABLE_FIELDS,
    ...UPDATABLE_FIELDS,
    ...DELETABLE_FIELDS,
    ...EFFECTIVE_FIELDS,
    ...TENANT_FIELDS,
    ...POLYMORPHIC_FIELDS
]);

export function initSystemFieldsFromSchema(systemMeta) {
    if (!systemMeta || typeof systemMeta !== 'object') return;
    if (Array.isArray(systemMeta.Creatable)) {
        CREATABLE_FIELDS = new Set(systemMeta.Creatable);
    }
    if (Array.isArray(systemMeta.Updatable)) {
        UPDATABLE_FIELDS = new Set(systemMeta.Updatable);
    }
    if (Array.isArray(systemMeta.Deletable)) {
        DELETABLE_FIELDS = new Set(systemMeta.Deletable);
    }
    if (Array.isArray(systemMeta.Effective)) {
        EFFECTIVE_FIELDS = new Set(systemMeta.Effective);
    }
    if (Array.isArray(systemMeta.Tenant)) {
        TENANT_FIELDS = new Set(systemMeta.Tenant);
    }
    if (Array.isArray(systemMeta.Polymorphic)) {
        POLYMORPHIC_FIELDS = new Set(systemMeta.Polymorphic);
    }

    AUDIT_FIELDS = new Set([
        ...Array.from(CREATABLE_FIELDS).filter(f => f.toLowerCase() !== 'id'),
        ...UPDATABLE_FIELDS,
        ...TENANT_FIELDS
    ]);

    CANONICAL_SYSTEM_KEYS = new Set([
        ...CREATABLE_FIELDS,
        ...UPDATABLE_FIELDS,
        ...DELETABLE_FIELDS,
        ...EFFECTIVE_FIELDS,
        ...TENANT_FIELDS,
        ...POLYMORPHIC_FIELDS
    ]);
}

export function isTenantField(key) {
    if (!key) return false;
    const attr = key.includes('.') ? key.split('.').pop() : key;
    return TENANT_FIELDS.has(attr);
}

export function isDeletableField(key) {
    if (!key) return false;
    const attr = key.includes('.') ? key.split('.').pop() : key;
    return DELETABLE_FIELDS.has(attr);
}

export function isAuditField(key) {
    if (!key) return false;
    const attr = key.includes('.') ? key.split('.').pop() : key;
    return isTenantField(attr) || AUDIT_FIELDS.has(attr);
}

export function isPolymorphicField(key) {
    if (!key) return false;
    const attr = key.includes('.') ? key.split('.').pop() : key;
    return POLYMORPHIC_FIELDS.has(attr);
}

export function isGridExcludedField(key) {
    if (!key) return true;
    const attr = key.includes('.') ? key.split('.').pop() : key;
    return isAuditField(attr) || isTenantField(attr) || isDeletableField(attr) || isPolymorphicField(attr);
}

export function getFileMimeType(file) {
    return file?.type || 'application/octet-stream';
}

/**
 * Checks whether a domain record is currently deactivated according to Deletable schema fields.
 */
export function isRecordDeactivated(row) {
    if (!row || typeof row !== 'object') return false;
    for (const f of DELETABLE_FIELDS) {
        const val = getNestedOrFlatValue(row, f);
        if (f.toLowerCase() === 'active') {
            if (val === false || val === 0 || val === 'false') return true;
        } else {
            if (val !== null && val !== undefined && val !== '') return true;
        }
    }
    return false;
}

/**
 * Retrieves the deactivation timestamp from a domain record using Deletable schema fields.
 */
export function getRecordDeactivatedOn(row) {
    if (!row || typeof row !== 'object') return null;
    for (const f of DELETABLE_FIELDS) {
        if (f.toLowerCase() !== 'active') {
            const val = getNestedOrFlatValue(row, f);
            if (val !== null && val !== undefined && val !== '') return val;
        }
    }
    return null;
}

/**
 * Resolves flat, dot-nested, or snake/cased field values from row objects.
 */
export function getNestedOrFlatValue(row, path) {
    if (!row || !path) return undefined;
    if (row[path] !== undefined && row[path] !== null) return row[path];

    const pathLower = path.toLowerCase();
    for (const [k, v] of Object.entries(row)) {
        if (k.toLowerCase() === pathLower && v !== undefined && v !== null) {
            return v;
        }
    }

    if (path.includes('.')) {
        const parts = path.split('.');
        let current = row;
        for (const p of parts) {
            if (!current || typeof current !== 'object') return undefined;
            const pLower = p.toLowerCase();
            const matchedKey = Object.keys(current).find(k => k.toLowerCase() === pLower);
            current = matchedKey ? current[matchedKey] : undefined;
        }
        if (current !== undefined && current !== null) return current;
    }

    const underscoreKey = path.replace('.', '_').toLowerCase();
    for (const [k, v] of Object.entries(row)) {
        if (k.toLowerCase() === underscoreKey && v !== undefined && v !== null) {
            return v;
        }
    }

    return undefined;
}

/**
 * Prioritizes grid columns dynamically using schema metadata:
 * 1. Primary ID (Id / *.id)
 * 2. DisplaySpec business identifiers (tableSchema.display_fields or code/number candidates)
 * 3. HasReadOnlyVirtual fields (tableSchema.virtualFields)
 * 4. Primary descriptive fields (Name, Title, etc.)
 * 5. Other business scalar attributes
 */
export function prioritizeGridColumns(columns = [], tableSchema = null) {
    if (!columns || columns.length === 0) return [];

    const displayFields = new Set(
        (tableSchema?.display_fields || []).map(f => f.toLowerCase())
    );

    const virtualFields = new Set(
        (tableSchema?.virtualFields || tableSchema?.VirtualFields || []).map(vf =>
            `${vf.relationName}.${vf.sourceField}`.toLowerCase()
        )
    );

    return [...columns].sort((a, b) => {
        const aLower = a.toLowerCase();
        const bLower = b.toLowerCase();

        const getScore = (col, lower) => {
            if (lower === 'id' || lower.endsWith('.id')) return 10;
            if (displayFields.has(lower)) return 20;
            if (virtualFields.has(lower)) return 30;
            if (/(?:num|number|code|ref)$/i.test(lower)) return 40;
            if (/(?:name|title|subject|summary)$/i.test(lower)) return 50;
            return 100;
        };

        const scoreA = getScore(a, aLower);
        const scoreB = getScore(b, bLower);
        if (scoreA !== scoreB) return scoreA - scoreB;
        return a.localeCompare(b);
    });
}

let inMemorySchema = null;
let schemaPromise = null;

/**
 * Clears the cached tenant schema (must be called on login/logout so RBAC changes apply cleanly).
 */
export function clearTenantSchemaCache() {
    inMemorySchema = null;
    schemaPromise = null;
}

/**
 * Checks whether the active user has permission to perform `action` (READ/CREATE/UPDATE/DELETE) on `entityName`.
 * When RBAC is in audit mode (or before schema loads), tables do not carry `actions` and this defaults to true.
 */
export function canEntityAction(entityName, action = 'READ') {
    if (!inMemorySchema || !entityName) return true;
    let rbacEnforced = false;
    for (const key of Object.keys(inMemorySchema)) {
        if (key.startsWith('_')) continue;
        if (Array.isArray(inMemorySchema[key]?.actions)) {
            rbacEnforced = true;
            break;
        }
    }
    if (!rbacEnforced) return true;

    const tbl = getCachedTableSchema(entityName);
    if (!tbl || !Array.isArray(tbl.actions)) {
        return false;
    }
    const target = String(action || 'READ').toUpperCase();
    return tbl.actions.some(a => String(a).toUpperCase() === target);
}

/**
 * Loads entire tenant schema once into React session memory.
 */
export async function loadTenantSchema(mnemonic) {
    if (!mnemonic) return {};
    if (inMemorySchema) return inMemorySchema;
    if (schemaPromise) return schemaPromise;

    schemaPromise = (async () => {
        try {
            const resp = await fetch(`/api/${mnemonic}/s/agent/da/schema`, {
                headers: { 'Accept': 'application/json' },
                credentials: 'include'
            });
            if (resp.ok) {
                const data = await resp.json();
                inMemorySchema = data || {};
                if (inMemorySchema._system) {
                    initSystemFieldsFromSchema(inMemorySchema._system);
                }
                return inMemorySchema;
            }
        } catch (e) {
            console.warn('Failed to load tenant schema:', e);
        }
        return inMemorySchema || {};
    })();

    return schemaPromise;
}

export const ATTACHMENT = 'Attachment';
export const SERVICE_REQUEST = 'ServiceRequest';

/**
 * Returns cached table schema by qualified TypeName (e.g. 'hcpayermodel.Subscriber'),
 * simple name ('Subscriber'), or table name ('subscribers').
 */
export function getCachedTableSchema(name) {
    if (!inMemorySchema || !name) return null;
    if (inMemorySchema[name]) return inMemorySchema[name];
    if (inMemorySchema[name.toLowerCase()]) return inMemorySchema[name.toLowerCase()];

    // Normalize: strip separators and lowercase (e.g. 'servicerequest' matches 'ServiceRequest', 'service_requests')
    const norm = String(name).toLowerCase().replace(/[._-]/g, '');
    for (const key of Object.keys(inMemorySchema)) {
        if (key.startsWith('_')) continue;
        const keyNorm = key.toLowerCase().replace(/[._-]/g, '');
        if (keyNorm === norm) {
            return inMemorySchema[key];
        }
        const simpleName = key.includes('.') ? key.split('.').pop() : key;
        if (simpleName.toLowerCase().replace(/[._-]/g, '') === norm) {
            return inMemorySchema[key];
        }
    }
    return null;
}

/**
 * Resolves a 4-part relation i18n key (`schema.Parent.Rel.Field`) to the target entity's
 * canonical 3-part key (`targetSchema.TargetType.Field`) via cached schema relation metadata.
 */
export function resolveTargetGridI18nKey(i18nKey) {
    if (!inMemorySchema || !i18nKey || typeof i18nKey !== 'string') return '';
    const parts = i18nKey.split('.');
    if (parts.length !== 4) return '';
    const [schemaName, parentName, relName, fieldName] = parts;
    if (!parentName || !relName || !fieldName) return '';

    const parentTable =
        getCachedTableSchema(`${schemaName}model.${parentName}`) ||
        getCachedTableSchema(parentName);
    if (!parentTable || !Array.isArray(parentTable.relations)) return '';

    const rel = parentTable.relations.find(
        r => String(r?.fieldName || '').toLowerCase() === relName.toLowerCase()
    );
    if (!rel || !rel.targetTypeName) return '';

    const targetSimple = rel.targetTypeName.includes('.')
        ? rel.targetTypeName.split('.').pop()
        : rel.targetTypeName;
    const targetTable =
        getCachedTableSchema(rel.targetTypeName) ||
        getCachedTableSchema(targetSimple);
    const targetSchema = targetTable?.module || schemaName;
    if (!targetSchema || !targetSimple) return '';

    return `${targetSchema}.${targetSimple}.${fieldName}`;
}

/**
 * Returns the metadata specification for a LinkedTo entity (e.g. TypeName, TypeVersion, Module)
 * introspected dynamically from _schema._linked_to, removing hardcoded references.
 */
export function getLinkedToSpec(targetName = ATTACHMENT) {
    if (inMemorySchema?._linked_to?.[targetName]) {
        return inMemorySchema._linked_to[targetName];
    }
    const tbl = getCachedTableSchema(targetName);
    if (tbl && tbl.typeName && tbl.module) {
        return {
            typeName: tbl.typeName,
            typeVersion: tbl.typeVersion || 1,
            module: tbl.module,
            targetEntity: (tbl.tableName || targetName).toLowerCase()
        };
    }
    throw new Error(`Schema metadata missing: LinkedTo entity "${targetName}" is not registered in active schema.`);
}

/**
 * Lightweight sprintf supporting standard C/Go format specifiers (%s, %d, %i, %f, %v)
 */
export function sprintf(format, ...args) {
    if (!format || typeof format !== 'string') return '';
    let i = 0;
    return format.replace(/%([%sdifv])/g, (match, specifier) => {
        if (specifier === '%') return '%';
        if (i >= args.length) return match;
        const arg = args[i++];
        switch (specifier) {
            case 's':
            case 'v':
                return String(arg ?? '');
            case 'd':
            case 'i':
                return String(parseInt(arg, 10) || 0);
            case 'f':
                return String(parseFloat(arg) || 0);
            default:
                return String(arg ?? '');
        }
    });
}

/**
 * Determines whether a field is system-controlled (read-only metadata or foreign key pointer).
 */
export function isSystemControlled(key) {
    if (!key) return false;
    const col = key.includes('.') ? key.split('.').pop() : key;
    if (CANONICAL_SYSTEM_KEYS.has(col) || isPolymorphicField(col)) return true;
    return col.startsWith('_') || col.endsWith('_id') || (col.length > 2 && col.endsWith('Id'));
}

/**
 * Extracts entity or projection primary identifier.
 * Safely distinguishes primary keys (*.id) from foreign keys (*.subscriber_id, tenant_id).
 */
export function getEntityId(record, targetEntity = '') {
    if (!record || typeof record !== 'object') return '';

    // 1. Single Entity CRUD: record.Id or record.id (Creatable / EntityType)
    if (record.Id !== undefined && record.Id !== null) return String(record.Id);
    if (record.id !== undefined && record.id !== null) return String(record.id);

    // 2. Cross-table projection (/library): match target entity primary key (e.g. 'dependent.id')
    if (targetEntity) {
        const entLower = targetEntity.toLowerCase();
        for (const [key, val] of Object.entries(record)) {
            if (val === null || val === undefined) continue;
            const parts = key.split('.');
            if (parts.length === 2 && parts[0].toLowerCase() === entLower && (parts[1] === 'id' || parts[1] === 'Id')) {
                return String(val);
            }
        }
    }

    // 3. Fallback for /library projections: pick table-qualified primary key (*.id), never foreign keys (*_id)
    for (const [key, val] of Object.entries(record)) {
        if (val === null || val === undefined) continue;
        const col = key.includes('.') ? key.split('.').pop() : key;
        if (col === 'id' || col === 'Id') {
            return String(val);
        }
    }

    return '';
}

/**
 * Derives presentation title and summary for ANY domain entity or /library cross-table projection.
 * Dynamically prioritizes human-readable attributes without hardcoding PascalCase domain models.
 */
export function deriveRecordPresentation(record, defaultType = 'Record') {
    if (!record || typeof record !== 'object') {
        return { id: '', entity: defaultType.toLowerCase(), title: defaultType, desc: '', raw: record };
    }

    const rawType = record.TypeName || record.type_name || defaultType || 'Record';
    const type = rawType.includes('.') ? rawType.split('.').pop() : rawType;
    const id = getEntityId(record, type);

    // Extract non-system, scalar business or projection fields
    const businessFields = Object.entries(record).filter(([k, v]) => {
        if (isSystemControlled(k)) return false;
        if (v === null || v === undefined) return false;
        if (typeof v === 'object') return false;
        return typeof v === 'string' || typeof v === 'number' || typeof v === 'boolean';
    });

    const nameCandidates = businessFields.filter(([k]) => /name|title|subject|summary|description|desc/i.test(k));
    const codeCandidates = businessFields.filter(([k]) => /number|no|code|ref|num/i.test(k));

    let primaryLabel = '';
    if (nameCandidates.length > 0) {
        primaryLabel = nameCandidates.slice(0, 2).map(([, v]) => String(v)).join(' ').trim();
    } else if (codeCandidates.length > 0) {
        primaryLabel = String(codeCandidates[0][1]);
    } else if (businessFields.length > 0) {
        primaryLabel = String(businessFields[0][1]);
    }

    const cleanTypeName = formatFieldLabel(type);
    let title = '';

    // Introspect HasDisplaySpec from cached table schema
    const tableSchema = getCachedTableSchema(rawType) || getCachedTableSchema(type);
    if (tableSchema && Array.isArray(tableSchema.display_fields) && tableSchema.display_fields.length > 0) {
        try {
            const rawVals = tableSchema.display_fields.map(f => {
                const val = record[f] ?? record[f.toLowerCase()] ?? record[f.charAt(0).toLowerCase() + f.slice(1)];
                return val !== undefined && val !== null ? String(val).trim() : '';
            });

            if (rawVals.some(v => v !== '')) {
                if (tableSchema.display_format) {
                    const formatted = sprintf(tableSchema.display_format, ...rawVals).trim();
                    if (formatted) {
                        title = `${cleanTypeName} #${id || '1'} — ${formatted}`;
                    }
                } else {
                    const joined = rawVals.filter(Boolean).join(' ');
                    if (joined) {
                        title = `${cleanTypeName} #${id || '1'} — ${joined}`;
                    }
                }
            }
        } catch (_) {
            // Failover cleanly to ${cleanTypeName} #${id}
            title = `${cleanTypeName} #${id || '1'}`;
        }
    }

    if (!title) {
        title = primaryLabel
            ? `${cleanTypeName} #${id || '1'} — ${primaryLabel}`
            : `${cleanTypeName} #${id || '1'}`;
    }

    const descEntries = businessFields
        .filter(([k]) => !nameCandidates.some(([nk]) => nk === k) && !codeCandidates.some(([ck]) => ck === k))
        .slice(0, 3);
    const desc = descEntries.map(([k, v]) => `${formatFieldLabel(k)}: ${v}`).join(' • ');

    return {
        id: id || '1',
        entity: type.toLowerCase(),
        title,
        desc,
        raw: record
    };
}

/**
 * Converts PascalCase or snake_case into human-readable Title Case (omitting package prefix)
 */
export function formatFieldLabel(key) {
    if (!key) return '';
    let cleanKey = key.includes('.') ? key.split('.').pop() : key;
    cleanKey = cleanKey.replace(/^(?:root|Root)_/i, '');
    return cleanKey
        .replace(/([A-Z])/g, ' $1')
        .replace(/_/g, ' ')
        .trim()
        .replace(/^./, str => str.toUpperCase());
}

/**
 * Determines the rendering data type for an editable business field.
 */
export function inferFieldType(key, value) {
    const lower = key.toLowerCase();

    if (typeof value === 'boolean' || lower.startsWith('is') || lower.startsWith('has')) {
        return 'boolean';
    }

    if (
        lower.includes('amount') ||
        lower.includes('balance') ||
        lower.includes('deductible') ||
        lower.includes('price') ||
        lower.includes('fee') ||
        lower.includes('cost') ||
        lower.includes('coinsurance')
    ) {
        return 'currency';
    }

    if (
        lower.includes('date') ||
        lower.includes('dob') ||
        lower.endsWith('_at') ||
        lower.endsWith('time') ||
        (typeof value === 'string' && /^\d{4}-\d{2}-\d{2}(T|\b)/.test(value))
    ) {
        return 'date';
    }

    if (lower === 'status' || lower === 'priority' || lower === 'state') {
        return 'status';
    }

    if (lower.includes('email')) {
        return 'email';
    }

    if (typeof value === 'number') {
        return 'number';
    }

    if (
        lower.includes('desc') ||
        lower.includes('note') ||
        lower.includes('comment') ||
        (typeof value === 'string' && value.length > 80)
    ) {
        return 'textarea';
    }

    return 'text';
}

/**
 * Partitions a domain record object into:
 * 1. systemInfo: Key-value map of system-controlled attributes
 * 2. businessFields: Array of { key, label, value, type, ... }
 * 3. relations: Array of { key, label, count, records, relType } (including 0-count relations)
 */
export function partitionEntityRecord(record, entityName = '') {
    if (!record || typeof record !== 'object') {
        return { systemInfo: {}, businessFields: [], relations: [] };
    }

    const systemInfo = {};
    const businessFields = [];
    const relations = [];

    const rawType = record.TypeName || record.type_name || entityName || 'Record';
    const cleanType = rawType.includes('.') ? rawType.split('.').pop() : rawType;
    systemInfo['Type'] = formatFieldLabel(cleanType);

    const tableSchema = getCachedTableSchema(rawType) || getCachedTableSchema(cleanType);

    if (tableSchema) {
        const columnMap = new Map();
        (tableSchema.columns || []).forEach(c => {
            columnMap.set(c.fieldName, c);
            columnMap.set(c.columnName, c);
        });

        const definedRelations = tableSchema.relations || [];
        const relationFieldNames = new Set(definedRelations.map(r => r.fieldName));

        // 1. Process scalar properties in record
        for (const [key, val] of Object.entries(record)) {
            if (key.startsWith('_')) continue;

            // Omit system-level Tenant from relations
            if (key.toLowerCase() === 'tenant' || key.toLowerCase() === 'tenantid') {
                systemInfo[key] = val && typeof val === 'object' ? (val.Mnemonic || val.Id || '') : val;
                continue;
            }

            if (isSystemControlled(key)) {
                systemInfo[key] = val;
                continue;
            }

            // If this is a defined relation on the table schema, do not treat as business field
            if (relationFieldNames.has(key)) {
                continue;
            }

            // Exclude arrays and nested objects
            if (Array.isArray(val) || (val && typeof val === 'object' && !(val instanceof Date))) {
                continue;
            }

            const colDef = columnMap.get(key);
            let inferred = inferFieldType(key, val);
            if (colDef && colDef.goType) {
                const gt = colDef.goType.toLowerCase();
                if (gt.includes('time') || gt.includes('date')) {
                    inferred = 'date';
                } else if (gt.includes('bool')) {
                    inferred = 'boolean';
                } else if (gt.includes('float') || gt.includes('decimal')) {
                    inferred = (colDef.scale > 0 || /amount|balance|price|fee|cost|coinsurance|deductible/i.test(key)) ? 'currency' : 'number';
                } else if (gt.includes('int') || gt.includes('uint')) {
                    inferred = 'number';
                } else if (gt.includes('string')) {
                    inferred = (colDef.size > 120 || (colDef.size === 0 && (key.includes('desc') || key.includes('note') || key.includes('comment'))))
                        ? 'textarea'
                        : (/email/i.test(key) ? 'email' : 'text');
                }
            }

            businessFields.push({
                key,
                label: formatFieldLabel(key),
                value: val,
                type: inferred,
                goType: colDef?.goType || '',
                size: colDef?.size || 0,
                precision: colDef?.precision || 0,
                scale: colDef?.scale || 0,
                nullable: colDef ? colDef.nullable : true,
                default: colDef?.default || '',
                comment: colDef?.comment || ''
            });
        }

        // 2. Add ALL defined relations from schema (even with 0 count!)
        definedRelations.forEach(rel => {
            if (rel.fieldName.toLowerCase() === 'tenant') return; // Skip tenant system relation
            const val = record[rel.fieldName];
            let records = [];
            if (Array.isArray(val)) {
                records = val;
            } else if (val && typeof val === 'object' && !(val instanceof Date)) {
                records = [val];
            }
            relations.push({
                key: rel.fieldName,
                label: formatFieldLabel(rel.fieldName),
                count: records.length,
                records,
                relType: rel.relType || 'has_many',
                targetTypeName: rel.targetTypeName || rel.fieldName
            });
        });

        return { systemInfo, businessFields, relations };
    }

    // Fallback when schema is not yet cached:
    for (const [key, val] of Object.entries(record)) {
        if (key.startsWith('_')) continue;
        if (key.toLowerCase() === 'tenant' || key.toLowerCase() === 'tenantid') {
            systemInfo[key] = val && typeof val === 'object' ? (val.Mnemonic || val.Id || '') : val;
            continue;
        }

        if (Array.isArray(val)) {
            relations.push({
                key,
                label: formatFieldLabel(key),
                count: val.length,
                records: val,
                relType: 'has_many'
            });
        } else if (val && typeof val === 'object' && !(val instanceof Date)) {
            if (getEntityId(val) || Object.keys(val).length > 0) {
                relations.push({
                    key,
                    label: formatFieldLabel(key),
                    count: 1,
                    records: [val],
                    relType: 'belongs_to'
                });
            }
        } else if (isSystemControlled(key)) {
            systemInfo[key] = val;
        } else {
            businessFields.push({
                key,
                label: formatFieldLabel(key),
                value: val,
                type: inferFieldType(key, val)
            });
        }
    }

    return { systemInfo, businessFields, relations };
}

/**
 * Fetches schema attributes and navigable relations from session memory or backend.
 */
export async function fetchEntitySchema(mnemonic, module, entity) {
    if (!mnemonic || !entity) return null;
    const cached = getCachedTableSchema(entity);
    if (cached) return cached;
    const schema = await loadTenantSchema(mnemonic);
    return schema[entity] || schema[entity.toLowerCase()] || null;
}

/**
 * Checks whether an entity type supports deletion by inspecting table schema metadata.
 * Dynamically checks the schema isDeletable property or the presence of an Active column.
 */
export function isEntityDeletable(entityOrTypeName) {
    if (!entityOrTypeName) return false;
    const schema = getCachedTableSchema(entityOrTypeName);
    if (!schema) return true; // If schema is not loaded yet, default to allowing action to trigger
    if (schema.isDeletable !== undefined) return schema.isDeletable;
    if (Array.isArray(schema.columns)) {
        return schema.columns.some(c => c.fieldName === 'Active' || c.columnName === 'active');
    }
    return false;
}
