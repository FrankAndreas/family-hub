import { describe, expect, it } from 'vitest';
import { eventTime, hhmm, localDay, pickDays, upcomingWeather, weatherIcon } from './format';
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
            .toEqual({ kind: 'at', time: '07:05', end: '08:00' });
    });
    it('no end when the event has no duration', () => {
        const at = new Date(2026, 11, 2, 7, 5);
        expect(eventTime(timed(at, at), '2026-12-02')).toEqual({ kind: 'at', time: '07:05' });
    });
    it('continues when it ends on a later day', () => {
        expect(eventTime(timed(new Date(2026, 11, 2, 23), new Date(2026, 11, 3, 1, 30)), '2026-12-02'))
            .toEqual({ kind: 'at', time: '23:00', continues: true });
    });
    it('all day on a middle day of a multi-day timed event', () => {
        expect(eventTime(timed(new Date(2026, 11, 4, 10), new Date(2026, 11, 6, 18)), '2026-12-05'))
            .toEqual({ kind: 'allDay' });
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

describe('pickDays', () => {
    const day = (date: string) => ({ date, events: [] });
    it('today and tomorrow as sent', () => {
        expect(pickDays([day('2026-12-02'), day('2026-12-03')], '2026-12-02'))
            .toEqual({ today: day('2026-12-02'), tomorrow: day('2026-12-03') });
    });
    it("after midnight, yesterday's answer shows its second day as today", () => {
        expect(pickDays([day('2026-12-02'), day('2026-12-03')], '2026-12-03'))
            .toEqual({ today: day('2026-12-03'), tomorrow: null });
    });
    it('nothing when the answer is older', () => {
        expect(pickDays([day('2026-12-01'), day('2026-12-02')], '2026-12-03')).toEqual({ today: null, tomorrow: null });
    });
});

describe('upcomingWeather', () => {
    const d = (date: string) => ({ date, code: 0, max: 1, min: 0, rain: null });
    it('the next three days after today', () => {
        const days = ['2026-12-02', '2026-12-03', '2026-12-04', '2026-12-05'].map(d);
        expect(upcomingWeather(days, '2026-12-02').map(x => x.date)).toEqual(['2026-12-03', '2026-12-04', '2026-12-05']);
        expect(upcomingWeather(days, '2026-12-03').map(x => x.date)).toEqual(['2026-12-04', '2026-12-05']);
    });
});

describe('localDay', () => {
    it('the local date', () => expect(localDay(new Date(2026, 11, 2, 23, 59))).toBe('2026-12-02'));
});
