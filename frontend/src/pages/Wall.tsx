import axios from 'axios';
import { useCallback, useEffect, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { applyTheme } from 'family-hub-theme';
import api from '../api';
import { applyLanguage } from '../i18n';
import CalendarScreen from '../wall/CalendarScreen';
import { Clock } from '../wall/Clock';
import { useNow } from '../wall/useNow';
import ClockScreen from '../wall/ClockScreen';
import { useNightlyReload } from '../wall/nightlyReload';
import PhotoScreen from '../wall/PhotoScreen';
import TodayScreen from '../wall/TodayScreen';
import { localDay, pickDays } from '../wall/format';
import { buildCycle, holdUntil, isNight, wakeUntil } from '../wall/rotation';
import type { WallConfig, WallDay, WallToday, Weather } from '../wall/types';

const MINUTE = 60_000;

// Asks the backend every so often. A failed request keeps what was shown (the NAS restarting); a 404 ("nothing to
// show": no planner, no location, no photos) drops it, so its screen leaves the rotation
function usePoll<T>(url: string, everyMs: number, enabled = true): T | null {
    const [data, setData] = useState<T | null>(null);
    useEffect(() => {
        if (!enabled) return;
        let current = true;
        const load = () => api.get<T>(url).then(
            res => { if (current) setData(res.data); },
            err => { if (current && axios.isAxiosError(err) && err.response?.status === 404) setData(null); },
        );
        load();
        const timer = window.setInterval(load, everyMs);
        return () => { current = false; window.clearInterval(timer); };
    }, [url, everyMs, enabled]);
    return enabled ? data : null;
}

const probe = () => api.get('/api/wall/config');

// The wall (spec 2026-12-02 wall view): no login, view only. Rotates calendar → chores & menu → clock & weather → a round of photos;
// a tap holds the screen for a while; at night dim or black, a tap wakes it for 2 minutes
export default function Wall() {
    const { t } = useTranslation();
    const now = useNow(15_000);
    const today = localDay(now);
    const cfg = usePoll<WallConfig>('/api/wall/config', 5 * MINUTE);
    // Asked again as soon as the date changes (the day in the address; the backend goes by its own clock)
    const events = usePoll<{ days: WallDay[] }>(`/api/wall/events?day=${today}`, 5 * MINUTE, cfg?.screens.calendar ?? false);
    const days = useMemo(() => pickDays(events?.days ?? [], today), [events, today]);
    const chores = usePoll<WallToday>(`/api/wall/today?day=${today}`, 5 * MINUTE, cfg?.screens.today ?? false);
    // Yesterday's answer says nothing of today (after midnight, while the hub can't be reached)
    const todayData = chores?.date === today ? chores : null;
    const weather = usePoll<Weather>('/api/wall/weather', 30 * MINUTE, cfg?.screens.weather ?? false);
    const photos = usePoll<{ ids: string[] }>('/api/wall/photos', 30 * MINUTE, cfg?.screens.photos ?? false);
    const photoIds = useMemo(() => photos?.ids ?? [], [photos]);
    const [pos, setPos] = useState(0);
    const [cursor, setCursor] = useState(0);
    const [hold, setHold] = useState(0);
    const [wake, setWake] = useState(0);
    useNightlyReload(probe);

    useEffect(() => {
        if (!cfg) return;
        applyTheme(cfg.theme);
        applyLanguage(cfg.language);
    }, [cfg]);

    const cycle = useMemo(
        () => (cfg ? buildCycle(cfg, { calendar: days.today !== null, today: todayData !== null, photos: photoIds.length }) : []),
        [cfg, days, todayData, photoIds.length],
    );
    const slot = cycle.length ? cycle[pos % cycle.length] : null;
    const night = cfg !== null && now.getTime() >= wake && isNight(now, cfg.night_from, cfg.night_to);

    const advance = useCallback(() => {
        setPos(p => {
            const next = p + 1;
            // A new round: the next photos in the (shuffled) list
            if (cycle.length && next % cycle.length === 0) {
                setCursor(c => c + cycle.filter(s => s.screen.kind === 'photo').length);
            }
            return next;
        });
    }, [cycle]);

    useEffect(() => {
        if (!slot || night) return;
        const delay = Math.max(slot.seconds * 1000, hold - Date.now());
        const timer = window.setTimeout(advance, delay);
        return () => window.clearTimeout(timer);
    }, [slot, pos, night, hold, advance]);

    // The next photo comes from the browser's cache when its turn comes
    const photoAt = (index: number) => (photoIds.length ? photoIds[(cursor + index) % photoIds.length] : null);
    const nextSlot = cycle.length ? cycle[(pos + 1) % cycle.length] : null;
    const nextPhoto = nextSlot?.screen.kind === 'photo' ? photoAt(nextSlot.screen.index) : null;
    useEffect(() => {
        if (nextPhoto) new Image().src = `/api/wall/photos/${nextPhoto}`;
    }, [nextPhoto]);

    const tap = () => {
        if (!cfg) return;
        if (night) setWake(wakeUntil(Date.now()));
        else setHold(holdUntil(Date.now(), cfg.hold_minutes));
    };

    let screen = <ClockScreen weather={weather} />;
    if (night) {
        screen = cfg?.night_style === 'dim'
            ? <div className="flex h-full items-center justify-center wall-black"><Clock className="wall-night-clock text-[14vw]" /></div>
            : <div className="wall-black h-full" />;
    } else if (slot?.screen.kind === 'calendar' && days.today) {
        screen = <CalendarScreen today={days.today} tomorrow={days.tomorrow} />;
    } else if (slot?.screen.kind === 'today' && todayData) {
        screen = <TodayScreen data={todayData} />;
    } else if (slot?.screen.kind === 'photo') {
        const id = photoAt(slot.screen.index);
        if (id) screen = <PhotoScreen key={id} id={id} onError={advance} />;
    }

    return (
        <main aria-label={t('wall.label')} onClick={tap} className="fixed inset-0 cursor-default select-none overflow-hidden">
            {screen}
        </main>
    );
}
