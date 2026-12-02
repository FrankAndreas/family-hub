import { useTranslation } from 'react-i18next';
import { Clock } from './Clock';
import { useNow } from './useNow';
import { localDay, upcomingWeather, weatherIcon } from './format';
import type { Weather } from './types';

const degrees = (value: number) => `${Math.round(value)}°`;

export default function ClockScreen({ weather }: { weather: Weather | null }) {
    const { i18n } = useTranslation();
    const now = useNow(60_000);
    const date = new Intl.DateTimeFormat(i18n.language, { weekday: 'long', day: 'numeric', month: 'long' }).format(now);
    const weekday = (iso: string) => new Intl.DateTimeFormat(i18n.language, { weekday: 'short' }).format(new Date(`${iso}T12:00:00`));
    return (
        <div className="flex h-full flex-col items-center justify-center gap-6 p-10">
            <Clock className="text-[22vw] font-semibold leading-none" />
            <p className="text-5xl">{date}</p>
            {weather && (
                <div className="mt-6 flex items-end gap-14 text-4xl">
                    <p className="flex items-center gap-3 text-6xl">
                        <span aria-hidden="true">{weatherIcon(weather.current.code)}</span>
                        <span>{degrees(weather.current.temperature)}</span>
                    </p>
                    {upcomingWeather(weather.days, localDay(now)).map(day => (
                        <div key={day.date} className="flex flex-col items-center gap-1">
                            <span className="text-muted">{weekday(day.date)}</span>
                            <span aria-hidden="true">{weatherIcon(day.code)}</span>
                            <span className="tabular-nums">{degrees(day.max)} <span className="text-muted">{degrees(day.min)}</span></span>
                            {day.rain !== null && <span className="text-2xl text-muted">💧 {day.rain} %</span>}
                        </div>
                    ))}
                </div>
            )}
        </div>
    );
}
