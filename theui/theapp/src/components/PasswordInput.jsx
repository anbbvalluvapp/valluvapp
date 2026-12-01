import React, { useState, useRef, useEffect } from 'react';
import { useI18n } from '../services/i18n.jsx';

const REVEAL_MS = 5000;

export default function PasswordInput({ style, ...props }) {
    const { t } = useI18n();
    const [visible, setVisible] = useState(false);
    const timerRef = useRef(null);

    useEffect(() => {
        return () => {
            if (timerRef.current) clearTimeout(timerRef.current);
        };
    }, []);

    const toggleVisibility = () => {
        if (timerRef.current) {
            clearTimeout(timerRef.current);
            timerRef.current = null;
        }
        if (visible) {
            setVisible(false);
            return;
        }
        setVisible(true);
        timerRef.current = setTimeout(() => {
            setVisible(false);
            timerRef.current = null;
        }, REVEAL_MS);
    };

    return (
        <div style={{ position: 'relative', display: 'flex', alignItems: 'center', width: '100%' }}>
            <input
                {...props}
                type={visible ? 'text' : 'password'}
                style={{ width: '100%', paddingRight: '2.25rem', ...style }}
            />
            <button
                type="button"
                tabIndex={-1}
                onClick={toggleVisibility}
                aria-label={visible ? t('password.hide') : t('password.showAria')}
                title={visible ? t('password.hide') : t('password.showTitle')}
                style={{
                    position: 'absolute',
                    right: '0.45rem',
                    top: '50%',
                    transform: 'translateY(-50%)',
                    background: 'transparent',
                    border: 'none',
                    padding: '4px',
                    cursor: 'pointer',
                    display: 'inline-flex',
                    alignItems: 'center',
                    justifyContent: 'center',
                    color: 'var(--text-secondary, #64748b)',
                    lineHeight: 1
                }}
            >
                {visible ? (
                    <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                        <path d="M17.94 17.94A10.07 10.07 0 0 1 12 20c-7 0-11-8-11-8a18.45 18.45 0 0 1 5.06-5.94" />
                        <path d="M9.9 4.24A9.12 9.12 0 0 1 12 4c7 0 11 8 11 8a18.5 18.5 0 0 1-2.16 3.19" />
                        <path d="M14.12 14.12a3 3 0 1 1-4.24-4.24" />
                        <line x1="1" y1="1" x2="23" y2="23" />
                    </svg>
                ) : (
                    <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                        <path d="M1 12s4-8 11-8 11 8 11 8-4 8-11 8-11-8-11-8z" />
                        <circle cx="12" cy="12" r="3" />
                    </svg>
                )}
            </button>
        </div>
    );
}
