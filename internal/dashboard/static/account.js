'use strict';

// The account page: your mess API key, MCP tokens and password.

$('keyIcon').append(svgEl(icon('ingot')));
$('tokIcon').append(svgEl(icon('coin')));
$('pwIcon').append(svgEl(icon('check')));
$('suIcon').append(svgEl(icon('paper')));
$('rsIcon').append(svgEl(icon('check')));

const when = (iso) => {
  const t = new Date(iso);
  return !iso || t.getFullYear() < 2000 ? 'never' : t.toLocaleString('en-GB', { day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit', hourCycle: 'h23' });
};

function showErr(id, e) {
  const p = $(id);
  p.textContent = e ? plainError(e).message : '';
  p.hidden = !e;
}

let waLinked = null; // null = loading, false = unlinked, true = linked, 'error' = check failed
let messKeySet = null;
let canStoreKeys = null;

// Reserve the single filled primary CTA for the first incomplete setup step:
// Link WhatsApp first, else Save key (if the server can store keys), else all maintenance actions stay quiet.
function syncPrimaryAction() {
  $('waLink').classList.toggle('primary', waLinked === false);
  $('keySave').classList.toggle('primary', (waLinked === true || waLinked === 'error') && messKeySet === false && canStoreKeys === true);
}

// Keep at most one inline confirmation panel open at a time.
let activeConfirm = null;
let confirmSeq = 0;
let pendingTokensReload = false;
let pendingSignupsReload = false;

function isBusyConfirmInside(container) {
  return !!(activeConfirm && activeConfirm.busy && container && container.contains(activeConfirm.node));
}

function flushPendingReloads() {
  if (pendingTokensReload) {
    pendingTokensReload = false;
    loadTokens().catch(() => {});
  }
  if (pendingSignupsReload) {
    pendingSignupsReload = false;
    loadSignups().catch(() => {});
  }
}

function closeConfirm(restoreFocus) {
  if (!activeConfirm) return;
  const c = activeConfirm;
  activeConfirm = null;
  document.removeEventListener('keydown', c.onKey);
  if (c.row) c.row.classList.remove('confirm-open');
  if (c.trigger) c.trigger.removeAttribute('aria-expanded');
  for (const [el_, wasDisabled] of c.disabledControls) {
    if (!wasDisabled) el_.disabled = false;
  }
  c.node.remove();
  if (restoreFocus && c.trigger && c.trigger.isConnected && !c.trigger.hidden && !c.trigger.disabled) {
    c.trigger.focus();
  }
}

function closeConfirmInside(container) {
  if (activeConfirm && container && container.contains(activeConfirm.node)) {
    closeConfirm(false);
  }
}

function openInlineConfirm({ trigger, anchor, row, colSpan, disableWhileOpen = [], message, confirmLabel, onConfirm }) {
  if (activeConfirm && activeConfirm.busy) return;
  const same = activeConfirm && activeConfirm.trigger === trigger && activeConfirm.message === message;
  closeConfirm(false);
  if (same) {
    if (trigger && trigger.isConnected && !trigger.hidden && !trigger.disabled) trigger.focus();
    return;
  }

  const panel = el('div', 'inline-confirm');
  const msg = el('p', 'inline-confirm-msg', message);
  msg.id = `inlineConfirmMsg-${++confirmSeq}`;
  panel.setAttribute('role', 'group');
  panel.setAttribute('aria-labelledby', msg.id);
  const acts = el('div', 'inline-confirm-acts');
  const go = el('button', 'btn small danger', confirmLabel);
  go.type = 'button';
  const cancel = el('button', 'btn small', 'Cancel');
  cancel.type = 'button';
  acts.append(go, cancel);
  panel.append(msg, acts);

  let node = panel;
  if (row) {
    const tr = el('tr', 'confirm-row');
    const td = el('td');
    td.colSpan = colSpan;
    td.append(panel);
    tr.append(td);
    row.classList.add('confirm-open');
    row.after(tr);
    node = tr;
  } else {
    anchor.after(panel);
  }

  const disabledControls = [];
  for (const ctrl of disableWhileOpen) {
    if (!ctrl) continue;
    disabledControls.push([ctrl, !!ctrl.disabled]);
    ctrl.disabled = true;
  }

  if (trigger) trigger.setAttribute('aria-expanded', 'true');

  const state = { trigger, row, node, message, disabledControls, busy: false, onKey: null };
  state.onKey = (e) => {
    if (e.key !== 'Escape' || state.busy) return;
    e.preventDefault();
    closeConfirm(true);
  };
  document.addEventListener('keydown', state.onKey);
  activeConfirm = state;

  cancel.addEventListener('click', () => {
    if (!state.busy) closeConfirm(true);
  });

  go.addEventListener('click', async () => {
    if (state.busy) return;
    state.busy = true;
    go.disabled = true;
    cancel.disabled = true;
    try {
      await onConfirm();
    } finally {
      state.busy = false;
      if (activeConfirm === state) {
        const active = document.activeElement;
        const shouldRestore = !active || active === document.body || state.node.contains(active);
        closeConfirm(shouldRestore);
      }
      flushPendingReloads();
    }
  });

  cancel.focus();
}

async function paintMe() {
  const m = await me();
  $('who').textContent = m.name;
  $('pwUser').value = m.name;
  $('noSecret').hidden = m.can_store_keys;
  $('keyMeta').replaceChildren(m.mess_key_set ? el('b', '', 'saved') : el('span', 'red', 'not set'));
  $('key').placeholder = m.mess_key_set ? 'Paste a new key to replace it' : 'Paste your mess API key';
  $('keyClear').hidden = !m.mess_key_set;
  if (!m.mess_key_set && activeConfirm && !activeConfirm.busy && activeConfirm.trigger === $('keyClear')) closeConfirm(false);
  $('scopeAdminOpt').hidden = m.role !== 'admin';
  $('resetBox').hidden = m.role !== 'admin';
  messKeySet = !!m.mess_key_set;
  canStoreKeys = !!m.can_store_keys;
  syncPrimaryAction();
  if (m.role !== 'admin' && activeConfirm && !activeConfirm.busy && activeConfirm.trigger === $('rsGo')) closeConfirm(false);
}

async function refreshMe() {
  mePromise = null;
  await paintMe();
}

$('keyForm').addEventListener('submit', async (e) => {
  e.preventDefault();
  if (activeConfirm && activeConfirm.trigger === $('keyClear')) {
    if (activeConfirm.busy) return;
    closeConfirm(false);
  }
  showErr('keyErr');
  try {
    await send('PUT', 'api/mess-key', { key: $('key').value });
    $('key').value = '';
    await refreshMe();
  } catch (x) { showErr('keyErr', x); }
});

$('keyClear').addEventListener('click', () => {
  openInlineConfirm({
    trigger: $('keyClear'),
    anchor: $('keyForm'),
    message: 'Remove your saved mess API key? Your meals page and the portal MCP tools stop working until you add one again.',
    confirmLabel: 'Remove key',
    onConfirm: async () => {
      showErr('keyErr');
      try {
        await send('DELETE', 'api/mess-key');
        await refreshMe();
      } catch (x) { showErr('keyErr', x); }
    },
  });
});

async function loadTokens(opts = {}) {
  const body = $('tokBody');
  if (!opts.force && isBusyConfirmInside(body)) {
    pendingTokensReload = true;
    return;
  }
  const r = await fetch('api/mcp-tokens', { cache: 'no-store' });
  if (r.status === 401) return toLogin();
  const ts = await r.json();
  if (!opts.force && isBusyConfirmInside(body)) {
    pendingTokensReload = true;
    return;
  }
  const active = ts.filter((t) => !t.revoked);
  $('tokMeta').replaceChildren(el('b', '', String(active.length)), ` active`);
  $('tokens').hidden = !ts.length;
  closeConfirmInside(body);
  body.replaceChildren();
  for (const t of ts) {
    const tr = el('tr', t.revoked ? 'revoked' : '');
    // The scopes sit under the label, so a phone still sees them without a column of their own.
    const name = el('div', 'tok-name');
    const tags = el('div', 'scope-tags');
    for (const sc of (t.scopes || ['read', 'sell'])) {
      tags.append(el('span', `scope-tag scope-${sc}`, sc));
    }
    name.append(el('span', t.label ? '' : 'dim', t.label || '(no label)'), tags);
    const nameCell = el('td');
    nameCell.append(name);
    tr.append(nameCell, el('td', 'mono', `${t.prefix}…`), el('td', 'when', when(t.created_at)), el('td', 'when', when(t.last_used)));
    const td = el('td');
    if (t.revoked) td.append(el('span', 'dim', 'revoked'));
    else {
      const b = el('button', 'btn small', 'Revoke');
      b.type = 'button';
      b.addEventListener('click', () => {
        openInlineConfirm({
          trigger: b,
          row: tr,
          colSpan: 5,
          message: `Revoke "${t.label || t.prefix}"? Agents using it lose access right away.`,
          confirmLabel: 'Revoke',
          onConfirm: async () => {
            showErr('tokErr');
            try {
              await send('DELETE', `api/mcp-tokens/${t.id}`);
              pendingTokensReload = false;
              await loadTokens({ force: true });
            } catch (x) { showErr('tokErr', x); }
          },
        });
      });
      td.append(b);
    }
    tr.append(td);
    body.append(tr);
  }
}

$('tokForm').addEventListener('submit', async (e) => {
  e.preventDefault();
  showErr('tokErr');
  const scopes = [...document.querySelectorAll('#scopeGrid input[name="scope"]:checked')]
    .filter((i) => !i.closest('[hidden]'))
    .map((i) => i.value);
  if (!scopes.length) return showErr('tokErr', new Error('Pick at least one scope.'));
  try {
    const t = await send('POST', 'api/mcp-tokens', { label: $('label').value, scopes });
    const m = await me();
    $('label').value = '';
    for (const box of document.querySelectorAll('#scopeGrid input[name="scope"]')) {
      box.checked = box.value === 'read' || box.value === 'sell';
    }
    $('freshTok').textContent = t.token;
    $('freshCmd').textContent = `claude mcp add --transport http messwa ${m.mcp_url} --header "Authorization: Bearer ${t.token}"`;
    $('fresh').hidden = false;
    loadTokens();
  } catch (x) { showErr('tokErr', x); }
});

// Admins approve or decline sign-ups here. Requests come first, then
// accounts still setting up.
let signupEvents = null;

async function loadSignups(opts = {}) {
  const m = await me();
  if (m.role !== 'admin') return;
  // The server pushes an event whenever someone signs up, asks, or is
  // decided on, and the list reloads right away.
  if (!signupEvents && typeof EventSource !== 'undefined') {
    signupEvents = new EventSource('api/account-events');
    signupEvents.addEventListener('account', () => loadSignups().catch(() => {}));
  }
  const body = $('suBody');
  if (!opts.force && isBusyConfirmInside(body)) {
    pendingSignupsReload = true;
    return;
  }
  const r = await fetch('api/signups', { cache: 'no-store' });
  if (!r.ok) return;
  const us = await r.json();
  if (!opts.force && isBusyConfirmInside(body)) {
    pendingSignupsReload = true;
    return;
  }
  $('signupsBox').hidden = false;
  const asked = us.filter((u) => u.status === 'requested').length;
  $('suMeta').replaceChildren(el('b', '', String(asked)), ' waiting');
  closeConfirmInside(body);
  body.replaceChildren();
  if (!us.length) {
    const tr = el('tr');
    const td = el('td', 'dim empty', 'Nobody is waiting.');
    td.colSpan = 3;
    tr.append(td);
    body.append(tr);
    return;
  }
  for (const u of us) {
    const tr = el('tr');
    const state = u.status === 'requested'
      ? `asked ${when(u.since)}`
      : `still setting up${u.mess_key_set ? '' : ', no mess key yet'}`;
    tr.append(el('td', '', u.name), el('td', u.status === 'requested' ? '' : 'dim', state));
    const td = el('td');
    let approveBtn = null;
    for (const [label, decision, cls] of [['Approve', 'approve', 'btn small approve'], ['Decline', 'decline', 'btn small']]) {
      const b = el('button', cls, label);
      b.type = 'button';
      if (decision === 'approve') approveBtn = b;
      b.addEventListener('click', async () => {
        if (decision === 'decline') {
          openInlineConfirm({
            trigger: b,
            row: tr,
            colSpan: 3,
            disableWhileOpen: approveBtn ? [approveBtn] : [],
            message: `Decline ${u.name}? They won't be able to ask again.`,
            confirmLabel: 'Decline',
            onConfirm: async () => {
              showErr('suErr');
              try {
                await send('POST', `api/signups/${encodeURIComponent(u.name)}/decline`);
                pendingSignupsReload = false;
                await loadSignups({ force: true });
              } catch (x) { showErr('suErr', x); }
            },
          });
          return;
        }
        showErr('suErr');
        try { await send('POST', `api/signups/${encodeURIComponent(u.name)}/${decision}`); loadSignups(); } catch (x) { showErr('suErr', x); }
      });
      td.append(b);
    }
    tr.append(td);
    body.append(tr);
  }
}

$('rsName').addEventListener('input', () => {
  if (activeConfirm && !activeConfirm.busy && activeConfirm.trigger === $('rsGo')) closeConfirm(false);
});

$('rsForm').addEventListener('submit', (e) => {
  e.preventDefault();
  if (activeConfirm && activeConfirm.busy) return;
  showErr('rsErr');
  $('rsFresh').hidden = true;
  const name = $('rsName').value.trim();
  if (!name) return;
  openInlineConfirm({
    trigger: $('rsGo'),
    anchor: $('rsForm'),
    message: `Reset the password for ${name}? Their old one stops working right away.`,
    confirmLabel: 'Reset password',
    onConfirm: async () => {
      $('rsGo').disabled = true;
      try {
        const d = await send('POST', `api/users/${encodeURIComponent(name)}/reset-password`);
        $('rsMsg').textContent = `Send this to ${d.name}. It's shown once, and they can change it on their Account page.`;
        $('rsPw').textContent = d.password;
        $('rsFresh').hidden = false;
        $('rsName').value = '';
      } catch (x) { showErr('rsErr', x); } finally { $('rsGo').disabled = false; }
    },
  });
});

$('pwForm').addEventListener('submit', async (e) => {
  e.preventDefault();
  showErr('pwErr');
  $('pwOk').hidden = true;
  if ($('pwNew').value !== $('pwAgain').value) return showErr('pwErr', new Error("The new passwords don't match."));
  try {
    await send('POST', 'api/password', { current: $('pwOld').value, new: $('pwNew').value });
    for (const id of ['pwOld', 'pwNew', 'pwAgain']) $(id).value = '';
    $('pwOk').hidden = false;
  } catch (x) { showErr('pwErr', x); }
});

$('logout').addEventListener('click', signOut);

paintMe().then(() => Promise.all([loadTokens(), loadSignups()])).catch(() => {});

$('waIcon').append(svgEl(icon('coin')));

let waTimer = null;

async function whatsappStatus() {
  try {
    const response = await fetch('api/whatsapp', { cache: 'no-store' });
    if (!response.ok) {
      const d = await response.json().catch(() => ({}));
      throw new Error((d && d.error) || httpError(response.status, "Couldn't check WhatsApp status."));
    }
    const device = await parseJSON(response, "Couldn't check WhatsApp status.");
    $('waStatus').textContent = device.linked
      ? (device.connected ? 'Linked and connected.' : 'Linked, reconnecting…')
      : device.pairing
        ? (device.qr ? 'On your phone open WhatsApp, then Settings, Linked devices, Link a device, and scan this.' : 'Getting a QR code…')
        : 'Not linked.';
    $('waMeta').replaceChildren(device.linked ? el('b', '', 'linked') : el('span', 'red', 'not linked'));
    $('waQR').hidden = !device.qr;
    if (device.qr) $('waQR').src = device.qr;
    $('waLink').hidden = device.linked;
    $('waLink').disabled = device.pairing;
    $('waUnlink').hidden = !device.linked;
    waLinked = !!device.linked;
    syncPrimaryAction();
    if (!device.linked && activeConfirm && !activeConfirm.busy && activeConfirm.trigger === $('waUnlink')) closeConfirm(false);
    showErr('waErr', device.error ? new Error(device.error) : null);
    // Poll while the QR is up (it rotates) or the link is settling.
    const busy = device.pairing || (device.linked && !device.connected);
    if (busy && !waTimer) waTimer = setInterval(whatsappStatus, 3000);
    if (!busy && waTimer) { clearInterval(waTimer); waTimer = null; }
  } catch (error) {
    waLinked = 'error';
    syncPrimaryAction();
    showErr('waErr', error);
  }
}

$('waLink').onclick = async () => {
  showErr('waErr');
  $('waLink').disabled = true;
  try { await send('POST', 'api/whatsapp', {}); } catch (error) { showErr('waErr', error); }
  await whatsappStatus();
};

$('waUnlink').onclick = () => {
  openInlineConfirm({
    trigger: $('waUnlink'),
    anchor: $('waUnlink').parentElement,
    message: 'Unlink your WhatsApp? Your running sales will stop.',
    confirmLabel: 'Unlink',
    onConfirm: async () => {
      showErr('waErr');
      try {
        await send('DELETE', 'api/whatsapp');
        await whatsappStatus();
      } catch (error) {
        waLinked = 'error';
        syncPrimaryAction();
        showErr('waErr', error);
      }
    },
  });
};

whatsappStatus();
