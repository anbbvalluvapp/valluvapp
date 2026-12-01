import React, { createContext, useContext, useState, useMemo, useEffect } from 'react';
import { getResolvedCatalog, defaultCatalog, SUPPORTED_LOCALES } from '../locales/index.js';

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

    const value = useMemo(() => ({
        locale,
        setLocale,
        t,
        formatDate,
        formatTime,
        formatNumber,
        supportedLocales: SUPPORTED_LOCALES
    }), [locale, t, formatDate, formatTime, formatNumber]);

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
