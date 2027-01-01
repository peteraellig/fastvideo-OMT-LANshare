'use strict';
const $ = id => document.getElementById(id);
let current = null, edited = false, accessEdited = false;

const sizeNames = {proxy: 'Proxy 640×360', '720p': '720p', '1080p': '1080p', UHD: 'UHD'};
const codecNames = {h264: 'H.264', h265: 'H.265'};
const fpsNames = {source: 'source fps', 30: 'max. 25/30p'};
const bandwidthNames = {low: 'low', normal: 'normal', high: 'high'};
const bandwidthLabels = {low: 'Low', normal: 'Normal', high: 'High'};
const bandwidthShares = {low: '50 %', normal: '', high: '175 %'};
const round = value => Math.round(value * 10) / 10;
const choices = ['size', 'codec', 'fps', 'bandwidth'];
let ratesEdited = false;

function show(data) {
  $('version').textContent = data.version;
  $('update').classList.toggle('on', !!data.update);   // its place is always kept
  if (data.update) $('update').textContent = `↑ Update ${data.update}`;
  showAddresses(data.addresses);
  for (const key of choices)
    if (document.activeElement !== $(key)) $(key).value = data[key];
  if (!edited) { $('name').value = data.name; $('port').value = data.port; }
  if (!accessEdited) $('access').value = data.access;
  current = data;
  if (data.system) showSystem(data.system);
  const mbit = `up to ${round(data.mbit)} Mbit/s per viewer`;
  $('rate').textContent = mbit;
  // Each choice shows what it sends with the size and codec in use, e.g. "Low (2 Mbit/s · 50 %)".
  for (const option of $('bandwidth').options)
    option.textContent = `${bandwidthLabels[option.value]} (${round(data.bandwidthMbit[option.value])} Mbit/s`
      + `${bandwidthShares[option.value] ? ` · ${bandwidthShares[option.value]}` : ''})`;
  $('summary').textContent = `${sizeNames[data.size]} · ${codecNames[data.codec]} · ${fpsNames[data.fps]} · `
    + `${bandwidthNames[data.bandwidth]}: ${mbit} · ${data.access ? 'with access code' : 'no access code'}`;
  showRates(data);
  $('firewallState').textContent = data.firewall ? `✓ Firewall: port ${data.port} is allowed`
    : `✗ Firewall: no rule for port ${data.port} yet`;
  $('firewallState').className = data.firewall ? 'open' : 'closed';
  $('status').textContent = data.active.map(source => {
    const input = source.input ? `${source.input.width}×${source.input.height}${source.input.scan ? 'i' : 'p'}` : '…';
    const output = source.size ? source.size.join('×') : '…';
    return `${source.name}${source.proxy ? ' (proxy)' : ''}: ${source.viewers} viewer(s), ${input} → ${output}, ${source.fps} fps`;
  }).join('\n') || 'No viewers';
}

// Footer: load of this computer, every value in a fixed-width box so nothing moves.
function showSystem(s) {
  const set = (id, text) => { if ($(id).textContent !== text) $(id).textContent = text; };
  const gb = bytes => (bytes / 2 ** 30).toFixed(1), mbit = value => value.toFixed(1), percent = value => value.toFixed(0);
  const measured = (id, text) => set(id, s.valid ? text : '–');
  measured('cpu', percent(s.cpu));
  measured('cpuOwn', percent(s.cpuOwn));
  measured('netOut', mbit(s.netOut));
  measured('netIn', mbit(s.netIn));
  measured('netOwn', mbit(s.netOwn));
  set('ramUsed', gb(s.ramUsed));
  set('ramTotal', gb(s.ramTotal));
  set('ramOwn', gb(s.ramOwn));
  set('cpuName', s.cpuName.replace(/\((R|TM)\)/g, '').replace(/\s+CPU\b.*$|\s+@.*$/, '').trim());
  $('gpuPart').hidden = !s.gpuName;
  if (s.gpuName) {
    set('gpuName', s.gpuName.replace(/^NVIDIA\s+(GeForce\s+)?/i, ''));
    set('gpu', s.gpu >= 0 ? String(s.gpu) : '–');
    set('encoder', s.encoder >= 0 ? String(s.encoder) : '–');
  }
}

// Rebuilt only when the addresses change, so a "Copied" stays visible through the polling.
let shownAddresses = null;
function showAddresses(list) {
  const key = list.join('\n');
  if (key === shownAddresses) return;
  shownAddresses = key;
  if (!list.length) return $('addresses').replaceChildren('No network address');
  $('addresses').replaceChildren(...list.map(address => {
    const row = document.createElement('div'), text = document.createElement('code'), button = document.createElement('button');
    row.className = 'address';
    text.textContent = address;
    button.textContent = 'Copy';
    button.onclick = async () => {
      button.textContent = await copy(address) ? 'Copied' : 'Failed';
      clearTimeout(button.timer);
      button.timer = setTimeout(() => { button.textContent = 'Copy'; }, 2000);
    };
    row.append(text, button);
    return row;
  }));
}

async function copy(text) {
  try { await navigator.clipboard.writeText(text); return true; } catch {}
  const area = Object.assign(document.createElement('textarea'), {value: text});
  document.body.append(area);
  area.select();
  const done = document.execCommand('copy');
  area.remove();
  return done;
}

// Sources: the same list the iPad sees. Asked every 10 s (each search starts fvb-media twice).
let sources = {sources: [], errors: {}};
async function pollSources() {
  try {
    const response = await fetch('/api/sources');
    if (!response.ok) throw new Error(await response.text());
    sources = await response.json();
    const count = kind => sources.sources.filter(source => source.kind === kind).length;
    const total = sources.sources.length;
    $('sourceCount').textContent = `Found ${total} source${total === 1 ? '' : 's'} (OMT ${count('omt')}, NDI ${count('ndi')})`;
    $('showSources').disabled = total === 0 && !Object.keys(sources.errors).length;
    if ($('sourceWindow').open) fillSources();
  } catch { $('sourceCount').textContent = 'Sources: program not reachable'; }
  setTimeout(pollSources, 10000);
}

function fillSources() {
  $('sourceTitle').textContent = `Sources (${sources.sources.length})`;
  $('sourceList').replaceChildren(...sources.sources.map(source => {
    const row = document.createElement('div'), kind = document.createElement('b');
    kind.textContent = source.kind.toUpperCase();
    row.append(kind, source.name);
    return row;
  }));
  $('sourceNotes').textContent = Object.entries(sources.errors).map(([kind, text]) => `${kind.toUpperCase()}: ${text}`).join('\n');
}

$('showSources').onclick = () => { fillSources(); $('sourceWindow').showModal(); };
$('closeSources').onclick = () => $('sourceWindow').close();
$('sourceWindow').onclick = event => { if (event.target === $('sourceWindow')) $('sourceWindow').close(); };

// Bit rate table: one row per picture size, one column per codec; the one in use has a thick frame.
function showRates(data) {
  const body = $('rates').tBodies[0];
  if (!body.rows.length)
    for (const size of Object.keys(sizeNames)) {
      const row = body.insertRow();
      row.insertCell().textContent = sizeNames[size];
      for (const codec of Object.keys(codecNames)) {
        const input = Object.assign(document.createElement('input'),
          {type: 'number', step: '0.1', min: data.minRate, max: data.maxRate, inputMode: 'decimal'});
        input.dataset.key = `${codec}/${size}`;
        input.oninput = () => { ratesEdited = true; $('ratesState').textContent = 'Not saved yet'; };
        row.insertCell().append(input);
      }
    }
  for (const input of body.querySelectorAll('input')) {
    if (!ratesEdited) input.value = data.rates[input.dataset.key];
    input.classList.toggle('active', input.dataset.key === `${data.codec}/${data.size}`);
  }
}

function rateInputs() { return [...$('rates').querySelectorAll('input')]; }

$('defaultRates').onclick = () => {
  for (const input of rateInputs()) input.value = current.defaultRates[input.dataset.key];
  ratesEdited = true;
  $('ratesState').textContent = 'Defaults filled in, not saved yet';
};

$('saveRates').onclick = async () => {
  const rates = {};
  for (const input of rateInputs()) rates[input.dataset.key] = Number(input.value);
  $('settingsMessage').textContent = '';
  try {
    await call(post({rates}));
    ratesEdited = false;
    $('ratesState').textContent = 'Saved';
    setTimeout(() => { if (!ratesEdited) $('ratesState').textContent = ''; }, 2000);
  } catch (error) { $('settingsMessage').textContent = error.message; }
};

$('openSettings').onclick = () => { $('settingsMessage').textContent = ''; $('settingsWindow').showModal(); };
$('closeSettings').onclick = () => $('settingsWindow').close();
$('settingsWindow').onclick = event => { if (event.target === $('settingsWindow')) $('settingsWindow').close(); };
$('settingsWindow').onclose = () => {
  // Unsaved entries are dropped: the next status shows what is in use.
  edited = ratesEdited = accessEdited = false;
  $('accessState').textContent = '';
  $('ratesState').textContent = '';
};

async function call(options) {
  const response = await fetch('/api/setup', options);
  if (!response.ok) throw new Error(await response.text());
  show(await response.json());
}

$('update').onclick = () => fetch('/api/update', {method: 'POST', headers: {'Content-Type': 'application/json'}, body: '{}'}).catch(() => {});

async function poll() {
  try { await call(); } catch { $('status').textContent = 'Program not reachable'; }
  setTimeout(poll, 2000);
}

const post = body => ({method: 'POST', headers: {'Content-Type': 'application/json'}, body: JSON.stringify(body)});
const failed = error => { $('settingsMessage').textContent = error.message; };

for (const key of choices)
  $(key).onchange = () => {
    $(key).blur();
    $('settingsMessage').textContent = '';
    call(post({[key]: $(key).value})).catch(failed);
  };

$('name').oninput = $('port').oninput = () => { edited = true; };
$('saveAddress').onclick = async () => {
  const port = Number($('port').value), name = $('name').value.trim().toLowerCase();
  $('settingsMessage').textContent = '';
  try {
    const moved = port !== current.port;
    await call(post({name, port}));
    edited = false;
    if (moved) location.href = `http://localhost:${port}/setup`;
  } catch (error) { failed(error); }
};

$('access').oninput = () => { accessEdited = true; $('accessState').textContent = 'Not saved yet'; };
$('saveAccess').onclick = async () => {
  $('settingsMessage').textContent = '';
  const code = $('access').value.trim();
  if (code && code.length < 4) {
    $('accessState').textContent = '✗ At least 4 characters';
    return;
  }
  try {
    await call(post({access: code}));
    accessEdited = false;
    $('access').value = current.access;
    $('accessState').textContent = current.access ? 'Saved' : 'Saved: open to everyone';
  } catch (error) { $('accessState').textContent = '✗ Not saved'; failed(error); }
};

$('firewall').onclick = async () => {
  $('message').textContent = '';
  const response = await fetch('/api/firewall', post({}));
  $('message').textContent = response.ok
    ? 'Confirm the Windows administrator prompt on this PC.' : await response.text();
};
poll();
pollSources();
