const fmtDate = (v) => (typeof v === 'string' && v.length >= 10 ? v.slice(0, 10) : v || '');
const fmtDateTime = (v) => (typeof v === 'string' && v.length >= 19 ? v.slice(0, 19).replace('T', ' ') : v || '—');
const fmtRef = (obj, field) => (obj && typeof obj === 'object' ? (obj[field] ?? obj.Id ?? '') : '');

export const LOOKUP_CONFIGS = {
  User: {
    entityType: 'User',
    searchFields: ['FirstName', 'LastName', 'Email', 'UserId'],
    projection: ['Id', 'UserId', 'FirstName', 'LastName', 'Email'],
    effectiveDated: true,
    placeholderKey: 'picker.userPlaceholder',
    formatLabel: (r) => {
      if (!r) return '';
      const name = `${r.FirstName || ''} ${r.LastName || ''}`.trim();
      if (name && r.UserId) return `${name} (${r.UserId})`;
      return name || r.UserId || `#${r.Id}`;
    },
    formatSub: (r) => r?.Email || ''
  },
  Role: {
    entityType: 'Role',
    searchFields: ['Name', 'Code', 'Description'],
    projection: ['Id', 'Code', 'Name', 'Category'],
    effectiveDated: true,
    placeholderKey: 'picker.rolePlaceholder',
    formatLabel: (r) => {
      if (!r) return '';
      if (r.Name && r.Code && r.Name !== r.Code) return `${r.Name} (${r.Code})`;
      return r.Name || r.Code || `#${r.Id}`;
    },
    formatSub: (r) => r?.Category || ''
  },
  ScopeGroup: {
    entityType: 'ScopeGroup',
    searchFields: ['Name', 'Code', 'States', 'Branches', 'Facilities'],
    projection: ['Id', 'Kind', 'Code', 'Name', 'States', 'Branches', 'Facilities'],
    effectiveDated: true,
    placeholderKey: 'picker.scopePlaceholder',
    formatLabel: (r) => {
      if (!r) return '';
      if (r.Name && r.Code) return `${r.Name} (${r.Code})`;
      return r.Name || r.Code || `#${r.Id}`;
    },
    formatSub: (r) => [r?.Kind, r?.States || r?.Branches || r?.Facilities].filter(Boolean).join(' · ')
  }
};

export const ADMIN_ENTITIES = [
  {
    key: 'users',
    labelKey: 'entities.users',
    path: 'u',
    depth: 1,
    allowPasswordSet: true,
    passwordTargetType: 'user',
    allowRoleAssignments: true,
    columns: [
      { key: 'Id', labelKey: 'fields.id' },
      { key: 'UserId', labelKey: 'fields.userId' },
      { key: 'FirstName', labelKey: 'fields.firstName' },
      { key: 'LastName', labelKey: 'fields.lastName' },
      { key: 'Email', labelKey: 'fields.email' },
      { key: 'Since', labelKey: 'fields.since', render: (r) => fmtDate(r.Since) },
      { key: 'Till', labelKey: 'fields.till', render: (r) => fmtDate(r.Till) }
    ],
    fields: [
      { name: 'UserId', labelKey: 'fields.userId', required: true },
      { name: 'Email', labelKey: 'fields.email', required: true },
      { name: 'FirstName', labelKey: 'fields.firstName', required: true },
      { name: 'LastName', labelKey: 'fields.lastName', required: true },
      { name: 'Sex', labelKey: 'fields.sex', type: 'select', options: ['', 'M', 'F', 'T'] },
      { name: 'PrimaryPhone', labelKey: 'fields.primaryPhone' },
      { name: 'Since', labelKey: 'fields.since', type: 'date' },
      { name: 'Till', labelKey: 'fields.till', type: 'date' }
    ]
  },
  {
    key: 'roles',
    labelKey: 'entities.roles',
    path: 'r',
    depth: 0,
    allowUserAssignments: true,
    columns: [
      { key: 'Id', labelKey: 'fields.id' },
      { key: 'Category', labelKey: 'fields.category' },
      { key: 'Code', labelKey: 'fields.code' },
      { key: 'Name', labelKey: 'fields.name' },
      { key: 'Description', labelKey: 'fields.description' }
    ],
    fields: [
      { name: 'Category', labelKey: 'fields.category', required: true, placeholder: 'SYSTEM' },
      { name: 'Code', labelKey: 'fields.code', required: true, placeholder: 'MANAGER' },
      { name: 'Name', labelKey: 'fields.name', required: true },
      { name: 'Description', labelKey: 'fields.description' },
      { name: 'Since', labelKey: 'fields.since', type: 'date' },
      { name: 'Till', labelKey: 'fields.till', type: 'date' }
    ]
  },
  {
    key: 'scopegroups',
    labelKey: 'entities.scopegroups',
    path: 'sg',
    depth: 1,
    columns: [
      { key: 'Id', labelKey: 'fields.id' },
      { key: 'Kind', labelKey: 'fields.kind' },
      { key: 'Code', labelKey: 'fields.code' },
      { key: 'Name', labelKey: 'fields.name' },
      { key: 'States', labelKey: 'fields.states' },
      { key: 'Branches', labelKey: 'fields.branches' },
      { key: 'Facilities', labelKey: 'fields.facilities' }
    ],
    fields: [
      { name: 'Kind', labelKey: 'fields.kind', required: true, placeholder: 'REGION' },
      { name: 'Code', labelKey: 'fields.code', required: true, placeholder: 'SOUTH' },
      { name: 'Name', labelKey: 'fields.name', required: true },
      { name: 'ParentId', labelKey: 'fields.parentScopeOptional', type: 'rel_search', relField: 'Parent', lookup: 'ScopeGroup' },
      { name: 'States', labelKey: 'fields.statesCsv' },
      { name: 'Cities', labelKey: 'fields.citiesCsv' },
      { name: 'Branches', labelKey: 'fields.branchesCsv' },
      { name: 'Facilities', labelKey: 'fields.facilitiesCsv' },
      { name: 'Since', labelKey: 'fields.since', type: 'date' },
      { name: 'Till', labelKey: 'fields.till', type: 'date' }
    ]
  },
  {
    key: 'ura',
    labelKey: 'entities.ura',
    path: 'ura',
    depth: 1,
    columns: [
      { key: 'Id', labelKey: 'fields.id' },
      { key: 'User', labelKey: 'fields.user', render: (r) => fmtRef(r.User, 'UserId') },
      { key: 'Role', labelKey: 'fields.role', render: (r) => fmtRef(r.Role, 'Code') },
      { key: 'ScopeGroup', labelKey: 'fields.scope', render: (r) => fmtRef(r.ScopeGroup, 'Code') },
      { key: 'ScopeMode', labelKey: 'fields.mode' },
      { key: 'Since', labelKey: 'fields.since', render: (r) => fmtDate(r.Since) },
      { key: 'Till', labelKey: 'fields.till', render: (r) => fmtDate(r.Till) }
    ],
    fields: [
      { name: 'UserIdRef', labelKey: 'fields.user', type: 'rel_search', relField: 'User', lookup: 'User', excludeAdmin: true, required: true },
      { name: 'RoleIdRef', labelKey: 'fields.role', type: 'rel_search', relField: 'Role', lookup: 'Role', required: true },
      { name: 'ScopeGroupIdRef', labelKey: 'fields.scopeGroupOptional', type: 'rel_search', relField: 'ScopeGroup', lookup: 'ScopeGroup' },
      { name: 'ScopeMode', labelKey: 'fields.scopeMode', type: 'select', options: ['ANY', 'OPS', 'PARTY'] },
      { name: 'States', labelKey: 'fields.statesOverrideCsv' },
      { name: 'Branches', labelKey: 'fields.branchesOverrideCsv' },
      { name: 'Facilities', labelKey: 'fields.facilitiesOverrideCsv' },
      { name: 'Since', labelKey: 'fields.since', type: 'date', required: true },
      { name: 'Till', labelKey: 'fields.till', type: 'date' }
    ]
  },
  {
    key: 'usergroups',
    labelKey: 'entities.usergroups',
    path: 'ug',
    depth: 1,
    allowMembers: true,
    columns: [
      { key: 'Id', labelKey: 'fields.id' },
      { key: 'Code', labelKey: 'fields.code' },
      { key: 'Name', labelKey: 'fields.name' },
      { key: 'AssignmentStrategy', labelKey: 'fields.strategy' },
      { key: 'Manager', labelKey: 'fields.manager', render: (r) => fmtRef(r.Manager, 'UserId') },
      { key: 'Users', labelKey: 'fields.members', render: (r) => (Array.isArray(r.Users) ? r.Users.length : 0) }
    ],
    fields: [
      { name: 'Code', labelKey: 'fields.code', required: true },
      { name: 'Name', labelKey: 'fields.name', required: true },
      { name: 'Description', labelKey: 'fields.description', required: true },
      { name: 'AssignmentStrategy', labelKey: 'fields.strategy', type: 'select', options: ['SELF_ASSIGN', 'RANDOM'], required: true },
      { name: 'ManagerIdRef', labelKey: 'fields.managerOptional', type: 'rel_search', relField: 'Manager', lookup: 'User', excludeAdmin: true },
      { name: 'Since', labelKey: 'fields.since', type: 'date' },
      { name: 'Till', labelKey: 'fields.till', type: 'date' }
    ]
  },
  {
    key: 'selfcareusers',
    labelKey: 'entities.selfcareusers',
    path: 'scu',
    depth: 1,
    allowPasswordSet: true,
    alwaysRequireInitPassword: true,
    passwordTargetType: 'self_care_user',
    passwordLabelField: 'LoginId',
    columns: [
      { key: 'Id', labelKey: 'fields.id' },
      { key: 'LoginId', labelKey: 'fields.loginId' },
      { key: 'FirstName', labelKey: 'fields.firstName' },
      { key: 'LastName', labelKey: 'fields.lastName' },
      { key: 'Email', labelKey: 'fields.email' },
      { key: 'RootModule', labelKey: 'fields.rootModule' },
      { key: 'RootEntity', labelKey: 'fields.rootEntity' },
      { key: 'RootEntityId', labelKey: 'fields.rootEntityId' },
      { key: 'VerifiedVia', labelKey: 'fields.verifiedVia' }
    ],
    fields: [
      { name: 'LoginId', labelKey: 'fields.loginId', required: true },
      { name: 'FirstName', labelKey: 'fields.firstName', required: true },
      { name: 'LastName', labelKey: 'fields.lastName', required: true },
      { name: 'Email', labelKey: 'fields.email', required: true },
      { name: 'Phone', labelKey: 'fields.phone' },
      { name: 'RootModule', labelKey: 'fields.rootModule', required: true, placeholder: 'hcpayer' },
      { name: 'RootEntity', labelKey: 'fields.rootEntity', required: true, placeholder: 'Subscriber' },
      { name: 'RootEntityId', labelKey: 'fields.rootEntityId', type: 'number', required: true },
      { name: 'VerifiedVia', labelKey: 'fields.verifiedVia', type: 'select', options: ['ADMIN_PROVISIONED', 'SELF_REG_MATCH'] },
      { name: 'Since', labelKey: 'fields.since', type: 'date' },
      { name: 'Till', labelKey: 'fields.till', type: 'date' }
    ]
  },
  {
    key: 'refdata',
    labelKey: 'entities.refdata',
    path: 'ref',
    depth: 0,
    columns: [
      { key: 'Id', labelKey: 'fields.id' },
      { key: 'Category', labelKey: 'fields.category' },
      { key: 'Code', labelKey: 'fields.code' },
      { key: 'Label', labelKey: 'fields.label' },
      { key: 'DisplaySeq', labelKey: 'fields.seq' }
    ],
    fields: [
      { name: 'Category', labelKey: 'fields.category', required: true },
      { name: 'Code', labelKey: 'fields.code', required: true },
      { name: 'Label', labelKey: 'fields.label', required: true },
      { name: 'DisplaySeq', labelKey: 'fields.displaySeq', type: 'number' },
      { name: 'ColorCode', labelKey: 'fields.colorCode' }
    ]
  },
  {
    key: 'categories',
    labelKey: 'entities.categories',
    path: 'cat',
    depth: 0,
    columns: [
      { key: 'Id', labelKey: 'fields.id' },
      { key: 'Code', labelKey: 'fields.code' },
      { key: 'Name', labelKey: 'fields.name' },
      { key: 'Description', labelKey: 'fields.description' },
      { key: 'DisplaySeq', labelKey: 'fields.seq' }
    ],
    fields: [
      { name: 'Code', labelKey: 'fields.code', required: true },
      { name: 'Name', labelKey: 'fields.name', required: true },
      { name: 'Description', labelKey: 'fields.description' },
      { name: 'DisplaySeq', labelKey: 'fields.displaySeq', type: 'number' }
    ]
  },
  {
    key: 'batchruns',
    labelKey: 'entities.batchruns',
    section: 'operations',
    module: 'batch',
    path: 'br',
    depth: 0,
    readOnly: true,
    statusFilterOptions: ['RUNNING', 'COMPLETED', 'PARTIAL', 'FAILED', 'INTERRUPTED'],
    columns: [
      { key: 'Id', labelKey: 'fields.id' },
      { key: 'ExecutionId', labelKey: 'fields.executionId' },
      { key: 'TargetModule', labelKey: 'fields.module' },
      { key: 'FileName', labelKey: 'fields.file' },
      { key: 'Status', labelKey: 'fields.status', isStatusBadge: true },
      { key: 'TotalRecords', labelKey: 'fields.records' },
      { key: 'SuccessCount', labelKey: 'fields.ok' },
      { key: 'FailCount', labelKey: 'fields.failed' },
      { key: 'StartedAt', labelKey: 'fields.startedUtc', render: (r) => fmtDateTime(r.StartedAt) },
      { key: 'EndedAt', labelKey: 'fields.endedUtc', render: (r) => fmtDateTime(r.EndedAt) }
    ],
    detailFields: [
      { key: 'Id', labelKey: 'fields.id' },
      { key: 'ExecutionId', labelKey: 'fields.executionId', mono: true },
      { key: 'TargetModule', labelKey: 'fields.targetModule' },
      { key: 'Status', labelKey: 'fields.status', isStatusBadge: true },
      { key: 'FileName', labelKey: 'fields.fileName', mono: true },
      { key: 'FilePath', labelKey: 'fields.filePath', mono: true, fullWidth: true },
      { key: 'FileHash', labelKey: 'fields.fileHash', mono: true, fullWidth: true },
      { key: 'TotalLines', labelKey: 'fields.totalLines' },
      { key: 'TotalRecords', labelKey: 'fields.totalRecords' },
      { key: 'SuccessCount', labelKey: 'fields.successCount' },
      { key: 'FailCount', labelKey: 'fields.failCount' },
      { key: 'StartedAt', labelKey: 'fields.startedAtUtc', render: (r) => fmtDateTime(r.StartedAt) },
      { key: 'EndedAt', labelKey: 'fields.endedAtUtc', render: (r) => fmtDateTime(r.EndedAt) },
      { key: 'ErrorFilePath', labelKey: 'fields.errorFilePath', mono: true, fullWidth: true },
      { key: 'Summary', labelKey: 'fields.summary', fullWidth: true }
    ],
    fields: []
  }
];
