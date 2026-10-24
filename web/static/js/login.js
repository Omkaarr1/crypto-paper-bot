// Sign-in page (Neon Auth through the firm's server, see internal/auth):
// one click on "Continue with Google", or a one-time code emailed to an
// allowed address as the fallback.
import { html, raw, icon } from "./ui.js";

// Google's "G" mark, as its sign-in buttons show it.
const GOOGLE = `<svg viewBox="0 0 48 48" aria-hidden="true"><path fill="#EA4335" d="M24 9.5c3.54 0 6.71 1.22 9.21 3.6l6.85-6.85C35.9 2.38 30.47 0 24 0 14.62 0 6.51 5.38 2.56 13.22l7.98 6.19C12.43 13.72 17.74 9.5 24 9.5z"/><path fill="#4285F4" d="M46.98 24.55c0-1.57-.15-3.09-.38-4.55H24v9.02h12.94c-.58 2.96-2.26 5.48-4.78 7.18l7.73 6c4.51-4.18 7.09-10.36 7.09-17.65z"/><path fill="#FBBC05" d="M10.53 28.59c-.48-1.45-.76-2.99-.76-4.59s.27-3.14.76-4.59l-7.98-6.19C.92 16.46 0 20.12 0 24c0 3.88.92 7.54 2.56 10.78l7.97-6.19z"/><path fill="#34A853" d="M24 48c6.48 0 11.93-2.13 15.89-5.81l-7.73-6c-2.15 1.45-4.92 2.3-8.16 2.3-6.26 0-11.57-4.22-13.47-9.91l-7.98 6.19C6.51 42.62 14.62 48 24 48z"/></svg>`;

async function call(path, body) {
  const r = await fetch(`/api/auth/${path}`, { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body) });
  const out = await r.json().catch(() => ({}));
  if (!r.ok) throw new Error(out.error || r.statusText);
  return out;
}

export function renderLogin(status = {}) {
  const firm = status.firm || "Trading Firm";
  const error = new URLSearchParams(location.search).get("login_error");
  if (error) history.replaceState(null, "", location.pathname + location.hash);
  document.title = `Sign in · ${firm}`;
  document.body.innerHTML = String(html`
  <div class="login">
    <section class="card login-card">
      <div class="login-mark">${icon("layers")}</div>
      <h1>${firm}</h1>
      <p class="text-2">Sign in to your dashboard</p>
      <div class="login-error" id="error" ${error ? "" : "hidden"}>${error || ""}</div>
      <a class="btn google" id="google" href="/api/auth/google">${raw(GOOGLE)}<span>Continue with Google</span></a>

      <button class="login-link" id="use-code">Email me a code instead</button>
      <form id="f-email" class="login-form" hidden>
        <input class="input" id="email" type="email" autocomplete="email" required placeholder="Your email">
        <button class="btn" type="submit">${icon("mail")}<span>Send code</span></button>
      </form>
      <form id="f-code" class="login-form" hidden>
        <div class="small text-2">Enter the 6-digit code sent to <b id="code-to"></b></div>
        <input class="input code" id="code" inputmode="numeric" autocomplete="one-time-code" pattern="[0-9]{6}" maxlength="6" required placeholder="••••••">
        <button class="btn primary" type="submit"><span>Sign in</span></button>
        <button class="login-link" type="button" id="resend">Send a new code</button>
      </form>
      <div class="login-note small muted">Only approved accounts can sign in.</div>
    </section>
  </div>`);

  const $ = (id) => document.getElementById(id);
  let email = "";
  const fail = (msg) => {
    $("error").textContent = msg;
    $("error").hidden = !msg;
  };
  // busy disables a form's button while its request runs.
  const busy = async (form, fn) => {
    const b = form.querySelector("button[type=submit]");
    b.disabled = true;
    try { fail(""); await fn(); } catch (err) { fail(err.message); } finally { b.disabled = false; }
  };
  const sendCode = () => call("send-code", { email }).then(() => {
    $("code-to").textContent = email;
    $("f-email").hidden = true;
    $("f-code").hidden = false;
    $("code").focus();
  });

  $("google").onclick = () => $("google").classList.add("busy");
  $("use-code").onclick = () => {
    $("use-code").hidden = true;
    $("f-email").hidden = false;
    $("email").focus();
  };
  $("f-email").onsubmit = (e) => {
    e.preventDefault();
    email = $("email").value.trim().toLowerCase();
    busy($("f-email"), sendCode);
  };
  $("f-code").onsubmit = (e) => {
    e.preventDefault();
    busy($("f-code"), async () => {
      await call("verify", { email, code: $("code").value.trim() });
      location.replace("/");
    });
  };
  $("resend").onclick = () => busy($("f-code"), sendCode);
}
