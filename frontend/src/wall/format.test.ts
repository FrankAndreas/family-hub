import { describe, expect, it } from 'vitest';
import { eventTime, hhmm, weatherIcon } from './format';
import type { WallEvent } from './types';

const timed = (start: Date, end: Date): WallEvent => ({
    title: 'x', start: start.toISOString(), end: end.toISOString(), all_day: false, colors: [],
});

describe('eventTime', () => {
    it('all day', () => {
        expect(eventTime({ title: 'x', start: '2026-12-02', end: '2026-12-04', all_day: true, colors: [] }, '2026-12-03'))
            .toEqual({ kind: 'allDay' });
    });
    it('the start on its own day', () => {
        expect(eventTime(timed(new Date(2026, 11, 2, 7, 5), new Date(2026, 11, 2, 8)), '2026-12-02'))
            .toEqual({ kind: 'at', time: '07:05' });
    });
    it('the end on the next day', () => {
        expect(eventTime(timed(new Date(2026, 11, 2, 23), new Date(2026, 11, 3, 1, 30)), '2026-12-03'))
            .toEqual({ kind: 'until', time: '01:30' });
    });
});

describe('hhmm', () => {
    it('24 h with leading zeros', () => expect(hhmm(new Date(2026, 11, 2, 8, 4))).toBe('08:04'));
});

describe('weatherIcon', () => {
    it('maps WMO codes', () => {
        expect(weatherIcon(0)).toBe('☀️');
        expect(weatherIcon(3)).toBe('☁️');
        expect(weatherIcon(63)).toBe('🌧️');
        expect(weatherIcon(73)).toBe('🌨️');
        expect(weatherIcon(95)).toBe('⛈️');
        expect(weatherIcon(1234)).toBe('🌡️');
    });
});
