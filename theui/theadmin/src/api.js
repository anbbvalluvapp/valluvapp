let sessionCallbacks = {};

export function setAdminSessionCallbacks(cbs) {
  sessionCallbacks = cbs || {};
}

export function getTenantFromPath() {
  if (typeof window === 'undefined') return '';
  const m = window.location.pathname.match(/^\/([^/]+)\/theadmin(?:\/|$)/i);
  if (m && m[1]) return decodeURIComponent(m[1]).toLowerCase();
  const qp = new URLSearchParams(window.location.search).get('tenant');
  return qp ? qp.trim().toLowerCase() : '';
}

async function parseError(resp, fallback) {
  let msg = fallback;
  let code = '';
  try {
    const j = await resp.json();
    if (j?.error) msg = j.error;
    if (j?.code) code = j.code;
  } catch (_) {}
  const err = new Error(msg);
  err.status = resp.status;
  if (code) err.code = code;
  return err;
}

function inspectHeaders(resp, skipUnauth = false) {
  if (!resp) return;
  if (resp.status === 401 && !skipUnauth) {
    sessionCallbacks.onUnauthorized?.();
    return;
  }
  const ttlStr = resp.headers?.get('X-Session-TTL');
  if (ttlStr) {
    const ttl = parseInt(ttlStr, 10);
    if (!Number.isNaN(ttl) && ttl > 0) {
      sessionCallbacks.onRenew?.(ttl);
    }
  }
}

export async function adminLogin(mnemonic, userId, password) {
  const resp = await fetch(`/api/${encodeURIComponent(mnemonic)}/admin/creds`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', Accept: 'application/json' },
    credentials: 'include',
    body: JSON.stringify({ mnemonic, userId: userId.trim(), password })
  });
  if (!resp.ok) {
    throw await parseError(resp, `Admin login failed (${resp.status})`);
  }
  inspectHeaders(resp, true);
  const data = await resp.json();
  const ttlHeader = resp.headers.get('X-Session-TTL');
  return {
    user: data.user,
    loginSessionId: data.loginSessionId,
    ttl: ttlHeader ? parseInt(ttlHeader, 10) : (data.ttl || 900)
  };
}

export async function adminChangePassword(mnemonic, userId, currentPassword, newPassword) {
  const resp = await fetch(`/api/${encodeURIComponent(mnemonic)}/admin/creds/change-password`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', Accept: 'application/json' },
    credentials: 'include',
    body: JSON.stringify({ mnemonic, userId: userId.trim(), currentPassword, newPassword })
  });
  if (!resp.ok) {
    throw await parseError(resp, `Password update failed (${resp.status})`);
  }
  return resp.json().catch(() => ({ status: 'ok' }));
}

export async function adminSetAccountPassword(mnemonic, { targetType, id, newPassword, since, till }) {
  const body = { targetType, id, newPassword };
  if (since) body.since = since;
  if (till) body.till = till;
  const resp = await fetch(`/api/${encodeURIComponent(mnemonic)}/admin/set-password`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', Accept: 'application/json' },
    credentials: 'include',
    body: JSON.stringify(body)
  });
  inspectHeaders(resp);
  if (!resp.ok) {
    throw await parseError(resp, `Failed to set password (${resp.status})`);
  }
  return resp.json().catch(() => ({ status: 'ok' }));
}

export async function adminLogout(mnemonic) {
  if (!mnemonic) return;
  try {
    await fetch(`/api/${encodeURIComponent(mnemonic)}/admin/logout`, {
      method: 'POST',
      credentials: 'include'
    });
  } catch (_) {}
}

export async function adminGetInfo(mnemonic) {
  const resp = await fetch(`/api/${encodeURIComponent(mnemonic)}/admin/info`, {
    method: 'GET',
    headers: { Accept: 'application/json' },
    credentials: 'include'
  });
  inspectHeaders(resp);
  if (!resp.ok) throw await parseError(resp, 'Failed to load tenant info');
  return resp.json();
}

export async function adminGetTenantEntities(mnemonic) {
  const resp = await fetch(`/api/${encodeURIComponent(mnemonic)}/admin/i/entities`, {
    method: 'GET',
    headers: { Accept: 'application/json' },
    credentials: 'include'
  });
  inspectHeaders(resp);
  if (!resp.ok) throw await parseError(resp, 'Failed to load module entities');
  return resp.json();
}

export async function adminModuleRequest(mnemonic, moduleName, path, options = {}) {
  const clean = path.replace(/^\/+/, '');
  const mod = (moduleName || 'core').trim();
  const headers = { Accept: 'application/json', ...(options.headers || {}) };
  let body = options.body;
  if (body && typeof body === 'object') {
    headers['Content-Type'] = 'application/json';
    body = JSON.stringify(body);
  }
  const resp = await fetch(`/api/${encodeURIComponent(mnemonic)}/admin/s/${encodeURIComponent(mod)}/${clean}`, {
    method: options.method || 'GET',
    headers,
    body,
    credentials: 'include'
  });
  inspectHeaders(resp);
  if (!resp.ok) {
    throw await parseError(resp, `Request failed (${resp.status})`);
  }
  const text = await resp.text();
  return text ? JSON.parse(text) : null;
}

export async function adminCoreRequest(mnemonic, path, options = {}) {
  return adminModuleRequest(mnemonic, 'core', path, options);
}

export function extractRecords(payload) {
  if (!payload) return [];
  if (Array.isArray(payload)) return payload;
  if (Array.isArray(payload.records)) return payload.records;
  if (Array.isArray(payload.Records)) return payload.Records;
  if (payload.data) return extractRecords(payload.data);
  return typeof payload === 'object' ? [payload] : [];
}

export async function adminSearchActiveEntities(mnemonic, {
  entityType,
  searchFields,
  projection,
  query,
  excludeAdmin = false,
  effectiveDated = true,
  limit = 20
}) {
  const q = (query || '').trim();
  if (q.length < 3) return [];
  const pattern = `%${q}%`;
  const andClauses = [
    {
      or: searchFields.map((field) => ({ field, op: 'ilike', value: pattern }))
    }
  ];
  if (effectiveDated) {
    const today = new Date().toISOString().slice(0, 10);
    andClauses.push({
      or: [
        { field: 'Since', op: 'is_null' },
        { field: 'Since', op: 'lte', value: today }
      ]
    });
    andClauses.push({
      or: [
        { field: 'Till', op: 'is_null' },
        { field: 'Till', op: 'gte', value: today }
      ]
    });
  }
  if (excludeAdmin && mnemonic) {
    andClauses.push({ field: 'UserId', op: 'ne', value: mnemonic });
  }
  const data = await adminCoreRequest(mnemonic, 'library', {
    method: 'POST',
    body: {
      root: {
        type: entityType,
        projection,
        where: { and: andClauses }
      },
      limit,
      page: 1,
      page_size: limit
    }
  });
  return extractRecords(data);
}
