'use strict';
const $ = id => document.getElementById(id);
let current = null;   // selected source {id, name}
let peer = null, session = null, timer = null, generation = 0, hideTimer = null;

// Per-device conveniences only; the page works without storage.
const store = {
  get: key => { try { return localStorage.getItem(key); } catch { return null; } },
  set: (key, value) => { try { localStorage.setItem(key, value); } catch {} },
};

async function api(path, options = {}) {
  if (options.body) {
    options.headers = {'Content-Type': 'application/json'};
    options.body = JSON.stringify(options.body);
  }
  const response = await fetch(path, options);
  if (!response.ok) throw Object.assign(new Error(await response.text()), {status: response.status});
  return response.json();
}

async function refresh() {
  $('listMessage').textContent = 'Searching for sources…';
  try {
    const result = await api('/api/sources');
    $('version').textContent = $('barVersion').textContent = result.version;
    $('sources').replaceChildren(...result.sources.map(source => {
      const button = document.createElement('button');
      const kind = document.createElement('b');
      kind.textContent = source.kind.toUpperCase();
      button.append(kind, source.name);
      button.onclick = () => play(source);
      return button;
    }));
    const notes = Object.entries(result.errors).map(([kind, text]) => `${kind.toUpperCase()}: ${text}`);
    if (!result.sources.length) notes.unshift('No sources found. Tap Refresh to search again.');
    $('listMessage').textContent = notes.join(' · ');
  } catch (error) {
    $('listMessage').textContent = `Server not reachable (${error.message})`;
  }
}

function play(source) {
  current = source;
  store.set('source', source.id);
  $('list').hidden = true;
  $('player').hidden = false;
  $('name').textContent = source.name;
  $('video').muted = false;   // set inside the tap, so Safari allows sound
  showBar();
  fitBar();
  connect();
}

function disconnect() {
  generation++;
  clearTimeout(timer);
  if (session) fetch(`/api/session/${session}`, {method: 'DELETE', keepalive: true}).catch(() => {});
  if (peer) peer.close();
  peer = session = null;
  $('video').srcObject = null;
}

function retry(text) {
  disconnect();
  $('message').textContent = `${text} Reconnecting…`;
  timer = setTimeout(connect, 2000);
}

async function connect() {
  disconnect();
  const mine = generation;
  $('message').textContent = 'Connecting…';
  $('info').textContent = '';
  const pc = peer = new RTCPeerConnection();
  const stream = new MediaStream();
  pc.ontrack = event => {
    // Smallest playout buffer the browser accepts (where supported).
    try { event.receiver.jitterBufferTarget = 50; } catch {}
    try { event.receiver.playoutDelayHint = .05; } catch {}
    stream.addTrack(event.track);
    const video = $('video');
    if (video.srcObject !== stream) video.srcObject = stream;
    video.play().catch(() => {
      video.muted = true;
      $('unmute').hidden = false;
      video.play().catch(() => {});
    });
  };
  pc.onconnectionstatechange = () => {
    if (mine === generation && pc.connectionState === 'failed') retry('Connection lost.');
  };
  try {
    pc.addTransceiver('video', {direction: 'recvonly'});
    pc.addTransceiver('audio', {direction: 'recvonly'});
    await pc.setLocalDescription(await pc.createOffer());
    await new Promise(resolve => {
      if (pc.iceGatheringState === 'complete') return resolve();
      pc.addEventListener('icegatheringstatechange', () => pc.iceGatheringState === 'complete' && resolve());
      setTimeout(resolve, 1500);
    });
    const answer = await api('/api/offer', {method: 'POST',
      body: {sdp: pc.localDescription.sdp, source: current.id, audio: $('audio').value, proxy: $('quality').value === 'proxy'}});
    if (mine !== generation) {   // user left meanwhile
      fetch(`/api/session/${answer.session}`, {method: 'DELETE'}).catch(() => {});
      return;
    }
    session = answer.session;
    await pc.setRemoteDescription(answer);
    poll(mine);
  } catch (error) {
    if (mine === generation) retry(error.message || 'Connection failed.');
  }
}

async function poll(mine) {
  try {
    const status = await api(`/api/session/${session}`);
    if (mine !== generation) return;
    if (!status.running) return retry(status.error || 'Source stopped.');
    $('message').textContent = status.signal ? '' : 'Waiting for the source…';
    const input = status.input;
    $('info').textContent = input
      ? `${(status.size || [input.width, input.height]).join('×')} · ${Number(status.source_fps || 0).toFixed(1)} fps · `
        + `${status.codec === 'h265' ? 'H.265' : 'H.264'} · ${status.channels} ch` : '';
    fitBar();
  } catch (error) {
    if (mine !== generation) return;
    if (error.status === 404) return retry('Session ended.');
  }
  timer = setTimeout(() => poll(mine), 2000);
}

// The bar stays on one line: a text that does not fit gets a smaller font instead of wrapping.
function fitBar() {
  for (const element of [$('name'), $('info')]) {
    element.style.fontSize = '';
    let size = parseFloat(getComputedStyle(element).fontSize);
    while (element.scrollWidth > element.clientWidth && size > 9) element.style.fontSize = `${size -= .5}px`;
  }
}
window.addEventListener('resize', fitBar);

function showBar() {
  $('bar').classList.remove('idle');
  clearTimeout(hideTimer);
  hideTimer = setTimeout(() => {
    if (document.activeElement !== $('audio') && document.activeElement !== $('quality')) $('bar').classList.add('idle');
  }, 2000);
}

$('refresh').onclick = refresh;
$('setupLink').hidden = location.hostname !== 'localhost';   // the way back inside the program window
$('back').onclick = () => {
  disconnect();
  current = null;
  if (document.fullscreenElement) document.exitFullscreen();
  $('player').hidden = true;
  $('list').hidden = false;
  refresh();
};
$('audio').value = store.get('audio') || 'p1';
if (!$('audio').value) $('audio').value = 'p1';
$('audio').onchange = () => {
  store.set('audio', $('audio').value);
  $('audio').blur();
  showBar();
  if (session) api(`/api/session/${session}/audio`, {method: 'POST', body: {audio: $('audio').value}})
    .catch(error => { $('message').textContent = error.message; });
};
// Full or proxy picture: per device, for a weak network. Changing it connects anew (a short gap).
$('quality').value = store.get('quality') === 'proxy' ? 'proxy' : 'full';
$('quality').onchange = () => {
  store.set('quality', $('quality').value);
  $('quality').blur();
  showBar();
  if (current) connect();
};
$('unmute').onclick = () => {
  $('video').muted = false;
  $('video').play().catch(() => {});
  $('unmute').hidden = true;
};
$('fullscreen').onclick = () => {
  const element = $('player');
  if (document.fullscreenElement || document.webkitFullscreenElement)
    return (document.exitFullscreen || document.webkitExitFullscreen).call(document);
  const enter = element.requestFullscreen || element.webkitRequestFullscreen;
  if (enter) enter.call(element);
  else if ($('video').webkitEnterFullscreen) $('video').webkitEnterFullscreen();
};
$('player').addEventListener('pointerdown', showBar);
$('player').addEventListener('pointermove', showBar);
window.addEventListener('pagehide', disconnect);
window.addEventListener('pageshow', event => { if (event.persisted && current) connect(); });
// Keep the iPad awake while watching (only available in secure contexts; ignored otherwise).
document.addEventListener('click', () => navigator.wakeLock?.request('screen').catch(() => {}));
refresh();
