'use strict';

// The sign-in page. It's the only page that works without a session.

// nextPage is where to go after signing in, from this page's ?next= and
// #hash. Only one of our own pages, never another site, and only an
// #attn-<id>, #sell=<date|meal> or #extras=<date|meal> hash: a tapped push
// opens a page there, and that should survive a sign-in.
function nextPage(search, hash) {
  const n = new URLSearchParams(search || '').get('next') || '';
  const page = /^[a-z][a-z-]*\.html$/.test(n) ? n : './';
  const keep = /^#(attn-|sell=|extras=)[A-Za-z0-9%._~|-]{1,256}$/.test(hash || '') ? hash : '';
  return page + keep;
}
if (typeof module !== 'undefined') module.exports = { nextPage };

if (typeof document !== 'undefined') {
  $('logo').append(svgEl(icon('coin')));
  $('headIcon').append(svgEl(icon('paper')));

  fetch('api/setup', { cache: 'no-store' }).then((r) => r.json()).then((d) => { $('setup').hidden = !d.needs_admin; }).catch(() => {});

  $('form').addEventListener('submit', async (e) => {
    e.preventDefault();
    const err = $('err');
    err.hidden = true;
    $('go').disabled = true;
    try {
      const r = await fetch('api/login', {
        method: 'POST',
        cache: 'no-store',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ name: $('name').value.trim(), password: $('password').value }),
      });
      const d = await r.json().catch(() => ({}));
      if (!r.ok) {
        throw new Error(d.error || (typeof httpError === 'function'
          ? httpError(r.status, "Couldn't sign you in right now. Try again.")
          : "Couldn't sign you in right now. Try again."));
      }
      // This browser may still hold another account's push subscription.
      // Drop it unless it's this account's; give up after a few seconds.
      await Promise.race([checkPush(true), new Promise((ok) => setTimeout(ok, 3000))]);
      location.href = d.status === 'active' ? nextPage(location.search, location.hash) : 'welcome.html';
    } catch (x) {
      err.textContent = (typeof plainError === 'function'
        ? plainError(x, "Couldn't sign you in right now. Try again.")
        : x).message;
      err.hidden = false;
      $('password').select();
    } finally {
      $('go').disabled = false;
    }
  });
  $('name').focus();
}
