import type { PersonChores, WallConfig } from './types';

// What the wall shows, and for how long (spec 2026-12-02 wall view; 2027-01-01 wall today): calendar → chores & menu → clock & weather → a round of photos

export type Screen = { kind: 'calendar' } | { kind: 'today' } | { kind: 'clock' } | { kind: 'photo'; index: number };
export interface Slot { screen: Screen; seconds: number }

export const WAKE_MS = 2 * 60_000;
export const HOLD_STEP_MS = 60_000;

// A screen without content is left out; the clock always stays (without weather if there is none)
export function buildCycle(cfg: WallConfig, have: { calendar: boolean; today: boolean; photos: number }): Slot[] {
    const cycle: Slot[] = [];
    if (have.calendar) cycle.push({ screen: { kind: 'calendar' }, seconds: cfg.calendar_seconds });
    if (have.today) cycle.push({ screen: { kind: 'today' }, seconds: cfg.today_seconds });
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
export function fitDay<T>(events: T[], maxRows: number): { shown: T[]; more: number } {
    if (events.length <= maxRows) return { shown: events, more: 0 };
    const shown = events.slice(0, maxRows - 1);
    return { shown, more: events.length - shown.length };
}

export interface ChoreRow { person: PersonChores; title: string | null; more: number }

// A line per open chore, one (without a title) for who has done all. When that is more than maxRows, everybody keeps a
// line and the rest is dealt out in turn; a person's last line then says how many more they have
export function fitChores(people: PersonChores[], maxRows: number): ChoreRow[] {
    const rows = people.map(() => 1);
    let left = maxRows - people.length;
    for (let dealt = true; left > 0 && dealt;) {
        dealt = false;
        people.forEach((person, i) => {
            if (left > 0 && rows[i] < person.open.length) {
                rows[i]++;
                left--;
                dealt = true;
            }
        });
    }
    return people.flatMap((person, i): ChoreRow[] => {
        if (person.open.length === 0) return [{ person, title: null, more: 0 }];
        return person.open.slice(0, rows[i]).map((title, j) => (
            { person, title, more: j === rows[i] - 1 ? person.open.length - rows[i] : 0 }
        ));
    });
}

export const wakeUntil = (now: number) => now + WAKE_MS;
export const holdUntil = (now: number, holdMinutes: number) => now + holdMinutes * HOLD_STEP_MS;
