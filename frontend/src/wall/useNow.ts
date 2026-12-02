import { useEffect, useState } from 'react';

// The time, re-rendered every few seconds only where it's used
export function useNow(everyMs = 5000): Date {
    const [now, setNow] = useState(() => new Date());
    useEffect(() => {
        const timer = window.setInterval(() => setNow(new Date()), everyMs);
        return () => window.clearInterval(timer);
    }, [everyMs]);
    return now;
}
