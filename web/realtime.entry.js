// Entry for `npm run build:web`, which bundles the Neon Realtime browser
// client into web/static/js/vendor/neon-realtime.js (committed, so the Go and
// Docker builds need no Node).
export { createRealtimeClient } from "@neon/realtime/client";
