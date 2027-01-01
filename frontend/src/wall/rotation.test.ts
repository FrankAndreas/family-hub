import { describe, expect, it } from 'vitest';
import { buildCycle, fitChores, fitDay, HOLD_STEP_MS, holdUntil, isNight, wakeUntil } from './rotation';
import type { WallConfig, WallEvent } from './types';

const cfg: WallConfig = {
    calendar_seconds: 30, today_seconds: 20, clock_seconds: 15, photo_seconds: 8, photos_per_round: 4, hold_minutes: 3,
    night_from: '22:00', night_to: '06:30', night_style: 'dim', theme: 'aurora', language: 'de',
    screens: { calendar: true, today: true, weather: true, photos: true },
};

describe('buildCycle', () => {
    it('is only the clock without calendar and photos', () => {
        expect(buildCycle(cfg, { calendar: false, today: false, photos: 0 })).toEqual([{ screen: { kind: 'clock' }, seconds: 15 }]);
    });
    it('goes calendar, today, clock, then a round of photos', () => {
        expect(buildCycle(cfg, { calendar: true, today: true, photos: 10 })).toEqual([
            { screen: { kind: 'calendar' }, seconds: 30 },
            { screen: { kind: 'today' }, seconds: 20 },
            { screen: { kind: 'clock' }, seconds: 15 },
            { screen: { kind: 'photo', index: 0 }, seconds: 8 },
            { screen: { kind: 'photo', index: 1 }, seconds: 8 },
            { screen: { kind: 'photo', index: 2 }, seconds: 8 },
            { screen: { kind: 'photo', index: 3 }, seconds: 8 },
        ]);
    });
    it('shows fewer photos when there are fewer', () => {
        expect(buildCycle(cfg, { calendar: false, today: false, photos: 2 }).filter(s => s.screen.kind === 'photo')).toHaveLength(2);
    });
});

describe('isNight', () => {
    const at = (h: number, m = 0) => new Date(2026, 11, 2, h, m);
    it('crosses midnight', () => {
        expect(isNight(at(23), '22:00', '06:30')).toBe(true);
        expect(isNight(at(3), '22:00', '06:30')).toBe(true);
        expect(isNight(at(6, 30), '22:00', '06:30')).toBe(false);
        expect(isNight(at(7), '22:00', '06:30')).toBe(false);
        expect(isNight(at(22), '22:00', '06:30')).toBe(true);
    });
    it('within one day', () => {
        expect(isNight(at(13, 30), '13:00', '14:00')).toBe(true);
        expect(isNight(at(15), '13:00', '14:00')).toBe(false);
    });
    it('never when off', () => {
        expect(isNight(at(23), null, null)).toBe(false);
        expect(isNight(at(23), '22:00', '22:00')).toBe(false);
    });
});

describe('fitDay', () => {
    const events: WallEvent[] = Array.from({ length: 7 }, (_, i) => ({
        title: `E${i}`, start: '2026-12-02', end: '2026-12-03', all_day: true, colors: [],
    }));
    it('fits all when there is room', () => {
        expect(fitDay(events.slice(0, 5), 5)).toEqual({ shown: events.slice(0, 5), more: 0 });
    });
    it('keeps the last row for "+ n more"', () => {
        expect(fitDay(events, 5)).toEqual({ shown: events.slice(0, 4), more: 3 });
    });
});

describe('waking and holding', () => {
    it('wakes for 2 minutes and holds for the set minutes', () => {
        expect(wakeUntil(1000)).toBe(1000 + 2 * 60_000);
        expect(holdUntil(1000, 3)).toBe(1000 + 3 * HOLD_STEP_MS);
    });
});

describe('fitChores', () => {
    const person = (name: string, ...open: string[]) => ({ name, color: null, open });
    const lines = (people: ReturnType<typeof person>[], maxRows: number) =>
        fitChores(people, maxRows).map(row => [row.person.name, row.title, row.more]);

    it('a line per chore, and one for who has done all', () => {
        expect(lines([person('Lena', 'A', 'B'), person('Mama'), person('Max', 'C')], 9)).toEqual([
            ['Lena', 'A', 0], ['Lena', 'B', 0], ['Mama', null, 0], ['Max', 'C', 0],
        ]);
    });
    it('exactly full', () => {
        expect(lines([person('Lena', 'A', 'B'), person('Max', 'C')], 3)).toHaveLength(3);
    });
    it('shares the lines when there are too many, and says how many more', () => {
        expect(lines([person('Lena', 'A', 'B', 'C', 'D', 'E'), person('Max', 'F'), person('Mia', 'G', 'H', 'I')], 6)).toEqual([
            ['Lena', 'A', 0], ['Lena', 'B', 0], ['Lena', 'C', 2], ['Max', 'F', 0], ['Mia', 'G', 0], ['Mia', 'H', 1],
        ]);
    });
    it('nobody disappears, even with more people than lines', () => {
        expect(lines([person('Lena', 'A', 'B'), person('Max', 'C'), person('Mia')], 2)).toEqual([
            ['Lena', 'A', 1], ['Max', 'C', 0], ['Mia', null, 0],
        ]);
    });
});
