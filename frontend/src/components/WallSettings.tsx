import { THEMES } from 'family-hub-theme';
import { useState, type FormEvent } from 'react';
import { useTranslation } from 'react-i18next';
import api from '../api';
import { parseCoordinate } from '../wall/coordinate';
import { BUTTON, CARD, ERROR, INPUT } from '../ui';
import { useAction, useResource } from '../useApi';

interface Settings {
    latitude: number | null;
    longitude: number | null;
    calendar_seconds: number;
    today_seconds: number;
    clock_seconds: number;
    photo_seconds: number;
    photos_per_round: number;
    hold_minutes: number;
    night_from: string | null;
    night_to: string | null;
    night_style: 'dim' | 'black';
    theme: string;
}

type NumberField = 'calendar_seconds' | 'today_seconds' | 'clock_seconds' | 'photo_seconds' | 'photos_per_round' | 'hold_minutes';
const NUMBERS: { field: NumberField; min: number; max: number }[] = [
    { field: 'calendar_seconds', min: 5, max: 600 },
    { field: 'today_seconds', min: 5, max: 600 },
    { field: 'clock_seconds', min: 5, max: 600 },
    { field: 'photo_seconds', min: 5, max: 600 },
    { field: 'photos_per_round', min: 1, max: 20 },
    { field: 'hold_minutes', min: 1, max: 60 },
];

// Parents, at home: the wall's place for the weather, how long each screen shows, the night and its theme
// (spec 2026-12-02 wall view)
export default function WallSettings() {
    const { data, error } = useResource<Settings>('/api/wall/settings');
    if (!data) return error ? <p role="alert" className={ERROR}>{error}</p> : null;
    return <WallForm initial={data} />;
}

function WallForm({ initial }: { initial: Settings }) {
    const { t } = useTranslation();
    const [form, setForm] = useState<Settings>(initial);
    // Kept as typed, so a field can be emptied while typing
    const [lat, setLat] = useState(initial.latitude?.toString() ?? '');
    const [lon, setLon] = useState(initial.longitude?.toString() ?? '');
    const [saved, setSaved] = useState(false);
    const save = useAction();

    const set = (change: Partial<Settings>) => { setForm({ ...form, ...change }); setSaved(false); };
    const nightOn = form.night_from !== null;

    const submit = async (e: FormEvent) => {
        e.preventDefault();
        const latitude = parseCoordinate(lat);
        const longitude = parseCoordinate(lon);
        if (latitude === 'invalid' || longitude === 'invalid') {
            save.setError(t('wallSettings.badLocation'));
            setSaved(false);
            return;
        }
        const ok = await save.run(async () => {
            // The hub's answer: the coordinates as kept (rounded)
            const res = await api.put<Settings>('/api/wall/settings', { ...form, latitude, longitude });
            setForm(res.data);
            setLat(res.data.latitude?.toString() ?? '');
            setLon(res.data.longitude?.toString() ?? '');
        });
        setSaved(ok);
    };

    return (
        <section className={`${CARD} space-y-4`}>
            <h2 className="text-xl font-semibold">{t('wallSettings.title')}</h2>
            <p className="text-sm text-muted">{t('wallSettings.intro', { address: `${window.location.origin}/wall` })}</p>
            <form onSubmit={submit} className="space-y-4">
                <fieldset className="space-y-2">
                    <legend className="font-medium">{t('wallSettings.location')}</legend>
                    <p className="text-sm text-muted">{t('wallSettings.locationHint')}</p>
                    <div className="grid grid-cols-2 gap-3">
                        <label className="block">
                            <span className="text-sm">{t('wallSettings.latitude')}</span>
                            <input className={INPUT} inputMode="decimal" value={lat} onChange={e => { setLat(e.target.value); setSaved(false); }} />
                        </label>
                        <label className="block">
                            <span className="text-sm">{t('wallSettings.longitude')}</span>
                            <input className={INPUT} inputMode="decimal" value={lon} onChange={e => { setLon(e.target.value); setSaved(false); }} />
                        </label>
                    </div>
                </fieldset>
                <fieldset className="grid grid-cols-2 gap-3 sm:grid-cols-3">
                    <legend className="mb-2 font-medium">{t('wallSettings.times')}</legend>
                    {NUMBERS.map(({ field, min, max }) => (
                        <label key={field} className="block">
                            <span className="text-sm">{t(`wallSettings.${field}`)}</span>
                            <input className={INPUT} type="number" min={min} max={max} required value={form[field]}
                                onChange={e => set({ [field]: Number(e.target.value) })} />
                        </label>
                    ))}
                </fieldset>
                <fieldset className="space-y-2">
                    <legend className="font-medium">{t('wallSettings.night')}</legend>
                    <label className="flex min-h-11 items-center gap-2">
                        <input type="checkbox" checked={nightOn}
                            onChange={e => set(e.target.checked ? { night_from: '22:00', night_to: '06:30' } : { night_from: null, night_to: null })} />
                        {t('wallSettings.nightOn')}
                    </label>
                    {nightOn && (
                        <div className="grid grid-cols-3 gap-3">
                            <label className="block">
                                <span className="text-sm">{t('wallSettings.nightFrom')}</span>
                                <input className={INPUT} type="time" required value={form.night_from ?? ''} onChange={e => set({ night_from: e.target.value })} />
                            </label>
                            <label className="block">
                                <span className="text-sm">{t('wallSettings.nightTo')}</span>
                                <input className={INPUT} type="time" required value={form.night_to ?? ''} onChange={e => set({ night_to: e.target.value })} />
                            </label>
                            <label className="block">
                                <span className="text-sm">{t('wallSettings.nightStyle')}</span>
                                <select className={INPUT} value={form.night_style} onChange={e => set({ night_style: e.target.value as Settings['night_style'] })}>
                                    <option value="dim">{t('wallSettings.dim')}</option>
                                    <option value="black">{t('wallSettings.black')}</option>
                                </select>
                            </label>
                        </div>
                    )}
                </fieldset>
                {THEMES.length > 1 && (
                    <label className="block">
                        <span className="font-medium">{t('wallSettings.theme')}</span>
                        <select className={INPUT} value={form.theme} onChange={e => set({ theme: e.target.value })}>
                            {THEMES.map(name => <option key={name} value={name}>{t(`themes.${name}`, { defaultValue: name })}</option>)}
                        </select>
                    </label>
                )}
                <button type="submit" className={BUTTON}>{t('wallSettings.save')}</button>
                {saved && <p role="status" className="text-sm text-success">{t('wallSettings.saved')}</p>}
                {save.error && <p role="alert" className={ERROR}>{save.error}</p>}
            </form>
        </section>
    );
}
