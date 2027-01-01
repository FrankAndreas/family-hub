// A stand-in for the family planner, for the browser tests: /api/events and /api/calendars for the wall, with invented
// events; and for the chore app (/chores) and the meal planner (/meals), whose /api/wall want the key "e2e". Today has a long title, tomorrow more events than fit. It must be asked for today and tomorrow in this
// machine's time zone; anything else is a 400.
// It listens on this machine alone (127.0.0.1). ALSO_AT: a further address, for a hub in a container: its network's gateway.
// PORT: another port than 8111.
import http from 'node:http';

const PORT = Number(process.env.PORT ?? 8111);
const pad = n => String(n).padStart(2, '0');

function day(offset) {
    const d = new Date();
    d.setHours(0, 0, 0, 0);
    d.setDate(d.getDate() + offset);
    return d;
}
const isoDate = d => `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`;

// With this machine's offset at that moment, as the planner writes it
function at(offset, hour, minute = 0) {
    const d = day(offset);
    d.setHours(hour, minute);
    const east = -d.getTimezoneOffset();
    const zone = `${east < 0 ? '-' : '+'}${pad(Math.floor(Math.abs(east) / 60))}:${pad(Math.abs(east) % 60)}`;
    return `${isoDate(d)}T${pad(d.getHours())}:${pad(d.getMinutes())}:00${zone}`;
}

const event = (title, start, end, more = {}) => ({ title, start, end, all_day: false, calendar_ids: [1], ...more });

const CALENDARS = [{ id: 1, color: '#2563eb' }];
const events = () => [
    event('Elternabend in der Schule mit einem Titel, der nie auf eine Zeile passt, auch nicht im Querformat', at(0, 18), at(0, 19)),
    ...Array.from({ length: 9 }, (_, i) => event(`Termin ${i}`, at(1, 8 + i), at(1, 9 + i))),
];

const LONG = 'Die ganze Küche aufräumen, den Boden wischen und danach noch das Altglas wegbringen';
const chores = () => ({
    date: isoDate(day(0)),
    people: [
        { name: 'Lena', color: '#dc2626', open: [LONG, ...Array.from({ length: 9 }, (_, i) => `Ämtli ${i}`)] },
        { name: 'Mama', color: null, open: [] },
        { name: 'Max', color: '#16a34a', open: ['Abfall'] },
    ],
});
const meals = () => ({
    days: [
        { date: isoDate(day(0)), meals: [{ slot: 'lunch', title: 'Resten' }, { slot: 'dinner', title: 'Älplermagronen' }] },
        { date: isoDate(day(1)), meals: [{ slot: 'dinner', title: 'Gemüsesuppe' }] },
    ],
});
const APPS = { '/chores/api/wall': chores, '/meals/api/wall': meals };

function answer(request, response) {
    const url = new URL(request.url, 'http://localhost');
    let status = 200, body;
    if (url.pathname === '/health') body = { status: 'ok' };
    else if (APPS[url.pathname] && request.headers['x-wall-key'] === 'e2e') body = APPS[url.pathname]();
    else if (url.pathname === '/api/calendars') body = CALENDARS;
    else if (url.pathname === '/api/events' && url.search === `?from=${isoDate(day(0))}&to=${isoDate(day(2))}`)
        body = events();
    else [status, body] = [400, { detail: 'not what the hub asks' }];
    response.writeHead(status, { 'Content-Type': 'application/json' }).end(JSON.stringify(body));
}

for (const address of ['127.0.0.1', process.env.ALSO_AT].filter(Boolean)) http.createServer(answer).listen(PORT, address);
