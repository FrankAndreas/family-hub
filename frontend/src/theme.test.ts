import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { applyTheme, DEFAULT_THEME, THEMES } from 'family-hub-theme';

// family-hub-theme's applyTheme: the page's data-theme and the remembered choice, in node with small stubs
function stubPage(storage: { setItem: (k: string, v: string) => void; getItem: (k: string) => string | null }) {
    const element = { dataset: {} as Record<string, string> };
    vi.stubGlobal('document', { documentElement: element });
    vi.stubGlobal('localStorage', storage);
    return element;
}

describe('applyTheme', () => {
    let saved: Record<string, string>;
    let html: { dataset: Record<string, string> };

    beforeEach(() => {
        saved = {};
        html = stubPage({ setItem: (k, v) => { saved[k] = v; }, getItem: k => saved[k] ?? null });
    });
    afterEach(() => vi.unstubAllGlobals());

    it('applies and remembers a known theme', () => {
        expect(THEMES).toEqual(['aurora', 'light', 'pastel']);
        expect(applyTheme('pastel')).toBe('pastel');
        expect(html.dataset.theme).toBe('pastel');
        expect(applyTheme('aurora')).toBe('aurora');
        expect(html.dataset.theme).toBe('aurora');
        expect(saved['family-theme']).toBe('aurora');
    });

    it('falls back to the default for unknown or no theme', () => {
        expect(DEFAULT_THEME).toBe('aurora');
        expect(applyTheme('daely')).toBe('aurora');
        expect(applyTheme(null)).toBe('aurora');
        expect(applyTheme(undefined)).toBe('aurora');
        expect(html.dataset.theme).toBe('aurora');
    });

    it('still applies the theme when storage is blocked', () => {
        html = stubPage({ setItem: () => { throw new Error('blocked'); }, getItem: () => { throw new Error('blocked'); } });
        expect(applyTheme('aurora')).toBe('aurora');
        expect(html.dataset.theme).toBe('aurora');
    });
});

// The phone's browser bar takes the theme's --fh-theme-color (light themes design 2026-11-29)
describe('applyTheme and the browser bar', () => {
    afterEach(() => vi.unstubAllGlobals());

    function stubWithMeta(meta: { content: string } | null) {
        const element = { dataset: {} as Record<string, string> };
        vi.stubGlobal('document', { documentElement: element, querySelector: () => meta });
        vi.stubGlobal('localStorage', { setItem: () => undefined, getItem: () => null });
        vi.stubGlobal('getComputedStyle', () => ({ getPropertyValue: (name: string) => (name === '--fh-theme-color' ? ' #fbf7f1' : '') }));
    }

    it('sets theme-color from the theme', () => {
        const meta = { content: '#0f172a' };
        stubWithMeta(meta);
        applyTheme('pastel');
        expect(meta.content).toBe('#fbf7f1');
    });

    it('does nothing without a theme-color tag', () => {
        stubWithMeta(null);
        expect(() => applyTheme('pastel')).not.toThrow();
    });
});
