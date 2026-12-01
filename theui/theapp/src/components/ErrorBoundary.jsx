import React from 'react';
import { useI18n } from '../services/i18n.jsx';

/**
 * Standard Error Boundary for preventing fatal component rendering exceptions
 * from white-screening or blanking the entire application.
 * Retains the top bar, session state, tabs, and navigation intact.
 */
class ErrorBoundaryInner extends React.Component {
    constructor(props) {
        super(props);
        this.state = { hasError: false, error: null, errorInfo: null };
    }

    static getDerivedStateFromError(error) {
        return { hasError: true, error };
    }

    componentDidCatch(error, errorInfo) {
        console.error('[ErrorBoundary caught exception]:', error, errorInfo);
        this.setState({ errorInfo });
    }

    handleReset = () => {
        this.setState({ hasError: false, error: null, errorInfo: null });
        if (this.props.onReset) {
            this.props.onReset();
        }
    };

    render() {
        if (this.state.hasError) {
            const { t } = this.props;
            const fallbackTitle = this.props.title || t('errorBoundary.defaultTitle');
            const errorMsg = this.state.error?.message || t('errorBoundary.defaultError');

            return (
                <div style={{
                    padding: '2rem 1.5rem',
                    margin: '1rem',
                    borderRadius: '8px',
                    backgroundColor: 'var(--bg-secondary, #f8fafc)',
                    border: '1px solid var(--danger, #ef4444)',
                    boxShadow: '0 4px 12px rgba(0, 0, 0, 0.05)',
                    color: 'var(--text-primary, #0f172a)'
                }}>
                    <div style={{ display: 'flex', alignItems: 'center', gap: '0.75rem', marginBottom: '0.75rem' }}>
                        <div style={{
                            width: '32px',
                            height: '32px',
                            borderRadius: '50%',
                            backgroundColor: 'rgba(239, 68, 68, 0.12)',
                            color: 'var(--danger, #ef4444)',
                            display: 'flex',
                            alignItems: 'center',
                            justifyContent: 'center',
                            flexShrink: 0
                        }}>
                            <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round" strokeLinejoin="round">
                                <circle cx="12" cy="12" r="10" />
                                <line x1="12" y1="8" x2="12" y2="12" />
                                <line x1="12" y1="16" x2="12.01" y2="16" />
                            </svg>
                        </div>
                        <div>
                            <h3 style={{ margin: 0, fontSize: '1.05rem', fontWeight: 700, color: 'var(--danger, #ef4444)' }}>
                                {fallbackTitle}
                            </h3>
                            <span style={{ fontSize: '0.78rem', color: 'var(--text-secondary, #64748b)' }}>
                                {t('errorBoundary.subtitle')}
                            </span>
                        </div>
                    </div>

                    <div style={{
                        padding: '0.75rem 1rem',
                        borderRadius: '6px',
                        backgroundColor: 'var(--bg-primary, #ffffff)',
                        border: '1px solid var(--border-color, #e2e8f0)',
                        fontFamily: 'Consolas, Monaco, monospace',
                        fontSize: '0.8rem',
                        color: 'var(--danger, #b91c1c)',
                        marginBottom: '1rem',
                        wordBreak: 'break-word',
                        whiteSpace: 'pre-wrap'
                    }}>
                        {errorMsg}
                    </div>

                    <div style={{ display: 'flex', alignItems: 'center', gap: '0.75rem' }}>
                        <button
                            type="button"
                            onClick={this.handleReset}
                            style={{
                                background: 'var(--accent, #2563eb)',
                                color: '#ffffff',
                                border: 'none',
                                borderRadius: '5px',
                                padding: '6px 14px',
                                fontSize: '0.8rem',
                                fontWeight: 600,
                                cursor: 'pointer',
                                transition: 'background-color 0.15s ease'
                            }}
                        >
                            {t('errorBoundary.tryAgain')}
                        </button>
                        {this.props.onClose && (
                            <button
                                type="button"
                                onClick={this.props.onClose}
                                style={{
                                    background: 'transparent',
                                    color: 'var(--text-secondary, #64748b)',
                                    border: '1px solid var(--border-color, #cbd5e1)',
                                    borderRadius: '5px',
                                    padding: '6px 14px',
                                    fontSize: '0.8rem',
                                    fontWeight: 600,
                                    cursor: 'pointer'
                                }}
                            >
                                {t('errorBoundary.closeView')}
                            </button>
                        )}
                    </div>
                </div>
            );
        }

        return this.props.children;
    }
}

export default function ErrorBoundary(props) {
    const { t } = useI18n();
    return <ErrorBoundaryInner {...props} t={t} />;
}
