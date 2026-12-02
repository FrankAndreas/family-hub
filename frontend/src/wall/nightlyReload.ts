import { useEffect } from 'react';

// The wall reloads itself once a night, around 03:00, to pick up a new version (as the planner's wall). Only once the
// hub answers: a reload while the NAS is off would leave Safari's error page instead of the last loaded screens
export const RELOAD_HOUR = 3;
const CHECK_MS = 60_000;

const day = (moment: Date) => new Date(moment.getFullYear(), moment.getMonth(), moment.getDate()).getTime();

export function reloadDue(loaded: Date, now: Date): boolean {
    return day(now) > day(loaded) && now.getHours() >= RELOAD_HOUR;
}

export function useNightlyReload(probe: () => Promise<unknown>) {
    useEffect(() => {
        const loaded = new Date();
        let trying = false;
        const timer = window.setInterval(() => {
            if (trying || !reloadDue(loaded, new Date())) return;
            trying = true;
            probe().then(() => window.location.reload(), () => {}).finally(() => { trying = false; });
        }, CHECK_MS);
        return () => window.clearInterval(timer);
    }, [probe]);
}
