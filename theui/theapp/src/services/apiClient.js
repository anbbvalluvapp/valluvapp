/**
 * Centralized REST API Client
 * Enforces the required URL pattern for all backend server interactions:
 * - Auth:   POST /api/:mnemonic/creds
 * - CRUD:   GET|POST|DELETE /api/:mnemonic/s/:module/<path>
 * - Info:   GET /api/:mnemonic/i/:module/<path>
 * Automatically attaches credentials: 'include' to transmit the auth_token HttpOnly cookie.
 */

import { getTenantMnemonic } from './tenant.js';

let sessionCallbacks = {};
let currentUser = null;

export function getCurrentUser() {
    return currentUser;
}

export function setSessionCallbacks(callbacks) {
    sessionCallbacks = callbacks || {};
}

// Declarative cache of module -> long-running paths discovered dynamically from server metadata
let knownLongRunningPaths = {
    agent: ['da', 'aa']
};

export function setLongRunningPaths(pathsMap) {
    if (pathsMap && typeof pathsMap === 'object') {
        knownLongRunningPaths = { ...knownLongRunningPaths, ...pathsMap };
    }
}

export function isLongRunningPath(module, subpath = '') {
    if (!module) return false;
    const list = knownLongRunningPaths[module.toLowerCase()];
    if (!list || !Array.isArray(list)) return false;
    const clean = subpath.toLowerCase().replace(/^\/+|\/+$/g, '');
    return list.some(p => {
        const pClean = p.toLowerCase().replace(/^\/+|\/+$/g, '');
        return clean === pClean || clean.startsWith(pClean + '/');
    });
}

export function handleResponseHeaders(resp) {
    if (!resp) return;
    if (resp.status === 401) {
        sessionCallbacks.onUnauthorized?.();
        return;
    }
    const ttlStr = resp.headers?.get('X-Session-TTL');
    if (ttlStr) {
        const ttl = parseInt(ttlStr, 10);
        if (!isNaN(ttl) && ttl > 0) {
            sessionCallbacks.onRenew?.(ttl);
        }
    }
}

// Global fetch interceptor to guarantee any API response across all components
// (Jeeboombaa queries, tool executions, projections, forms)
// immediately triggers session renewals (X-Session-TTL) or 401 reauth modal.
if (typeof window !== 'undefined' && window.fetch && !window.__apiClientFetchWrapped) {
    window.__apiClientFetchWrapped = true;
    const originalFetch = window.fetch;
    window.fetch = async function(...args) {
        const resp = await originalFetch.apply(this, args);
        try {
            const reqUrl = typeof args[0] === 'string' ? args[0] : (args[0]?.url || '');
            if (!reqUrl.includes('/creds') && !reqUrl.includes('/auth/')) {
                handleResponseHeaders(resp);
            }
        } catch (_) {}
        return resp;
    };
}

export const SESSION_CHANNEL = 'valluvapp_session';

export function broadcastSessionEvent(type, extra = {}) {
    if (typeof BroadcastChannel !== 'undefined') {
        try {
            const ch = new BroadcastChannel(SESSION_CHANNEL);
            ch.postMessage({ type, ...extra });
            ch.close();
        } catch (_) {}
    }
}

async function parseApiError(resp, fallbackMsg) {
    let errorMsg = fallbackMsg;
    let errorCode = '';
    try {
        const errJson = await resp.json();
        if (errJson?.error) errorMsg = errJson.error;
        if (errJson?.code) errorCode = errJson.code;
    } catch (_) {}
    const err = new Error(errorMsg);
    err.status = resp.status;
    if (errorCode) err.code = errorCode;
    return err;
}

export function getOIDCLoginUrl(explicitMnemonic) {
    const mnemonic = explicitMnemonic || getTenantMnemonic();
    return `/api/${encodeURIComponent(mnemonic || '')}/auth/oidc/login`;
}

export async function apiGetAuthConfig(explicitMnemonic) {
    const mnemonic = explicitMnemonic || getTenantMnemonic();
    if (!mnemonic) return { authMode: 'local', ssoLabel: 'Sign in with SSO' };
    try {
        const resp = await fetch(`/api/${encodeURIComponent(mnemonic)}/auth/config`, {
            method: 'GET',
            headers: { 'Accept': 'application/json' },
            credentials: 'include'
        });
        if (!resp.ok) return { authMode: 'local', ssoLabel: 'Sign in with SSO' };
        const data = await resp.json().catch(() => ({}));
        return {
            authMode: data?.authMode || 'local',
            ssoLabel: data?.ssoLabel || 'Sign in with SSO'
        };
    } catch (_) {
        return { authMode: 'local', ssoLabel: 'Sign in with SSO' };
    }
}

export async function apiGetSession(explicitMnemonic) {
    const mnemonic = explicitMnemonic || getTenantMnemonic();
    if (!mnemonic) return null;
    try {
        const resp = await fetch(`/api/${encodeURIComponent(mnemonic)}/auth/session`, {
            method: 'GET',
            headers: { 'Accept': 'application/json' },
            credentials: 'include'
        });
        if (!resp.ok) return null;
        handleResponseHeaders(resp);
        const data = await resp.json();
        const ttlHeader = resp.headers.get('X-Session-TTL');
        const ttl = ttlHeader ? parseInt(ttlHeader, 10) : (data.ttl || 900);
        if (data.longRunningPaths) {
            setLongRunningPaths(data.longRunningPaths);
        }
        currentUser = data.user || null;
        return {
            user: data.user,
            loginSessionId: data.loginSessionId,
            modules: data.modules || [],
            longRunningPaths: data.longRunningPaths || {},
            routes: data.routes || {},
            ttl: ttl
        };
    } catch (_) {
        return null;
    }
}

export async function apiLogout(explicitMnemonic) {
    const mnemonic = explicitMnemonic || getTenantMnemonic();
    currentUser = null;
    if (!mnemonic) return;
    try {
        await fetch(`/api/${encodeURIComponent(mnemonic)}/auth/logout`, {
            method: 'POST',
            headers: { 'Accept': 'application/json' },
            credentials: 'include'
        });
    } catch (_) {}
}

export async function apiLogin(username, password, explicitMnemonic) {
    const mnemonic = explicitMnemonic || getTenantMnemonic();
    if (!mnemonic) {
        throw new Error('Access Denied: Missing tenant mnemonic in URL path. Please access via /<mnemonic>/theapp/');
    }
    const url = `/api/${mnemonic}/creds`;

    const payload = {
        mnemonic: mnemonic,
        userId: username.trim(),
        password: password
    };

    const resp = await fetch(url, {
        method: 'POST',
        headers: {
            'Content-Type': 'application/json',
            'Accept': 'application/json'
        },
        credentials: 'include',
        body: JSON.stringify(payload)
    });

    if (!resp.ok) {
        const fallback = resp.status === 401
            ? 'Invalid credentials or user not found.'
            : resp.status === 400
                ? `Invalid tenant mnemonic "${mnemonic}" or missing credentials.`
                : `Authentication failed (${resp.status})`;
        throw await parseApiError(resp, fallback);
    }

    handleResponseHeaders(resp);
    const data = await resp.json();
    const ttlHeader = resp.headers.get('X-Session-TTL');
    const ttl = ttlHeader ? parseInt(ttlHeader, 10) : (data.ttl || 900);

    if (data.longRunningPaths) {
        setLongRunningPaths(data.longRunningPaths);
    }

    currentUser = data.user || null;

    return {
        user: data.user,
        loginSessionId: data.loginSessionId,
        modules: data.modules || [],
        longRunningPaths: data.longRunningPaths || {},
        routes: data.routes || {},
        ttl: ttl
    };
}

export async function apiChangePassword(userId, currentPassword, newPassword, explicitMnemonic) {
    const mnemonic = explicitMnemonic || getTenantMnemonic();
    if (!mnemonic) {
        throw new Error('Access Denied: Missing tenant mnemonic in URL path.');
    }
    const url = `/api/${encodeURIComponent(mnemonic)}/creds/change-password`;
    const resp = await fetch(url, {
        method: 'POST',
        headers: {
            'Content-Type': 'application/json',
            'Accept': 'application/json'
        },
        credentials: 'include',
        body: JSON.stringify({
            mnemonic,
            userId: (userId || '').trim(),
            currentPassword,
            newPassword
        })
    });

    if (!resp.ok) {
        throw await parseApiError(resp, `Password change failed (${resp.status})`);
    }

    return resp.json().catch(() => ({ status: 'ok' }));
}

export async function apiService(module, path = '', options = {}) {
    const mnemonic = options.mnemonic || getTenantMnemonic();
    if (!mnemonic) {
        throw new Error('Access Denied: Missing tenant mnemonic in URL path.');
    }
    const cleanPath = path.startsWith('/') ? path.slice(1) : path;
    const isLR = options.longRunning || isLongRunningPath(module, cleanPath);
    const tier = isLR ? 'lr/s' : 's';
    const url = `/api/${mnemonic}/${tier}/${module}/${cleanPath}`;

    const headers = {
        'Accept': 'application/json',
        'X-Locale': options.locale || 'en_US',
        ...(options.headers || {})
    };

    let body = options.body;
    if (body && typeof body === 'object' && !(body instanceof FormData)) {
        headers['Content-Type'] = 'application/json';
        body = JSON.stringify(body);
    }

    const resp = await fetch(url, {
        ...options,
        headers,
        body,
        credentials: 'include'
    });
    handleResponseHeaders(resp);
    return resp;
}

export async function apiLongRunningService(module, path = '', options = {}) {
    return apiService(module, path, { ...options, longRunning: true });
}

export async function apiInfo(module, subpath = '', options = {}) {
    const mnemonic = options.mnemonic || getTenantMnemonic();
    const cleanSubpath = subpath.startsWith('/') ? subpath.slice(1) : subpath;
    const pathPart = cleanSubpath ? `/${cleanSubpath}` : '';
    const url = `/api/${mnemonic}/i/${module}${pathPart}`;

    const headers = {
        'Accept': 'application/json',
        ...(options.headers || {})
    };

    const resp = await fetch(url, {
        method: 'GET',
        headers,
        credentials: 'include'
    });
    handleResponseHeaders(resp);
    return resp;
}

export async function apiGetPreferences(explicitMnemonic) {
    const mnemonic = explicitMnemonic || getTenantMnemonic();
    if (!mnemonic) return {};
    const resp = await fetch(`/api/${encodeURIComponent(mnemonic)}/preferences`, {
        method: 'GET',
        headers: { 'Accept': 'application/json' },
        credentials: 'include'
    });
    handleResponseHeaders(resp);
    if (!resp.ok) return {};
    const data = await resp.json().catch(() => ({}));
    return data?.preferences || {};
}

export async function apiSavePreferences(prefs, explicitMnemonic) {
    const mnemonic = explicitMnemonic || getTenantMnemonic();
    if (!mnemonic || !prefs || typeof prefs !== 'object') return null;
    const resp = await fetch(`/api/${encodeURIComponent(mnemonic)}/preferences`, {
        method: 'POST',
        headers: {
            'Accept': 'application/json',
            'Content-Type': 'application/json'
        },
        credentials: 'include',
        body: JSON.stringify(prefs)
    });
    handleResponseHeaders(resp);
    if (!resp.ok) return null;
    const data = await resp.json().catch(() => ({}));
    return data?.preferences || null;
}
