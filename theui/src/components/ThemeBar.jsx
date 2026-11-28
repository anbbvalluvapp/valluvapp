import React, { useState, useEffect, useRef } from 'react';

function SunIcon() {
    return (
        <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
            <circle cx="12" cy="12" r="4.5" />
            <line x1="12" y1="2" x2="12" y2="4.5" />
            <line x1="12" y1="19.5" x2="12" y2="22" />
            <line x1="4.93" y1="4.93" x2="6.7" y2="6.7" />
            <line x1="17.3" y1="17.3" x2="19.07" y2="19.07" />
            <line x1="2" y1="12" x2="4.5" y2="12" />
            <line x1="19.5" y1="12" x2="22" y2="12" />
            <line x1="4.93" y1="19.07" x2="6.7" y2="17.3" />
            <line x1="17.3" y1="6.7" x2="19.07" y2="4.93" />
        </svg>
    );
}

function PaperIcon() {
    return (
        <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
            <path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z" />
            <polyline points="14 2 14 8 20 8" />
            <line x1="16" y1="13" x2="8" y2="13" />
            <line x1="16" y1="17" x2="8" y2="17" />
            <line x1="10" y1="9" x2="8" y2="9" />
        </svg>
    );
}

function TwilightIcon() {
    return (
        <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
            <path d="M17 18a5 5 0 0 0-10 0" />
            <line x1="12" y1="9" x2="12" y2="3" />
            <line x1="4.22" y1="10.22" x2="5.64" y2="11.64" />
            <line x1="1" y1="18" x2="3" y2="18" />
            <line x1="21" y1="18" x2="23" y2="18" />
            <line x1="18.36" y1="11.64" x2="19.78" y2="10.22" />
            <line x1="23" y1="21" x2="1" y2="21" />
        </svg>
    );
}

function MoonIcon() {
    return (
        <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
            <path d="M21 12.79A9 9 0 1 1 11.21 3 7 7 0 0 0 21 12.79z" />
        </svg>
    );
}

function EclipseIcon() {
    return (
        <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
            <circle cx="12" cy="12" r="9" />
            <circle cx="12" cy="12" r="5" fill="currentColor" stroke="none" />
        </svg>
    );
}

export const THEME_STOPS = [
    { id: 'light', label: 'Daylight', hint: 'Crisp White', Icon: SunIcon },
    { id: 'warm', label: 'Paper', hint: 'Solarized Warm', Icon: PaperIcon },
    { id: 'dim', label: 'Charcoal', hint: 'Twilight Slate', Icon: TwilightIcon },
    { id: 'dark', label: 'Deep Space', hint: 'Midnight Slate', Icon: MoonIcon },
    { id: 'midnight', label: 'OLED', hint: 'Pitch Black', Icon: EclipseIcon }
];

export default function ThemeBar({ theme = 'light', onChangeTheme, compact = false, popover = false }) {
    const [isOpen, setIsOpen] = useState(false);
    const containerRef = useRef(null);

    const currentIndex = THEME_STOPS.findIndex(s => s.id === theme);
    const activeIndex = currentIndex >= 0 ? currentIndex : 0;
    const ActiveIcon = THEME_STOPS[activeIndex].Icon;

    useEffect(() => {
        if (!isOpen) return;
        const handleOutside = (e) => {
            if (containerRef.current && !containerRef.current.contains(e.target)) {
                setIsOpen(false);
            }
        };
        const handleKeyDown = (e) => {
            if (e.key === 'Escape') setIsOpen(false);
        };
        document.addEventListener('mousedown', handleOutside);
        document.addEventListener('keydown', handleKeyDown);
        return () => {
            document.removeEventListener('mousedown', handleOutside);
            document.removeEventListener('keydown', handleKeyDown);
        };
    }, [isOpen]);

    if (popover) {
        return (
            <div className="theme-popover-wrapper" ref={containerRef}>
                <button
                    type="button"
                    className="theme-popover-trigger"
                    onClick={() => setIsOpen(prev => !prev)}
                    title={`Theme: ${THEME_STOPS[activeIndex].label} (Click to change)`}
                    aria-label={`Theme: ${THEME_STOPS[activeIndex].label}. Click to select theme.`}
                    aria-expanded={isOpen}
                >
                    <span className="theme-pip-icon">
                        <ActiveIcon />
                    </span>
                </button>

                {isOpen && (
                    <div className="theme-sliding-drawer" role="group" aria-label="Theme selector">
                        {THEME_STOPS.map((stop, idx) => {
                            const isActive = idx === activeIndex;
                            const StopIcon = stop.Icon;
                            return (
                                <button
                                    key={stop.id}
                                    type="button"
                                    className={`theme-pip-btn ${isActive ? 'active' : ''}`}
                                    onClick={() => {
                                        onChangeTheme && onChangeTheme(stop.id);
                                        setIsOpen(false);
                                    }}
                                    title={`${stop.label} (${stop.hint})`}
                                    aria-label={`Switch to ${stop.label} theme`}
                                    aria-pressed={isActive}
                                >
                                    <span className="theme-pip-icon">
                                        <StopIcon />
                                    </span>
                                </button>
                            );
                        })}
                    </div>
                )}
            </div>
        );
    }

    return (
        <div className={`theme-bar-container ${compact ? 'compact' : ''}`} role="group" aria-label="Theme selector">
            {!compact && (
                <div className="theme-bar-header">
                    <span className="theme-bar-active-name" style={{ display: 'inline-flex', alignItems: 'center', gap: '0.35rem' }}>
                        <ActiveIcon />
                        <span>{THEME_STOPS[activeIndex].label}</span>
                    </span>
                </div>
            )}
            <div className="theme-track-wrapper">
                <div className="theme-pips-row">
                    {THEME_STOPS.map((stop, idx) => {
                        const isActive = idx === activeIndex;
                        const StopIcon = stop.Icon;
                        return (
                            <button
                                key={stop.id}
                                type="button"
                                className={`theme-pip-btn ${isActive ? 'active' : ''}`}
                                onClick={() => onChangeTheme && onChangeTheme(stop.id)}
                                title={`${stop.label} (${stop.hint})`}
                                aria-label={`Switch to ${stop.label} theme (${stop.hint})`}
                                aria-pressed={isActive}
                            >
                                <span className="theme-pip-icon">
                                    <StopIcon />
                                </span>
                            </button>
                        );
                    })}
                </div>
            </div>
        </div>
    );
}
