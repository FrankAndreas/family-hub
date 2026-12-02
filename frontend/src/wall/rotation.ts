import type { WallConfig, WallEvent } from './types';

// What the wall shows, and for how long (spec 2026-12-02 wall view): calendar → clock & weather → a round of photos

export type Screen = { kind: 'calendar' } | { kind: 'clock' } | { kind: 'photo'; index: number };
export interface Slot { screen: Screen; seconds: number }

export const WAKE_MS = 2 * 60_000;
export const HOLD_STEP_MS = 60_000;

// A screen without content is left out; the clock always stays (without weather if there is none)
export function buildCycle(cfg: WallConfig, have: { calendar: boolean; photos: number }): Slot[] {
    const cycle: Slot[] = [];
    if (have.calendar) cycle.push({ screen: { kind: 'calendar' }, seconds: cfg.calendar_seconds });
    cycle.push({ screen: { kind: 'clock' }, seconds: cfg.clock_seconds });
    for (let index = 0; index < Math.min(cfg.photos_per_round, have.photos); index++) {
        cycle.push({ screen: { kind: 'photo', index }, seconds: cfg.photo_seconds });
    }
    return cycle;
}

const minutes = (hhmm: string) => {
    const [h, m] = hhmm.split(':').map(Number);
    return h * 60 + m;
};

// Night from `from` up to (not including) `to`; the window may cross midnight. Off when either is unset or both equal
export function isNight(now: Date, from: string | null, to: string | null): boolean {
    if (!from || !to || from === to) return false;
    const current = now.getHours() * 60 + now.getMinutes();
    const start = minutes(from);
    const end = minutes(to);
    return start < end ? current >= start && current < end : current >= start || current < end;
}

// At most maxRows lines for a day: when more come, the last line says "+ n more" instead
export function fitDay(events: WallEvent[], maxRows: number): { shown: WallEvent[]; more: number } {
    if (events.length <= maxRows) return { shown: events, more: 0 };
    const shown = events.slice(0, maxRows - 1);
    return { shown, more: events.length - shown.length };
}

export const wakeUntil = (now: number) => now + WAKE_MS;
export const holdUntil = (now: number, holdMinutes: number) => now + holdMinutes * HOLD_STEP_MS;
