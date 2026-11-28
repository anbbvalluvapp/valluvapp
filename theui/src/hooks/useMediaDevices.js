import { useState, useRef, useCallback } from 'react';

/**
 * useMediaDevices Hook
 * Provides device capabilities for Microphone (Voice Recognition / Speech-to-Text)
 * and Camera (Video Viewfinder & Snapshot Capture) across smartphone, tablet, and desktop form factors.
 * Adheres to W3C Permissions, Web Speech API, and MediaStream specifications.
 */
export function useMediaDevices() {
    // --- Voice / Speech Recognition State ---
    const [isListening, setIsListening] = useState(false);
    const [speechSupported] = useState(() => {
        return typeof window !== 'undefined' &&
            Boolean(window.SpeechRecognition || window.webkitSpeechRecognition);
    });
    const recognitionRef = useRef(null);

    // --- Camera State ---
    const [cameraActive, setCameraActive] = useState(false);
    const [cameraFacing, setCameraFacing] = useState('environment'); // 'environment' (back) or 'user' (front)
    const streamRef = useRef(null);

    // --- Voice Recognition Methods ---
    const startVoiceInput = useCallback(({ locale = 'en-US', onTranscript, onError, onEnd }) => {
        const SpeechClass = window.SpeechRecognition || window.webkitSpeechRecognition;
        if (!SpeechClass) {
            onError && onError('Speech recognition is not supported in this browser. Please use Chrome, Edge, or Safari.');
            return;
        }

        try {
            if (recognitionRef.current) {
                try { recognitionRef.current.abort(); } catch (_) {}
            }

            const recognition = new SpeechClass();
            recognition.continuous = false;
            recognition.interimResults = true;
            recognition.maxAlternatives = 1;
            // Standardize locale to BCP-47 format (e.g. 'ta-IN', 'en-US')
            recognition.lang = locale ? locale.replace('_', '-') : 'en-US';

            recognition.onstart = () => {
                setIsListening(true);
            };

            recognition.onresult = (event) => {
                let interim = '';
                let final = '';
                for (let i = event.resultIndex; i < event.results.length; ++i) {
                    const transcriptPart = event.results[i][0].transcript;
                    if (event.results[i].isFinal) {
                        final += transcriptPart;
                    } else {
                        interim += transcriptPart;
                    }
                }
                const combined = final || interim;
                if (combined && onTranscript) {
                    onTranscript(combined, Boolean(final));
                }
            };

            recognition.onerror = (event) => {
                console.warn('Speech recognition event error:', event.error);
                let message = 'Microphone error occurred.';
                if (event.error === 'not-allowed' || event.error === 'service-not-allowed') {
                    message = 'Microphone permission denied. Please allow microphone access in your browser settings.';
                } else if (event.error === 'no-speech') {
                    message = 'No speech detected. Please try speaking again.';
                } else if (event.error === 'network') {
                    message = 'Network error during speech recognition.';
                }
                onError && onError(message, event.error);
                setIsListening(false);
            };

            recognition.onend = () => {
                setIsListening(false);
                onEnd && onEnd();
            };

            recognitionRef.current = recognition;
            recognition.start();
        } catch (err) {
            console.error('Failed to start speech recognition:', err);
            setIsListening(false);
            onError && onError(err.message || 'Failed to initialize microphone.');
        }
    }, []);

    const stopVoiceInput = useCallback(() => {
        if (recognitionRef.current) {
            try {
                recognitionRef.current.stop();
            } catch (_) {
                try { recognitionRef.current.abort(); } catch (_) {}
            }
            recognitionRef.current = null;
        }
        setIsListening(false);
    }, []);

    // --- Camera Methods ---
    const startCameraStream = useCallback(async (facing = 'environment') => {
        if (!navigator.mediaDevices || !navigator.mediaDevices.getUserMedia) {
            throw new Error('Camera access is not supported by your browser or environment.');
        }

        // Clean up any existing stream
        if (streamRef.current) {
            streamRef.current.getTracks().forEach(t => t.stop());
            streamRef.current = null;
        }

        const constraints = {
            video: {
                facingMode: { ideal: facing },
                width: { ideal: 1920 },
                height: { ideal: 1080 }
            },
            audio: false
        };

        try {
            const stream = await navigator.mediaDevices.getUserMedia(constraints);
            streamRef.current = stream;
            setCameraActive(true);
            setCameraFacing(facing);
            return stream;
        } catch (err) {
            // Fallback for laptops/desktops where 'environment' facingMode doesn't exist
            if (facing === 'environment') {
                try {
                    const fallbackStream = await navigator.mediaDevices.getUserMedia({ video: true, audio: false });
                    streamRef.current = fallbackStream;
                    setCameraActive(true);
                    setCameraFacing('user');
                    return fallbackStream;
                } catch (fallbackErr) {
                    throw fallbackErr;
                }
            }
            throw err;
        }
    }, []);

    const stopCameraStream = useCallback(() => {
        if (streamRef.current) {
            streamRef.current.getTracks().forEach(track => {
                try { track.stop(); } catch (_) {}
            });
            streamRef.current = null;
        }
        setCameraActive(false);
    }, []);

    const capturePhotoFromVideo = useCallback((videoElement) => {
        if (!videoElement || !videoElement.videoWidth) {
            throw new Error('Video feed is not ready for capture.');
        }

        const canvas = document.createElement('canvas');
        canvas.width = videoElement.videoWidth;
        canvas.height = videoElement.videoHeight;
        const ctx = canvas.getContext('2d');
        ctx.drawImage(videoElement, 0, 0, canvas.width, canvas.height);

        // Quality 0.85 balances crisp OCR/detail with compact memory footprint
        const dataUrl = canvas.toDataURL('image/jpeg', 0.85);
        return {
            dataUrl,
            width: canvas.width,
            height: canvas.height,
            timestamp: Date.now()
        };
    }, []);

    const toggleCameraFacing = useCallback(async () => {
        const nextFacing = cameraFacing === 'environment' ? 'user' : 'environment';
        return startCameraStream(nextFacing);
    }, [cameraFacing, startCameraStream]);

    return {
        // Voice
        speechSupported,
        isListening,
        startVoiceInput,
        stopVoiceInput,

        // Camera
        cameraActive,
        cameraFacing,
        startCameraStream,
        stopCameraStream,
        capturePhotoFromVideo,
        toggleCameraFacing
    };
}

