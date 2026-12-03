import type { WallDay, WallEvent, Weather } from './types';

const two = (n: number) => String(n).padStart(2, '0');
export const hhmm = (moment: Date) => `${two(moment.getHours())}:${two(moment.getMinutes())}`;
export const localDay = (moment: Date) => `${moment.getFullYear()}-${two(moment.getMonth() + 1)}-${two(moment.getDate())}`;

export type EventTime =
    | { kind: 'allDay' }
    | { kind: 'at'; time: string; end?: string; continues?: true }
    | { kind: 'until'; time: string };

// What stands before an event's title on a day: its start (with its end that day, or that it goes on to a later day),
// until when (begun on an earlier day), or all day (an all-day entry, or a middle day of one that runs over several
// days)
export function eventTime(event: WallEvent, day: string): EventTime {
    if (event.all_day) return { kind: 'allDay' };
    const start = new Date(event.start);
    const end = new Date(event.end);
    if (localDay(start) === day) {
        if (localDay(end) !== day) return { kind: 'at', time: hhmm(start), continues: true };
        return end > start ? { kind: 'at', time: hhmm(start), end: hhmm(end) } : { kind: 'at', time: hhmm(start) };
    }
    if (localDay(end) === day) return { kind: 'until', time: hhmm(end) };
    return { kind: 'allDay' };
}

// Today and tomorrow out of the answer by their dates, not their places: after midnight, until the next answer comes
// (or while the hub can't be reached), yesterday's answer still holds today; an older one holds nothing
export function pickDays(days: WallDay[], today: string): { today: WallDay | null; tomorrow: WallDay | null } {
    const index = days.findIndex(day => day.date === today);
    if (index < 0) return { today: null, tomorrow: null };
    return { today: days[index], tomorrow: days[index + 1] ?? null };
}

// The forecast's next three days after today (the answer may be from yesterday)
export const upcomingWeather = (days: Weather['days'], today: string) => days.filter(day => day.date > today).slice(0, 3);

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
