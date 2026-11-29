# family-hub-theme

The family apps' look, by role: components use `bg-surface`, `text-muted`, `rounded-card`, ... and never palette
colours, so a theme is one set of values here (themes design 2026-11-28 in family-hub). Each person picks their
theme in the hub; the app gets it with the person (`family-hub-client`'s `HubPerson.theme`). Themes: `aurora` (dark,
the default), `light` and `pastel` (since 1.1.0; light themes design 2026-11-29).

## Install

The apps' images have no git and npm can't install a folder of a GitHub archive, so each version is a release asset
(immutable), in `frontend/package.json`:

```json
"family-hub-theme": "https://github.com/FrankAndreas/family-hub/releases/download/theme-v1.1.1/family-hub-theme-1.1.1.tgz"
```

## Use

- CSS entry: `@import "tailwindcss"; @import "family-hub-theme/theme.css";` (sets `body`, `.glass-card`,
  `.btn-primary` and the role utilities).
- `index.html`, first in `<head>`: `<script src="/theme-init.js"></script>`, with
  `"theme:copy": "node -e \"const fs=require('fs');fs.mkdirSync('public',{recursive:true});fs.copyFileSync('node_modules/family-hub-theme/theme-init.js','public/theme-init.js')\""`
  run by `predev` and `prebuild` (and `public/theme-init.js` in `.gitignore`). It shows the remembered theme before the
  page renders; a file, since the apps' Content-Security-Policy allows no inline scripts.
- When the app learns who is logged in: `applyTheme(me.theme)`; on logout or without a login: `applyTheme(null)`.
  Unknown themes (a newer hub) show `aurora`. `applyTheme` also sets `<meta name="theme-color">` (the phone's
  browser bar) from the theme's `--fh-theme-color`, if the page has that tag.
- Keep palette colours out: copy family-hub's `frontend/scripts/check-colors.mjs` into the app's `lint`.

## Roles

Colours (`bg-*`, `text-*`, `border-*`, ..., with opacity like `bg-danger/15`): `page`, `surface`, `surface-strong`,
`field`, `line`, `line-strong`, `ink`, `muted`, `accent`, `accent-2`, `accent-3`, `success`, `danger`, `warning`,
`on-accent` (text on the primary button only; solid `accent` and state fills carry `text-page`), `hover`, `pressed`,
`button-from`, `button-to`. Shapes: `rounded-card`, `rounded-control`,
`shadow-card`, `backdrop-blur-glass`; font `font-sans`. A person's own colour and chart series colours are data, not
roles. Every theme passes `frontend/scripts/check-theme-contrast.mjs` (WCAG AA) in family-hub's lint.

## 1.1.1

A disabled `.btn-primary` is greyed (`pressed` background, `muted` text) instead of half transparent; `theme-init.js`
also sets the browser bar's colour from the first paint. In an app: the version, and no `disabled:opacity-*` on a
`.btn-primary` (Tailwind's utilities win over the theme's components, so it would fade the greyed button again).

## From 1.0.0 to 1.1.0

Bump the URL above. An app whose backend checks theme ids (as the planner's wall theme) adds `light` and `pastel`.
State colours are dark in the light themes (light in Aurora): text on a solid state fill must be `text-page`, not
`text-on-accent` or a fixed colour.

## Font

The light themes (`light`, `pastel`) use Nunito (variable, latin subset; SIL Open Font License, `fonts/OFL.txt`),
shipped in `fonts/` and declared in `theme.css`. The app's bundler emits it as an asset of the app itself, so it loads
from the app's own origin (`default-src 'self'` covers it; no font CDN). An app that links the package from a folder
in development (as the hub with `file:../theme`) must let its dev server serve that folder (Vite `server.fs.allow`).

## A new version

Change `package.json`'s version, merge, then push the tag `theme-v<version>`: the release workflow packs this folder
and attaches the `.tgz` to the release.
