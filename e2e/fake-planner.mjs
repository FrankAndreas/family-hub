// A stand-in for the family planner, for the browser tests of the Go backend and the contract check
// (scripts/contract-check.sh): /api/events and /api/calendars for the wall, with invented events. Today has a long title,
// tomorrow more events than fit, as the fake planner in serve.py. It must be asked for today and tomorrow in this
// machine's time zone; anything else is a 400.
// It listens on this machine alone (127.0.0.1). ALSO_AT: a further address, for a hub in a container: its network's gateway.
// PORT: another port than 8111. EXTRA_EVENTS=1: also events of every other sort, for the contract check.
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

// With this machine's offset at that moment, as Python's isoformat writes it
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

// Two calendars of one colour, one without, one unknown; all day, over midnight, without length, in UTC, of other days;
// and what the wall must not show (place, description)
const EXTRA_CALENDARS = [...CALENDARS, { id: 2, color: '#2563eb', name: 'Schule' }, { id: 3, color: null }, { id: 4, color: '#f59e0b' }];
const extraEvents = () => [
    event('Ferien', isoDate(day(-3)), isoDate(day(5)), { all_day: true, calendar_ids: [1, 2, 4] }),
    event('Geburtstag Muster', isoDate(day(1)), isoDate(day(2)), { all_day: true, calendar_ids: [99] }),
    event('Nur gestern', isoDate(day(-1)), isoDate(day(0)), { all_day: true }),
    event('Ünterwegs über Nacht', at(0, 22), at(1, 6, 30), { calendar_ids: [4, 3, 4] }),
    event('Ohne Länge', at(0, 18), at(0, 18), { calendar_ids: [] }),
    event('In UTC', new Date(day(1).getTime() + 12 * 3_600_000).toISOString(), new Date(day(1).getTime() + 13 * 3_600_000).toISOString()),
    event('Ohne Zone', `${isoDate(day(0))}T07:15:00`, `${isoDate(day(0))}T07:45:00`),
    event('Übermorgen', at(2, 9), at(2, 10)),
    event('Endet um Mitternacht', at(-1, 22), at(0, 0)),
    event('<b>Zahnarzt</b> & "Co"', at(0, 9), at(0, 10), { location: 'Beispielweg 1', description: 'geheim' }),
];

function answer(request, response) {
    const url = new URL(request.url, 'http://localhost');
    const extra = process.env.EXTRA_EVENTS === '1';
    let status = 200, body;
    if (url.pathname === '/health') body = { status: 'ok' };
    else if (url.pathname === '/api/calendars') body = extra ? EXTRA_CALENDARS : CALENDARS;
    else if (url.pathname === '/api/events' && url.search === `?from=${isoDate(day(0))}&to=${isoDate(day(2))}`)
        body = extra ? [...events(), ...extraEvents()] : events();
    else [status, body] = [400, { detail: 'not what the hub asks' }];
    response.writeHead(status, { 'Content-Type': 'application/json' }).end(JSON.stringify(body));
}

for (const address of ['127.0.0.1', process.env.ALSO_AT].filter(Boolean)) http.createServer(answer).listen(PORT, address);
