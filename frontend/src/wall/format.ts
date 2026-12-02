import type { WallEvent } from './types';

const two = (n: number) => String(n).padStart(2, '0');
export const hhmm = (moment: Date) => `${two(moment.getHours())}:${two(moment.getMinutes())}`;
const isoDay = (moment: Date) => `${moment.getFullYear()}-${two(moment.getMonth() + 1)}-${two(moment.getDate())}`;

export type EventTime = { kind: 'allDay' } | { kind: 'at'; time: string } | { kind: 'until'; time: string };

// What stands before an event's title on a day: all day, its start, or (begun the day before) until when
export function eventTime(event: WallEvent, day: string): EventTime {
    if (event.all_day) return { kind: 'allDay' };
    const start = new Date(event.start);
    if (isoDay(start) === day) return { kind: 'at', time: hhmm(start) };
    return { kind: 'until', time: hhmm(new Date(event.end)) };
}

// WMO weather codes (Open-Meteo) as one emoji: no icon font, no extra requests
export function weatherIcon(code: number): string {
    if (code === 0) return '☀️';
    if (code === 1 || code === 2) return '⛅';
    if (code === 3) return '☁️';
    if (code === 45 || code === 48) return '🌫️';
    if ((code >= 51 && code <= 67) || (code >= 80 && code <= 82)) return '🌧️';
    if ((code >= 71 && code <= 77) || code === 85 || code === 86) return '🌨️';
    if (code >= 95 && code <= 99) return '⛈️';
    return '🌡️';
}
