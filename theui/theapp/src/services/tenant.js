/**
 * Pure In-Memory Tenant Mnemonic Resolution Service
 * All state lives strictly in memory for the lifetime of this session/tab.
 * No localStorage, zero cross-tenant bleeding.
 * Expected URL path pattern: server:port/:mnemonic/theapp/
 * If :mnemonic is not in the URL path, returns null (no fallback, no dice).
 */

let inMemoryMnemonic = null;
let inMemoryTenantRecord = null;

export function getTenantMnemonic() {
    if (inMemoryMnemonic) {
        return inMemoryMnemonic;
    }

    try {
        const parts = window.location.pathname.split('/').filter(Boolean);
        // Pattern: /:mnemonic/theapp or /:mnemonic/theapp/...
        if (parts.length >= 2 && parts[1] === 'theapp') {
            const m = parts[0].trim().toLowerCase();
            if (m) {
                inMemoryMnemonic = m;
                return inMemoryMnemonic;
            }
        }
    } catch (_) {}

    // No fallback, no DEMO - if mnemonic is not present in URL path, no dice!
    return null;
}

export function setTenantMnemonic(mnemonic) {
    if (mnemonic) {
        inMemoryMnemonic = mnemonic.trim().toLowerCase();
    } else {
        inMemoryMnemonic = null;
    }
    return inMemoryMnemonic;
}

export function getTenantRecord() {
    return inMemoryTenantRecord;
}

export function getTenantId() {
    return inMemoryTenantRecord?.Id || inMemoryTenantRecord?.id || null;
}

export function getTenantLimitPerFetch() {
    return inMemoryTenantRecord?.LimitPerFetch || inMemoryTenantRecord?.limit_per_fetch || 200;
}

export function getTenantDefaultPageSize() {
    return inMemoryTenantRecord?.PageSize || inMemoryTenantRecord?.page_size || 20;
}

/**
 * Checks if tenant is currently active and within its effective validity window.
 */
export function isTenantActive(record = inMemoryTenantRecord) {
    if (!record) return false;
    if (record.Active === false || record.active === false) return false;
    const till = record.Till || record.till;
    if (till) {
        const tillDate = new Date(till);
        if (!isNaN(tillDate.getTime()) && tillDate <= new Date()) {
            return false;
        }
    }
    return true;
}

/**
 * Fetches tenant info (leaf attributes only: Id, Mnemonic, Name, BrandName, Active, Since, Till)
 * without Config/Meta, and caches in memory.
 */
export async function fetchTenantRecord(mnemonic = getTenantMnemonic()) {
    if (!mnemonic) return null;
    try {
        const resp = await fetch(`/api/${mnemonic}/info`, {
            headers: {
                'Accept': 'application/json',
                'Cache-Control': 'no-cache'
            },
            credentials: 'include'
        });

        if (resp.status === 401) {
            return null;
        }

        if (resp.ok) {
            const data = await resp.json();
            const record = Array.isArray(data) ? data[0] : (data?.records?.[0] || data);
            if (record) {
                inMemoryTenantRecord = record;
                return record;
            }
        }
    } catch (err) {
        console.warn('Failed to fetch tenant info:', err);
    }
    return inMemoryTenantRecord;
}

/**
 * Starts 5-minute periodic heartbeat to monitor tenant status and Till validity.
 * If tenant expires or deactivates mid-stream, invokes onInactive callback.
 */
export function startTenantHeartbeat(mnemonic = getTenantMnemonic(), onInactive) {
    if (!mnemonic) return () => {};

    // Check interval every 5 minutes (300,000 ms)
    const intervalId = setInterval(async () => {
        // First check locally cached record against current moment
        if (inMemoryTenantRecord && !isTenantActive(inMemoryTenantRecord)) {
            clearInterval(intervalId);
            onInactive && onInactive('Tenant subscription has expired.');
            return;
        }

        // Periodically refresh tenant record from backend (depth=0)
        try {
            const fresh = await fetchTenantRecord(mnemonic);
            if (fresh === null) {
                // Session expired or unauthenticated; stop heartbeat to prevent repeated 401s
                clearInterval(intervalId);
                return;
            }
            if (!isTenantActive(fresh)) {
                clearInterval(intervalId);
                onInactive && onInactive('Tenant subscription has expired or tenant is inactive.');
            }
        } catch (e) {
            console.warn('Tenant heartbeat periodic check error:', e);
        }
    }, 5 * 60 * 1000);

    return () => clearInterval(intervalId);
}
