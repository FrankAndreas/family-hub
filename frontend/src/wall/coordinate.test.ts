import { describe, expect, it } from 'vitest';
import { parseCoordinate } from './coordinate';

describe('parseCoordinate', () => {
    it('empty means none', () => expect(parseCoordinate('  ')).toBeNull());
    it('a dot or a comma', () => {
        expect(parseCoordinate('47.38')).toBe(47.38);
        expect(parseCoordinate(' 8,54 ')).toBe(8.54);
        expect(parseCoordinate('-0.5')).toBe(-0.5);
    });
    it('anything else is invalid', () => {
        expect(parseCoordinate('abc')).toBe('invalid');
        expect(parseCoordinate('47.3.8')).toBe('invalid');
        expect(parseCoordinate('Infinity')).toBe('invalid');
        expect(parseCoordinate('1e3')).toBe('invalid');
    });
});
