/// <reference types="node" />
import fs from 'node:fs';
import { describe, expect, it } from 'vitest';
import { THEMES } from 'family-hub-theme';

// The package's shape (light themes design 2026-11-29): every theme is a complete set of values, and the lists of
// themes agree, so an app never shows a role missing in one theme. Read from disk: a ?raw CSS import is empty in vitest
const read = (file: string) => fs.readFileSync(new URL(`../../theme/${file}`, import.meta.url), 'utf8');
const css = read('theme.css');
const themeInit = read('theme-init.js');

function block(theme: string): string {
    const start = css.indexOf(`[data-theme='${theme}']`);
    expect(start, `block for ${theme}`).toBeGreaterThanOrEqual(0);
    return css.slice(start, css.indexOf('}', start));
}

const inlineRoles = [...css.slice(css.indexOf('@theme inline'), css.indexOf('}', css.indexOf('@theme inline'))).matchAll(/var\((--fh-[\w-]+)\)/g)]
    .map(m => m[1]);
const ROLES = [...new Set([...inlineRoles, '--fh-page-glow', '--fh-theme-color'])];

describe('family-hub-theme', () => {
    it('every theme defines every role', () => {
        expect(ROLES.length).toBeGreaterThan(20);
        for (const theme of THEMES) {
            const values = block(theme);
            expect(ROLES.filter(role => !values.includes(`${role}:`)), theme).toEqual([]);
        }
    });

    it('light themes say so to the browser', () => {
        for (const theme of ['light', 'pastel']) expect(block(theme)).toContain('color-scheme: light');
    });

    it('theme-init knows the same themes', () => {
        const list = themeInit.match(/var themes = (\[[^\]]*\])/)?.[1];
        expect(JSON.parse((list ?? '[]').replace(/'/g, '"'))).toEqual([...THEMES]);
    });
});

describe('the light themes font', () => {
    it('ships with the package', () => {
        expect(JSON.parse(read('package.json')).files).toContain('fonts');
        expect(fs.existsSync(new URL('../../theme/fonts/nunito-latin.woff2', import.meta.url))).toBe(true);
        expect(fs.existsSync(new URL('../../theme/fonts/OFL.txt', import.meta.url))).toBe(true);
        expect(css).toMatch(/@font-face\s*\{[^}]*font-family: 'Nunito';[^}]*url\('\.\/fonts\/nunito-latin\.woff2'\)/);
        for (const theme of ['light', 'pastel']) expect(block(theme)).toContain("--fh-font-sans: 'Nunito'");
    });
});

describe('theme-init', () => {
    it('paints the browser bar with each theme\'s colour from theme.css', () => {
        const map = themeInit.match(/var colors = (\{[^}]*\})/)?.[1] ?? '{}';
        const colors = JSON.parse(map.replace(/(\w+):/g, '"$1":').replace(/'/g, '"'));
        for (const theme of THEMES) {
            expect(colors[theme], theme).toBe(block(theme).match(/--fh-theme-color:\s*([^;]+);/)?.[1].trim());
        }
    });
});

describe('the light themes font, built', () => {
    it('is never inlined into the CSS (the apps\' CSP has no data: fonts)', () => {
        // Vite inlines assets under build.assetsInlineLimit (4 KiB unless an app raises it; the hub doesn't)
        expect(fs.statSync(new URL('../../theme/fonts/nunito-latin.woff2', import.meta.url)).size).toBeGreaterThan(4096);
        expect(fs.readFileSync(new URL('../vite.config.ts', import.meta.url), 'utf8')).not.toContain('assetsInlineLimit');
    });
});
