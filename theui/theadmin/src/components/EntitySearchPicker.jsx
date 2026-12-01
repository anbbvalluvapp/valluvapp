import React, { useState, useEffect, useRef } from 'react';
import { adminSearchActiveEntities } from '../api.js';
import { LOOKUP_CONFIGS } from '../entities.js';
import { useI18n } from '../services/i18n.jsx';

export default function EntitySearchPicker({
  mnemonic,
  lookupKey,
  value,
  onChange,
  multiple = false,
  excludeAdmin = false,
  placeholder = '',
  disabled = false
}) {
  const { t } = useI18n();
  const tRef = useRef(t);
  tRef.current = t;
  const cfg = LOOKUP_CONFIGS[lookupKey];
  const [query, setQuery] = useState('');
  const [results, setResults] = useState([]);
  const [searching, setSearching] = useState(false);
  const [open, setOpen] = useState(false);
  const [errMsg, setErrMsg] = useState('');
  const reqIdRef = useRef(0);
  const wrapRef = useRef(null);

  useEffect(() => {
    const onDocClick = (e) => {
      if (wrapRef.current && !wrapRef.current.contains(e.target)) {
        setOpen(false);
      }
    };
    document.addEventListener('mousedown', onDocClick);
    return () => document.removeEventListener('mousedown', onDocClick);
  }, []);

  useEffect(() => {
    if (!cfg) return undefined;
    const trimmed = query.trim();
    if (trimmed.length < 3) {
      setResults([]);
      setSearching(false);
      setErrMsg('');
      return undefined;
    }

    const myReq = ++reqIdRef.current;
    const timer = setTimeout(async () => {
      setSearching(true);
      setErrMsg('');
      try {
        const recs = await adminSearchActiveEntities(mnemonic, {
          entityType: cfg.entityType,
          searchFields: cfg.searchFields,
          projection: cfg.projection,
          query: trimmed,
          excludeAdmin,
          effectiveDated: cfg.effectiveDated !== false,
          limit: 20
        });
        if (reqIdRef.current === myReq) {
          setResults(recs);
          setOpen(true);
        }
      } catch (err) {
        if (reqIdRef.current === myReq) {
          setErrMsg(err.message || tRef.current('picker.searchFailed'));
          setResults([]);
        }
      } finally {
        if (reqIdRef.current === myReq) {
          setSearching(false);
        }
      }
    }, 250);

    return () => clearTimeout(timer);
  }, [mnemonic, cfg, query, excludeAdmin]);

  if (!cfg) return null;

  const selectedList = multiple ? (Array.isArray(value) ? value : []) : (value ? [value] : []);
  const selectedIds = new Set(selectedList.map((item) => Number(item.Id)));

  const handleSelect = (rec) => {
    const item = { Id: rec.Id, label: cfg.formatLabel(rec), raw: rec };
    if (multiple) {
      if (!selectedIds.has(Number(rec.Id))) {
        onChange([...selectedList, item]);
      }
    } else {
      onChange(item);
    }
    setQuery('');
    setResults([]);
    setOpen(false);
  };

  const handleRemove = (id) => {
    if (multiple) {
      onChange(selectedList.filter((item) => Number(item.Id) !== Number(id)));
    } else {
      onChange(null);
    }
  };

  const visibleResults = results.filter((r) => !selectedIds.has(Number(r.Id)));

  return (
    <div className="adm-picker" ref={wrapRef}>
      {selectedList.length > 0 && (
        <div className="adm-chip-list">
          {selectedList.map((item) => (
            <span className="adm-chip" key={item.Id}>
              <span>{item.label}</span>
              {!disabled && (
                <button
                  type="button"
                  className="adm-chip-x"
                  aria-label={t('picker.removeAria', { label: item.label })}
                  onClick={() => handleRemove(item.Id)}
                >
                  ×
                </button>
              )}
            </span>
          ))}
        </div>
      )}

      {(multiple || !value) && (
        <div className="adm-picker-input-wrap">
          <input
            type="text"
            className="adm-input"
            disabled={disabled}
            placeholder={placeholder || (cfg.placeholderKey ? t(cfg.placeholderKey) : '') || t('picker.defaultPlaceholder')}
            value={query}
            onFocus={() => { if (results.length > 0) setOpen(true); }}
            onChange={(e) => {
              setQuery(e.target.value);
              if (e.target.value.trim().length >= 3) setOpen(true);
            }}
          />
          {query.trim().length > 0 && query.trim().length < 3 && (
            <div className="adm-picker-hint">{t('picker.hint')}</div>
          )}
          {open && query.trim().length >= 3 && (
            <div className="adm-picker-dropdown">
              {searching ? (
                <div className="adm-picker-status">{t('picker.searching')}</div>
              ) : errMsg ? (
                <div className="adm-picker-status adm-picker-err">{errMsg}</div>
              ) : visibleResults.length === 0 ? (
                <div className="adm-picker-status">{t('picker.noMatches')}</div>
              ) : (
                visibleResults.map((rec) => {
                  const sub = cfg.formatSub ? cfg.formatSub(rec) : '';
                  return (
                    <button
                      type="button"
                      key={rec.Id}
                      className="adm-picker-option"
                      onClick={() => handleSelect(rec)}
                    >
                      <span className="adm-picker-opt-main">{cfg.formatLabel(rec)}</span>
                      {sub && <span className="adm-picker-opt-sub">{sub}</span>}
                    </button>
                  );
                })
              )}
            </div>
          )}
        </div>
      )}
    </div>
  );
}
