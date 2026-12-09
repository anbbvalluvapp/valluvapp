import React, { createContext, useContext, useState, useMemo, useEffect } from 'react';
import { getResolvedCatalog, defaultCatalog, getGridCatalog, defaultGridCatalog } from '../locales/index.js';

const GRID_ACRONYMS = {
  id: 'ID', dob: 'DOB', npi: 'NPI', tin: 'TIN', ssn: 'SSN', url: 'URL',
  api: 'API', icd: 'ICD', cpt: 'CPT', drg: 'DRG', eob: 'EOB', sr: 'SR', cif: 'CIF', mrn: 'MRN'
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
  const stripped = clean.replace(/^(?:root|Root)_/, '').replace(/^_label$/, '').trim();
  if (!stripped) return '';
  const tokens = stripped
    .replace(/([a-z0-9])([A-Z])/g, '$1 $2')
    .replace(/([A-Z]+)([A-Z][a-z])/g, '$1 $2')
    .replace(/[_.-]+/g, ' ')
    .trim()
    .split(/\s+/);
  return tokens
    .map((tok) => {
      const low = tok.toLowerCase();
      if (GRID_ACRONYMS[low]) return GRID_ACRONYMS[low];
      return low.charAt(0).toUpperCase() + low.slice(1);
    })
    .join(' ');
}

function pickNonEmptyGridString(catalog, key) {
  if (!catalog || !key) return undefined;
  const val = catalog[key];
  return typeof val === 'string' && val.trim() !== '' ? val : undefined;
}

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
  return text.replace(/\{(\w+)\}/g, (match, p1) => (params[p1] !== undefined ? String(params[p1]) : match));
}

const I18nContext = createContext(null);

export function I18nProvider({ children, initialLocale = 'en_US' }) {
  const [locale, setLocale] = useState(() => sessionStorage.getItem('vapp_self_locale') || initialLocale);

  useEffect(() => {
    sessionStorage.setItem('vapp_self_locale', locale);
    const lang = locale.split('_')[0] || 'en';
    document.documentElement.setAttribute('lang', lang);
  }, [locale]);

  const catalog = useMemo(() => getResolvedCatalog(locale), [locale]);
  const gridCatalog = useMemo(() => getGridCatalog(locale), [locale]);
  const bcp47Locale = useMemo(() => String(locale || 'en_US').replace('_', '-'), [locale]);

  const t = useMemo(() => {
    return (key, params) => {
      if (!key) return '';
      let raw = resolveKey(catalog, key);
      if (raw === undefined) raw = resolveKey(defaultCatalog, key);
      if (raw === undefined) return key;
      return interpolate(raw, params);
    };
  }, [catalog]);

  const formatDate = useMemo(() => {
    return (val, options) => {
      if (!val) return '';
      if (typeof val === 'string' && /^\d{4}-\d{2}-\d{2}/.test(val)) {
        const d = new Date(val);
        if (isNaN(d.getTime())) return String(val);
        return new Intl.DateTimeFormat(bcp47Locale, { timeZone: 'UTC', ...options }).format(d);
      }
      const d = val instanceof Date ? val : new Date(val);
      if (isNaN(d.getTime())) return String(val);
      return new Intl.DateTimeFormat(bcp47Locale, options).format(d);
    };
  }, [bcp47Locale]);

  const formatTime = useMemo(() => {
    return (val, options = { hour: '2-digit', minute: '2-digit', second: '2-digit' }) => {
      if (!val) return '';
      const d = val instanceof Date ? val : new Date(val);
      if (isNaN(d.getTime())) return String(val);
      return new Intl.DateTimeFormat(bcp47Locale, options).format(d);
    };
  }, [bcp47Locale]);

  const formatNumber = useMemo(() => {
    return (val, options) => {
      if (val === null || val === undefined || isNaN(val)) return '';
      return new Intl.NumberFormat(bcp47Locale, options).format(val);
    };
  }, [bcp47Locale]);

  const resolveGridLabel = useMemo(() => {
    return (i18nKey, fallbackField) => {
      const candidates = [];
      if (i18nKey) candidates.push(i18nKey);
      const leafSource = i18nKey || fallbackField || '';
      const leaf = leafSource.includes('.') ? leafSource.split('.').pop() : leafSource;
      if (leaf && leaf !== '_label') {
        candidates.push(`common.${leaf}`);
      }
      for (const k of candidates) {
        const hit = pickNonEmptyGridString(gridCatalog, k) ?? pickNonEmptyGridString(defaultGridCatalog, k);
        if (hit !== undefined) return hit;
      }
      return humanizeGridFallback(fallbackField || i18nKey);
    };
  }, [gridCatalog]);

  const formatGridValue = useMemo(() => {
    return (val, colMeta) => {
      if (val === null || val === undefined || val === '') return '—';
      const goType = String(colMeta?.goType || '').toLowerCase();
      if (typeof val === 'boolean' || goType === 'bool') {
        const lang = String(locale || 'en_US').split('_')[0]?.toLowerCase() || 'en';
        const dict = BOOL_LABELS[lang] || BOOL_LABELS.en;
        return val ? dict.true : dict.false;
      }
      if (typeof val === 'number' || /^(?:float|int|uint)/.test(goType)) {
        const n = typeof val === 'number' ? val : Number(val);
        if (!isNaN(n)) {
          if (/^float/.test(goType) && String(colMeta?.format || '').toLowerCase() === 'currency') {
            return formatNumber(n, { minimumFractionDigits: 2, maximumFractionDigits: 2 });
          }
          return formatNumber(n);
        }
      }
      if (typeof val === 'string' && (/^\d{4}-\d{2}-\d{2}(?:[T ]\d{2}:\d{2})?/.test(val) || goType.includes('time.time'))) {
        if (val.includes('T') && !val.endsWith('T00:00:00Z') && String(colMeta?.format || '') !== 'date') {
          return formatDate(val, { year: 'numeric', month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' });
        }
        return formatDate(val, { year: 'numeric', month: 'short', day: 'numeric' });
      }
      if (Array.isArray(val)) return `${val.length}`;
      if (typeof val === 'object') return JSON.stringify(val);
      return String(val);
    };
  }, [locale, formatDate, formatNumber]);

  const value = useMemo(
    () => ({
      locale,
      setLocale,
      t,
      formatDate,
      formatTime,
      formatNumber,
      resolveGridLabel,
      formatGridValue
    }),
    [locale, t, formatDate, formatTime, formatNumber, resolveGridLabel, formatGridValue]
  );

  return <I18nContext.Provider value={value}>{children}</I18nContext.Provider>;
}

export function useI18n() {
  const ctx = useContext(I18nContext);
  if (!ctx) throw new Error('useI18n must be used within I18nProvider');
  return ctx;
}
