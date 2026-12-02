// A latitude or longitude as typed in the wall settings: empty is "no weather", a decimal number (dot or comma) is a
// coordinate, anything else must be refused rather than saved as "no weather" (JSON turns NaN into null)
export function parseCoordinate(typed: string): number | null | 'invalid' {
    const value = typed.trim().replace(',', '.');
    if (value === '') return null;
    return /^-?\d+(\.\d+)?$/.test(value) ? Number(value) : 'invalid';
}
