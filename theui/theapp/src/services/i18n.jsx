import React, { createContext, useContext, useState, useMemo, useEffect } from 'react';
import { getResolvedCatalog, defaultCatalog, getGridCatalog, defaultGridCatalog, SUPPORTED_LOCALES } from '../locales/index.js';
import { resolveTargetGridI18nKey } from './entityMetadata.js';

const GRID_ACRONYMS = {
    id: 'ID', dob: 'DOB', npi: 'NPI', tin: 'TIN', ssn: 'SSN', url: 'URL',
    api: 'API', sql: 'SQL', utc: 'UTC', olap: 'OLAP', oltp: 'OLTP',
    rbac: 'RBAC', abac: 'ABAC', jwt: 'JWT', oidc: 'OIDC', icd: 'ICD',
    cpt: 'CPT', drg: 'DRG', eob: 'EOB', sr: 'SR'
};

const BOOL_LABELS = {
    en: { true: 'Yes', false: 'No' },
    de: { true: 'Ja', false: 'Nein' },
    fr: { true: 'Oui', false: 'Non' },
    es: { true: 'Sí', false: 'No' },
    ta: { true: 'ஆம்', false: 'இல்லை' }
};

function humanizeGridFallback(raw) {
    const clean = String(raw || '').includes('.') ? String(raw).split('.').pop() : String(raw || '');
    const stripped = clean.replace(/^(?:root|Root)_/, '').trim();
    if (!stripped) return '';
    const tokens = stripped
        .replace(/([a-z0-9])([A-Z])/g, '$1 $2')
        .replace(/([A-Z]+)([A-Z][a-z])/g, '$1 $2')
        .replace(/[_.-]+/g, ' ')
        .trim()
        .split(/\s+/);
    return tokens.map(tok => {
        const low = tok.toLowerCase();
        if (GRID_ACRONYMS[low]) return GRID_ACRONYMS[low];
        return low.charAt(0).toUpperCase() + low.slice(1);
    }).join(' ');
}

function pickNonEmptyGridString(catalog, key) {
    if (!catalog || !key) return undefined;
    const val = catalog[key];
    return typeof val === 'string' && val.trim() !== '' ? val : undefined;
}

const I18nContext = createContext(null);

function resolveKey(catalog, path) {
    if (!catalog || !path) return undefined;
    const parts = path.split('.');
    let curr = catalog;
    for (const part of parts) {
        if (curr && typeof curr === 'object' && part in curr) {
            curr = curr[part];
        } else {
            return undefined;
        }
    }
    return typeof curr === 'string' ? curr : undefined;
}

function interpolate(text, params) {
    if (!text || !params) return text;
    return text.replace(/\{(\w+)\}/g, (match, p1) => {
        return params[p1] !== undefined ? String(params[p1]) : match;
    });
}

export function I18nProvider({ children, initialLocale = 'en_US' }) {
    const [locale, setLocale] = useState(() => {
        return sessionStorage.getItem('vapp_locale') || initialLocale;
    });

    useEffect(() => {
        sessionStorage.setItem('vapp_locale', locale);
        const lang = locale.split('_')[0] || 'en';
        document.documentElement.setAttribute('lang', lang);
    }, [locale]);

    const catalog = useMemo(() => getResolvedCatalog(locale), [locale]);

    const t = useMemo(() => {
        return (key, params) => {
            if (!key) return '';
            // 1. Try active resolved catalog (language base + regional delta)
            let raw = resolveKey(catalog, key);
            // 2. Fall back to base English catalog
            if (raw === undefined) {
                raw = resolveKey(defaultCatalog, key);
            }
            // 3. Fall back to the key name itself
            if (raw === undefined) {
                return key;
            }
            return interpolate(raw, params);
        };
    }, [catalog]);

    const bcp47Locale = useMemo(() => locale.replace('_', '-'), [locale]);

    const formatDate = useMemo(() => {
        return (date, options) => {
            if (!date) return '';
            if (typeof date === 'string' && /^\d{4}-\d{2}-\d{2}/.test(date)) {
                const d = new Date(date);
                if (isNaN(d.getTime())) return String(date);
                return new Intl.DateTimeFormat(bcp47Locale, { timeZone: 'UTC', ...options }).format(d);
            }
            const d = date instanceof Date ? date : new Date(date);
            if (isNaN(d.getTime())) return String(date);
            return new Intl.DateTimeFormat(bcp47Locale, options).format(d);
        };
    }, [bcp47Locale]);

    const formatTime = useMemo(() => {
        return (date, options = { hour: '2-digit', minute: '2-digit', second: '2-digit' }) => {
            if (!date) return '';
            const d = date instanceof Date ? date : new Date(date);
            if (isNaN(d.getTime())) return String(date);
            return new Intl.DateTimeFormat(bcp47Locale, options).format(d);
        };
    }, [bcp47Locale]);

    const formatNumber = useMemo(() => {
        return (val, options) => {
            if (val === null || val === undefined || isNaN(val)) return '';
            return new Intl.NumberFormat(bcp47Locale, options).format(val);
        };
    }, [bcp47Locale]);

    const gridCatalog = useMemo(() => getGridCatalog(locale), [locale]);

    const resolveGridLabel = useMemo(() => {
        return (i18nKey, fallbackField) => {
            const direct = pickNonEmptyGridString(gridCatalog, i18nKey);
            if (direct !== undefined) return direct;

            const targetKey = resolveTargetGridI18nKey(i18nKey);
            const targetActive = pickNonEmptyGridString(gridCatalog, targetKey);
            if (targetActive !== undefined) return targetActive;

            const leafSource = i18nKey || fallbackField || '';
            const leaf = leafSource.includes('.') ? leafSource.split('.').pop() : leafSource;
            if (leaf) {
                const commonActive = pickNonEmptyGridString(gridCatalog, `common.${leaf}`);
                if (commonActive !== undefined) return commonActive;
            }

            const enDirect = pickNonEmptyGridString(defaultGridCatalog, i18nKey);
            if (enDirect !== undefined) return enDirect;

            const enTarget = pickNonEmptyGridString(defaultGridCatalog, targetKey);
            if (enTarget !== undefined) return enTarget;

            if (leaf) {
                const commonEn = pickNonEmptyGridString(defaultGridCatalog, `common.${leaf}`);
                if (commonEn !== undefined) return commonEn;
            }

            return humanizeGridFallback(fallbackField || i18nKey);
        };
    }, [gridCatalog]);

    const formatGridValue = useMemo(() => {
        const lang = (locale || 'en_US').split('_')[0]?.toLowerCase() || 'en';
        const boolPair = BOOL_LABELS[lang] || BOOL_LABELS.en;
        return (val, goType = '') => {
            if (val === null || val === undefined || val === '') return '';
            const gt = String(goType || '').toLowerCase();
            if (gt === 'bool' || gt === 'boolean' || typeof val === 'boolean') {
                const isTrue = typeof val === 'boolean' ? val : String(val).trim().toLowerCase() === 'true';
                return isTrue ? boolPair.true : boolPair.false;
            }
            if (gt === 'date' || gt === 'datetime' || gt === 'time.time') {
                return formatDate(val);
            }
            if (gt === 'int64' || gt === 'int32' || gt === 'int' || gt === 'uint64' || gt === 'uint32' || gt === 'uint') {
                const num = typeof val === 'number' ? val : Number(val);
                if (!Number.isNaN(num)) {
                    return new Intl.NumberFormat(bcp47Locale, { maximumFractionDigits: 0 }).format(num);
                }
            }
            if (gt === 'float64' || gt === 'float32' || gt === 'decimal') {
                const num = typeof val === 'number' ? val : Number(val);
                if (!Number.isNaN(num)) {
                    return new Intl.NumberFormat(bcp47Locale, { maximumFractionDigits: 2 }).format(num);
                }
            }
            if (typeof val === 'number') {
                return formatNumber(val);
            }
            if (typeof val === 'string' && /^\d{4}-\d{2}-\d{2}(T|\b)/.test(val)) {
                return formatDate(val);
            }
            return String(val);
        };
    }, [locale, bcp47Locale, formatDate, formatNumber]);

    const value = useMemo(() => ({
        locale,
        setLocale,
        t,
        formatDate,
        formatTime,
        formatNumber,
        resolveGridLabel,
        formatGridValue,
        supportedLocales: SUPPORTED_LOCALES
    }), [locale, t, formatDate, formatTime, formatNumber, resolveGridLabel, formatGridValue]);

    return (
        <I18nContext.Provider value={value}>
            {children}
        </I18nContext.Provider>
    );
}

export function useI18n() {
    const ctx = useContext(I18nContext);
    if (!ctx) {
        throw new Error('useI18n must be used within an I18nProvider');
    }
    return ctx;
}
