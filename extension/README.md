# PT Nexus Cookie Sync Extension

This folder contains a Chrome/Edge MV3 extension that syncs browser cookies to the `server` backend,
and signs in sites whose attendance page is gated by Cloudflare Turnstile.

## Backend APIs used

- `POST /api/auth/login`
- `GET /api/sites/cookie_sync_targets`
- `POST /api/sites/cookie_sync_batch`
- `GET /api/sites/tasks/signin/browser_targets`
- `POST /api/sites/tasks/signin/browser_report`

## Install (unpacked)

1. Open Chrome/Edge extension page.
2. Enable developer mode.
3. Click `Load unpacked`.
4. Select this `extension/` folder.

## Usage

1. Fill API base URL:
   - desktop app (recommended): `http://127.0.0.1:5275`
   - updater direct access on LAN/local machine: `http://<your-host>:5275`
   - HTTPS reverse proxy deployment: `https://<your-domain>`
2. Fill PT Nexus username and password.
3. Click `Login Test`.
4. Click `Sync Cookies`.
5. Grant requested host permissions when prompted.

## Browser sign-in (Cloudflare Turnstile)

Some sites (e.g. OurBits) protect the attendance form with Cloudflare Turnstile. The token can only be
produced by a real browser, so the server cannot submit that form — it marks the site as
`browser_required` and leaves the rest to this extension:

1. The service worker polls `browser_targets` every 2 hours (and on browser start / extension install).
2. For each target it opens the attendance page in a tab. The page solves the challenge and submits
   itself (`TurnstileCallback`); the tab is closed after ~40 s.
3. It then calls `browser_report`, and **the server re-reads the attendance page** to decide the real
   result. The extension never reports success on its own.

The first attempt uses a background tab; if the site still is not signed, the second attempt opens a
foreground tab (some Turnstile widgets only issue a token in a visible tab, and the user may need to
click once). At most two attempts per site per day.

You can also trigger it immediately with the `浏览器代签` button. Background polling needs a stored
password (`Remember password locally`) or a recently refreshed login token.

## Notes

- The extension reads cookies only from the current browser profile.
- Cookie values are not printed in logs/results, only sync status is shown.
- Password is stored only if `Remember password locally` is checked.
- If `ERR_SSL_PROTOCOL_ERROR` appears, your updater is likely HTTP-only. The extension now auto-falls back to `http://` and saves the corrected API base URL.
