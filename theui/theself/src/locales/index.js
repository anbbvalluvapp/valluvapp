import enBase from './en/base.json';
import enUS from './en/US.json';
import deBase from './de/base.json';
import deDE from './de/DE.json';
import frBase from './fr/base.json';
import frFR from './fr/FR.json';
import esBase from './es/base.json';
import esES from './es/ES.json';
import taBase from './ta/base.json';
import taIN from './ta/IN.json';
import enGrid from './en/grid.json';
import deGrid from './de/grid.json';
import frGrid from './fr/grid.json';
import esGrid from './es/grid.json';
import taGrid from './ta/grid.json';

export const SUPPORTED_LOCALES = [
  { id: 'en_US', lang: 'en', region: 'US', label: 'English (US)', native: 'English' },
  { id: 'de_DE', lang: 'de', region: 'DE', label: 'Deutsch (DE)', native: 'Deutsch' },
  { id: 'fr_FR', lang: 'fr', region: 'FR', label: 'Français (FR)', native: 'Français' },
  { id: 'es_ES', lang: 'es', region: 'ES', label: 'Español (ES)', native: 'Español' },
  { id: 'ta_IN', lang: 'ta', region: 'IN', label: 'தமிழ் (IN)', native: 'தமிழ்' }
];

const catalogRegistry = {
  en: { base: enBase, regions: { US: enUS } },
  de: { base: deBase, regions: { DE: deDE } },
  fr: { base: frBase, regions: { FR: frFR } },
  es: { base: esBase, regions: { ES: esES } },
  ta: { base: taBase, regions: { IN: taIN } }
};

function deepMerge(target, source) {
  if (!source) return target;
  const output = { ...target };
  for (const key of Object.keys(source)) {
    if (
      source[key] &&
      typeof source[key] === 'object' &&
      !Array.isArray(source[key]) &&
      target[key] &&
      typeof target[key] === 'object' &&
      !Array.isArray(target[key])
    ) {
      output[key] = deepMerge(target[key], source[key]);
    } else if (source[key] !== undefined) {
      output[key] = source[key];
    }
  }
  return output;
}

export function getResolvedCatalog(localeCode = 'en_US') {
  const parts = String(localeCode || 'en_US').split('_');
  const lang = parts[0]?.toLowerCase() || 'en';
  const region = parts[1]?.toUpperCase() || '';

  const langEntry = catalogRegistry[lang] || catalogRegistry.en;
  const baseCatalog = langEntry.base || enBase;
  const regionalOverrides = region ? (langEntry.regions?.[region] || {}) : {};
  return deepMerge(baseCatalog, regionalOverrides);
}

export const defaultCatalog = enBase;

const gridCatalogRegistry = {
  en: enGrid,
  de: deGrid,
  fr: frGrid,
  es: esGrid,
  ta: taGrid
};

export function getGridCatalog(localeCode = 'en_US') {
  const lang = String(localeCode || 'en_US').split('_')[0]?.toLowerCase() || 'en';
  return gridCatalogRegistry[lang] || enGrid;
}

export const defaultGridCatalog = enGrid;
