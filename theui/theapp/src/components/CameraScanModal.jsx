import React, { useEffect, useRef, useState } from 'react';
import { useMediaDevices } from '../hooks/useMediaDevices.js';
import { useI18n } from '../services/i18n.jsx';

export default function CameraScanModal({ isOpen, onClose, onCapture }) {
    const { t } = useI18n();
    const tRef = useRef(t);
    tRef.current = t;
    const videoRef = useRef(null);
    const fileFallbackRef = useRef(null);
    const [cameraError, setCameraError] = useState('');
    const [isCapturing, setIsCapturing] = useState(false);

    const {
        cameraActive,
        cameraFacing,
        startCameraStream,
        stopCameraStream,
        capturePhotoFromVideo,
        toggleCameraFacing
    } = useMediaDevices();

    useEffect(() => {
        let mounted = true;
        if (isOpen) {
            setCameraError('');
            startCameraStream('environment')
                .then(stream => {
                    if (mounted && videoRef.current) {
                        videoRef.current.srcObject = stream;
                        videoRef.current.play().catch(e => console.warn('Video play interrupted:', e));
                    }
                })
                .catch(err => {
                    if (!mounted) return;
                    console.warn('Camera stream request failed:', err);
                    let msg = tRef.current('camera.errorAccess');
                    if (err.name === 'NotAllowedError' || err.name === 'PermissionDeniedError') {
                        msg = tRef.current('camera.errorDenied');
                    } else if (err.name === 'NotFoundError' || err.name === 'DevicesNotFoundError') {
                        msg = tRef.current('camera.errorNotFound');
                    } else if (err.name === 'NotReadableError' || err.name === 'TrackStartError') {
                        msg = tRef.current('camera.errorInUse');
                    }
                    setCameraError(msg);
                });
        }

        return () => {
            mounted = false;
            stopCameraStream();
        };
    }, [isOpen, startCameraStream, stopCameraStream]);

    if (!isOpen) return null;

    const handleTakeSnapshot = () => {
        if (!videoRef.current) return;
        setIsCapturing(true);
        try {
            const photo = capturePhotoFromVideo(videoRef.current);
            stopCameraStream();
            onCapture && onCapture(photo);
            onClose && onClose();
        } catch (err) {
            console.error('Snapshot capture failed:', err);
            setCameraError(t('camera.errorSnapshot'));
        } finally {
            setIsCapturing(false);
        }
    };

    const handleSwitchCamera = async () => {
        try {
            const stream = await toggleCameraFacing();
            if (videoRef.current) {
                videoRef.current.srcObject = stream;
                videoRef.current.play().catch(e => console.warn(e));
            }
        } catch (err) {
            console.warn('Camera switch failed:', err);
        }
    };

    const handleFileFallbackChange = (e) => {
        const file = e.target.files && e.target.files[0];
        if (!file) return;

        const reader = new FileReader();
        reader.onload = (evt) => {
            const dataUrl = evt.target.result;
            onCapture && onCapture({
                dataUrl,
                fileName: file.name,
                fileSize: file.size,
                timestamp: Date.now()
            });
            onClose && onClose();
        };
        reader.readAsDataURL(file);
    };

    return (
        <div className="camera-modal-overlay" onClick={onClose}>
            <div className="camera-modal-container" onClick={(e) => e.stopPropagation()}>
                <div className="camera-modal-header">
                    <div style={{ display: 'flex', alignItems: 'center', gap: '8px', fontWeight: 700, fontSize: '14px' }}>
                        <span>📷</span>
                        <span>{t('camera.title')}</span>
                    </div>
                    <button
                        className="camera-close-btn"
                        onClick={onClose}
                        title={t('camera.closeTitle')}
                        aria-label={t('camera.closeTitle')}
                    >
                        ✕
                    </button>
                </div>

                <div className="camera-viewport-wrapper">
                    {cameraError ? (
                        <div className="camera-error-box">
                            <div style={{ fontSize: '32px', marginBottom: '8px' }}>⚠️</div>
                            <div style={{ fontWeight: 600, marginBottom: '6px' }}>{t('camera.unavailableTitle')}</div>
                            <div style={{ fontSize: '12px', color: 'var(--text-secondary)', marginBottom: '16px', lineHeight: 1.4 }}>
                                {cameraError}
                            </div>
                            <button
                                className="btn"
                                style={{ width: 'auto', padding: '8px 16px', fontSize: '13px' }}
                                onClick={() => fileFallbackRef.current && fileFallbackRef.current.click()}
                            >
                                {t('camera.chooseFileFallback')}
                            </button>
                        </div>
                    ) : (
                        <div style={{ position: 'relative', width: '100%', height: '100%', overflow: 'hidden' }}>
                            <video
                                ref={videoRef}
                                playsInline
                                autoPlay
                                muted
                                className="camera-video-stream"
                            />
                            {/* Scanning Guide Reticle Overlay */}
                            <div className="camera-reticle">
                                <div className="camera-reticle-corner top-left" />
                                <div className="camera-reticle-corner top-right" />
                                <div className="camera-reticle-corner bottom-left" />
                                <div className="camera-reticle-corner bottom-right" />
                            </div>
                        </div>
                    )}
                </div>

                <div className="camera-modal-footer">
                    {!cameraError && (
                        <button
                            type="button"
                            className="camera-aux-btn"
                            onClick={handleSwitchCamera}
                            title={t('camera.switchCameraTitle')}
                        >
                            🔄 {cameraFacing === 'environment' ? t('camera.rear') : t('camera.front')}
                        </button>
                    )}

                    <input
                        type="file"
                        accept="image/*"
                        capture="environment"
                        ref={fileFallbackRef}
                        style={{ display: 'none' }}
                        onChange={handleFileFallbackChange}
                    />

                    <button
                        type="button"
                        className="camera-aux-btn"
                        onClick={() => fileFallbackRef.current && fileFallbackRef.current.click()}
                        title={t('camera.pickFileTitle')}
                    >
                        {t('camera.fileBtn')}
                    </button>

                    {!cameraError && (
                        <button
                            type="button"
                            className="camera-capture-trigger"
                            onClick={handleTakeSnapshot}
                            disabled={isCapturing}
                            title={t('camera.takeSnapshotTitle')}
                        >
                            <span className="camera-capture-inner" />
                        </button>
                    )}
                </div>
            </div>
        </div>
    );
}

