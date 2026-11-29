// Every theme of family-hub-theme stays readable (light themes design 2026-11-29): text 4.5:1, control outlines 3:1
// (WCAG AA), measured on the theme's own values in theme/theme.css. Translucent colours are laid over the page (and
// a card over the page) as the browser does. `node scripts/check-theme-contrast.mjs --self-test` checks this checker.
import fs from 'node:fs';
import { fileURLToPath } from 'node:url';

const TEXT = 4.5;
const OUTLINE = 3;
const STATES = ['success', 'danger', 'warning'];

// fg on bg (a role name, or [role, opacity] for a tint of that role over the surface), and the least contrast
const PAIRS = [
    ...['ink', 'muted'].flatMap(fg => ['page', 'surface', 'field'].map(bg => [fg, bg, TEXT])),
    ['on-accent', 'button-from', TEXT],
    ['on-accent', 'button-to', TEXT],
    // Solid fills carry text-page ("today" in the planner is page on accent-2)
    ...['accent', 'accent-2', 'accent-3', ...STATES].map(bg => ['page', bg, TEXT]),
    ...['accent', ...STATES].flatMap(fg => ['page', 'surface'].map(bg => [fg, bg, TEXT])),
    ...STATES.map(state => [state, [state, 0.15], TEXT]),
    ['line-strong', 'surface', OUTLINE],
    ['accent', 'surface', OUTLINE],
];

// { theme: { role: value } } from the [data-theme='…'] blocks
export function themeValues(css) {
    const themes = {};
    for (const [, name, body] of css.matchAll(/\[data-theme='([\w-]+)'\]\s*\{([^}]*)\}/g)) {
        themes[name] = Object.fromEntries([...body.matchAll(/--fh-([\w-]+):\s*([^;]+);/g)].map(m => [m[1], m[2].trim()]));
    }
    return themes;
}

// [r, g, b, a] from #rgb, #rrggbb or rgba()/rgb()
function parse(color) {
    const hex = color.match(/^#([0-9a-f]{3}|[0-9a-f]{6})$/i);
    if (hex) {
        const h = hex[1].length === 3 ? [...hex[1]].map(c => c + c).join('') : hex[1];
        return [0, 2, 4].map(i => parseInt(h.slice(i, i + 2), 16)).concat(1);
    }
    const rgb = color.match(/^rgba?\(([^)]+)\)$/);
    if (rgb) {
        const [r, g, b, a = 1] = rgb[1].split(',').map(Number);
        return [r, g, b, a];
    }
    throw new Error(`not a colour: ${color}`);
}

const over = ([r, g, b, a], [br, bg, bb]) => [r * a + br * (1 - a), g * a + bg * (1 - a), b * a + bb * (1 - a), 1];

function luminance([r, g, b]) {
    const lin = c => (c /= 255) <= 0.03928 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4;
    return 0.2126 * lin(r) + 0.7152 * lin(g) + 0.0722 * lin(b);
}

// Contrast of two opaque colours ([r, g, b, 1] or a colour string)
export function contrast(fg, bg) {
    const [a, b] = [fg, bg].map(c => luminance(typeof c === 'string' ? parse(c) : c)).sort((x, y) => y - x);
    return (a + 0.05) / (b + 0.05);
}

// One theme's background for a pair, as the browser paints it: the page, a card on the page, a tint on a card
function paint(values, bg) {
    const page = parse(values.page);
    const surface = over(parse(values.surface), page);
    if (Array.isArray(bg)) {
        const [role, opacity] = bg;
        const [r, g, b] = parse(values[role]);
        return over([r, g, b, opacity], surface);
    }
    if (bg === 'page') return page;
    return over(parse(values[bg]), bg === 'field' ? surface : page);
}

export function failures(css) {
    return Object.entries(themeValues(css)).flatMap(([theme, values]) => PAIRS.flatMap(([fg, bg, least]) => {
        const ground = paint(values, bg);
        const ratio = contrast(over(parse(values[fg]), ground), ground);
        const name = Array.isArray(bg) ? `${bg[0]} tint` : bg;
        return ratio + 1e-9 < least ? [`${theme}: ${fg} on ${name} ${ratio.toFixed(2)} < ${least}`] : [];
    }));
}

function selfTest() {
    const close = (x, y) => Math.abs(x - y) < 0.02;
    const roles = muted => `[data-theme='t'] { --fh-page: #ffffff; --fh-surface: #ffffff; --fh-field: #ffffff; --fh-ink: #000000;
        --fh-muted: ${muted}; --fh-on-accent: #ffffff; --fh-button-from: #000000; --fh-button-to: #000000; --fh-accent: #000000;
        --fh-accent-2: #000000; --fh-accent-3: #000000; --fh-success: #000000; --fh-danger: #000000; --fh-warning: #000000; --fh-line-strong: #000000; }`;
    const found = failures(roles('#999999'));
    const failed = [
        !close(contrast('#000000', '#ffffff'), 21) && 'black on white is 21',
        !close(contrast('#777777', '#ffffff'), 4.48) && '#777 on white is 4.48',
        // Half black over white is grey 127.5: between #7f7f7f and #808080
        !(() => { const c = contrast(over(parse('rgba(0, 0, 0, 0.5)'), [255, 255, 255, 1]), '#ffffff');
            return c <= contrast('#7f7f7f', '#ffffff') && c >= contrast('#808080', '#ffffff'); })() && 'rgba over white',
        // Light grey text fails on the page, a card and a field, and nothing else does
        !(found.length === 3 && found.every(f => f.startsWith('t: muted on'))) && `three muted failures, got ${JSON.stringify(found)}`,
        failures(roles('#595959')).length !== 0 && 'no failure for #595959',
    ].filter(Boolean);
    if (failed.length) {
        console.error('check-theme-contrast self-test failed:', failed);
        process.exit(1);
    }
    console.log('check-theme-contrast self-test passed');
}

const run = process.argv[1] && fs.realpathSync(fileURLToPath(import.meta.url)) === fs.realpathSync(process.argv[1]);
if (run && process.argv.includes('--self-test')) {
    selfTest();
} else if (run) {
    const found = failures(fs.readFileSync(new URL('../../theme/theme.css', import.meta.url), 'utf-8'));
    if (found.length) {
        console.error(`Theme colours that are hard to read (WCAG AA):\n${found.join('\n')}`);
        process.exit(1);
    }
    console.log('check-theme-contrast passed');
}
