import { useTranslation } from 'react-i18next';
import { DEFAULT_PERSON_COLOR } from '../person';
import { CornerClock } from './Clock';
import { eventTime } from './format';
import { fitDay } from './rotation';
import type { WallDay } from './types';

const MAX_ROWS = 7;

function Day({ day, label }: { day: WallDay; label: string }) {
    const { t, i18n } = useTranslation();
    const date = new Date(`${day.date}T12:00:00`);
    const heading = new Intl.DateTimeFormat(i18n.language, { weekday: 'short', day: 'numeric', month: 'numeric' }).format(date);
    const { shown, more } = fitDay(day.events, MAX_ROWS);
    return (
        <section className="min-w-0 flex-1">
            <h2 className="mb-6 text-5xl font-semibold">{label} · {heading}</h2>
            {day.events.length === 0 && <p className="text-4xl text-muted">{t('wall.nothing')}</p>}
            <ul className="space-y-4">
                {shown.map((event, i) => {
                    const time = eventTime(event, day.date);
                    return (
                        <li key={`${event.title}-${event.start}-${i}`} className="flex items-center gap-4 text-4xl">
                            <span aria-hidden="true" className="flex w-14 shrink-0 gap-1">
                                {(event.colors.length ? event.colors : [DEFAULT_PERSON_COLOR]).map(color => (
                                    <span key={color} className="inline-block h-6 w-6 rounded-full" style={{ backgroundColor: color }} />
                                ))}
                            </span>
                            <span className="w-52 shrink-0 whitespace-nowrap tabular-nums text-muted">
                                {time.kind === 'allDay' ? t('wall.allDay') : time.kind === 'at' ? time.time : t('wall.until', { time: time.time })}
                            </span>
                            <span className="truncate">{event.title}</span>
                        </li>
                    );
                })}
                {more > 0 && <li className="text-4xl text-muted">{t('wall.more', { count: more })}</li>}
            </ul>
        </section>
    );
}

// Tomorrow is missing only after midnight, while yesterday's answer is all there is: left out rather than shown empty
export default function CalendarScreen({ today, tomorrow }: { today: WallDay; tomorrow: WallDay | null }) {
    const { t } = useTranslation();
    return (
        <div className="relative flex h-full gap-10 p-10 pt-14">
            <Day day={today} label={t('wall.today')} />
            {tomorrow ? <Day day={tomorrow} label={t('wall.tomorrow')} /> : <div className="flex-1" />}
            <CornerClock />
        </div>
    );
}
