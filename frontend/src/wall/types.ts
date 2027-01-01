// What the wall's backend answers (backend/internal/api/wall.go)

export interface WallConfig {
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
    language: 'de' | 'en';
    screens: { calendar: boolean; today: boolean; weather: boolean; photos: boolean };
}

export interface WallEvent {
    title: string;
    // A date (YYYY-MM-DD) for all-day entries, else a time with its offset
    start: string;
    end: string;
    all_day: boolean;
    colors: string[];
}

export interface WallDay {
    date: string;
    events: WallEvent[];
}

// Who has chores today; "open" is empty when all are done
export interface PersonChores {
    name: string;
    color: string | null;
    open: string[];
}

// Today's chores and the menu of today and tomorrow; null: that part is missing
export interface WallToday {
    date: string;
    chores: PersonChores[] | null;
    menu: { date: string; meals: { slot: string; title: string }[] }[] | null;
}

export interface Weather {
    current: { temperature: number; code: number };
    days: { date: string; code: number; max: number; min: number; rain: number | null }[];
}
