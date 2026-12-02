import { describe, expect, it } from 'vitest';
import { RELOAD_HOUR, reloadDue } from './nightlyReload';

describe('reloadDue', () => {
    const loaded = new Date(2026, 10, 6, 20, 0);
    it('after 03:00 the next night', () => {
        expect(RELOAD_HOUR).toBe(3);
        expect(reloadDue(loaded, new Date(2026, 10, 7, 3, 1))).toBe(true);
    });
    it('not before 03:00', () => {
        expect(reloadDue(loaded, new Date(2026, 10, 7, 2, 59))).toBe(false);
    });
    it('not on the night it was loaded', () => {
        expect(reloadDue(new Date(2026, 10, 7, 3, 30), new Date(2026, 10, 7, 4, 0))).toBe(false);
    });
    it('still due later that day when the NAS was off at 03:00', () => {
        expect(reloadDue(loaded, new Date(2026, 10, 7, 9, 0))).toBe(true);
    });
});
