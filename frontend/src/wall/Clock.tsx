import { hhmm } from './format';
import { useNow } from './useNow';

export function Clock({ className }: { className?: string }) {
    const now = useNow();
    return <span className={`tabular-nums ${className ?? ''}`}>{hhmm(now)}</span>;
}

// In a corner of the calendar and photo screens
export function CornerClock() {
    return <Clock className="absolute right-4 top-3 wall-badge rounded-control px-3 py-1 text-3xl font-semibold" />;
}
