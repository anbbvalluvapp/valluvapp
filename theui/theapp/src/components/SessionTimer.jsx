import React, { useState, useEffect, useRef } from 'react';

export default function SessionTimer({ expiresAt, onExpire }) {
    const onExpireRef = useRef(onExpire);
    onExpireRef.current = onExpire;

    const calcRemaining = () => {
        if (!expiresAt) return 0;
        return Math.max(0, Math.floor((expiresAt - Date.now()) / 1000));
    };

    const [secondsLeft, setSecondsLeft] = useState(calcRemaining);

    useEffect(() => {
        setSecondsLeft(calcRemaining());
    }, [expiresAt]);

    useEffect(() => {
        if (!expiresAt) return undefined;
        const tick = () => {
            const rem = calcRemaining();
            setSecondsLeft(rem);
            if (rem <= 0 && onExpireRef.current) {
                onExpireRef.current();
            }
        };

        const interval = setInterval(tick, 1000);
        return () => clearInterval(interval);
    }, [expiresAt]);

    const mm = String(Math.floor(Math.max(0, secondsLeft) / 60)).padStart(2, '0');
    const ss = String(Math.max(0, secondsLeft) % 60).padStart(2, '0');

    return (
        <span className="session-timer-text">
            {mm}:{ss}
        </span>
    );
}
