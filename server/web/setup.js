'use strict';
const $ = id => document.getElementById(id);
let current = null, edited = false;

function show(data) {
  $('version').textContent = data.version;
  showAddresses(data.addresses);
  for (const key of ['size', 'codec', 'bandwidth'])
    if (document.activeElement !== $(key)) $(key).value = data[key];
  if (!edited) { $('name').value = data.name; $('port').value = data.port; }
  current = data;
  $('rate').textContent = `up to ${data.mbit} Mbit/s per viewer`;
  $('firewallState').textContent = data.firewall ? `✓ Firewall: port ${data.port} is allowed`
    : `✗ Firewall: no rule for port ${data.port} yet`;
  $('firewallState').className = data.firewall ? 'open' : 'closed';
  $('status').textContent = data.active.map(source => {
    const input = source.input ? `${source.input.width}×${source.input.height}${source.input.scan ? 'i' : 'p'}` : '…';
    const output = source.size ? source.size.join('×') : '…';
    return `${source.name}: ${source.viewers} viewer(s), ${input} → ${output}, ${source.fps} fps`;
  }).join('\n') || 'No viewers';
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

async function call(options) {
  const response = await fetch('/api/setup', options);
  if (!response.ok) throw new Error(await response.text());
  show(await response.json());
}

async function poll() {
  try { await call(); } catch { $('status').textContent = 'Program not reachable'; }
  setTimeout(poll, 2000);
}

const post = body => ({method: 'POST', headers: {'Content-Type': 'application/json'}, body: JSON.stringify(body)});
const failed = error => { $('message').textContent = error.message; };
const save = (name, port) => call(post({size: $('size').value, codec: $('codec').value, bandwidth: $('bandwidth').value, port, name}));

for (const key of ['size', 'codec', 'bandwidth'])
  $(key).onchange = () => {
    $(key).blur();
    $('message').textContent = '';
    save(current.name, current.port).catch(failed);
  };

$('name').oninput = $('port').oninput = () => { edited = true; };
$('saveAddress').onclick = async () => {
  const port = Number($('port').value), name = $('name').value.trim().toLowerCase();
  $('message').textContent = '';
  try {
    const moved = port !== current.port;
    await save(name, port);
    edited = false;
    if (moved) location.href = `http://localhost:${port}/setup`;
  } catch (error) { failed(error); }
};

$('firewall').onclick = async () => {
  $('message').textContent = '';
  if (Number($('port').value) !== current.port) return failed(new Error('Apply the port first.'));
  const response = await fetch('/api/firewall', post({}));
  $('message').textContent = response.ok
    ? 'Confirm the Windows administrator prompt on this PC.' : await response.text();
};
poll();
pollSources();
