import { useTranslation } from 'react-i18next';
import { DEFAULT_PERSON_COLOR } from '../person';
import { CornerClock } from './Clock';
import { fitChores, fitDay } from './rotation';
import type { WallToday } from './types';

// What fits below the headings on the iPad, in the size that is read from 2–3 m. The lines are taller than the letters:
// a cut title (truncate) would lose the feet of its g and j
const CHORE_ROWS = 9;
const MEAL_ROWS = 4;

function Chores({ people }: { people: NonNullable<WallToday['chores']> }) {
    const { t } = useTranslation();
    return (
        <section className="min-w-0 flex-1">
            <h2 className="mb-6 text-5xl font-semibold">{t('wall.chores')}</h2>
            <ul className="space-y-2">
                {fitChores(people, CHORE_ROWS).map(({ person, title, more }, i) => (
                    <li key={i} className="flex items-center gap-4 text-4xl leading-12">
                        <span aria-hidden="true" className="h-6 w-6 shrink-0 rounded-full"
                            style={{ backgroundColor: person.color ?? DEFAULT_PERSON_COLOR }} />
                        <span className="w-32 shrink-0 truncate text-muted">{person.name}</span>
                        {title === null
                            ? <span className="min-w-0 truncate">{t('wall.allDone')} <span aria-hidden="true">✓</span></span>
                            : <span className="min-w-0 truncate">{title}</span>}
                        {more > 0 && <span className="shrink-0 text-muted">{t('wall.moreShort', { count: more })}</span>}
                    </li>
                ))}
            </ul>
        </section>
    );
}

function Menu({ days, today }: { days: NonNullable<WallToday['menu']>; today: string }) {
    const { t } = useTranslation();
    return (
        <section className="min-w-0 flex-1">
            <h2 className="mb-6 text-5xl font-semibold">{t('wall.menu')}</h2>
            {days.map(day => {
                const { shown, more } = fitDay(day.meals, MEAL_ROWS);
                return (
                    <div key={day.date} className="mb-6">
                        <h3 className="mb-2 text-3xl text-muted">{day.date === today ? t('wall.today') : t('wall.tomorrow')}</h3>
                        <ul className="space-y-1">
                            {shown.map((meal, i) => (
                                <li key={i} className="flex items-center gap-4 text-4xl leading-12">
                                    <span className="w-40 shrink-0 truncate text-muted">{t(`wall.slots.${meal.slot}`, { defaultValue: meal.slot })}</span>
                                    <span className="min-w-0 truncate">{meal.title}</span>
                                </li>
                            ))}
                            {more > 0 && <li className="text-4xl text-muted">{t('wall.more', { count: more })}</li>}
                        </ul>
                    </div>
                );
            })}
        </section>
    );
}

// Who still has what to do today, and the meals of today and tomorrow (spec 2027-01-01 wall today). A part that is
// missing leaves the whole screen to the other
export default function TodayScreen({ data }: { data: WallToday }) {
    return (
        <div className="relative flex h-full gap-10 p-10 pt-14">
            {data.chores && <Chores people={data.chores} />}
            {data.menu && <Menu days={data.menu} today={data.date} />}
            <CornerClock />
        </div>
    );
}
