'use strict';
// Time of this device, top right.
(function tick() {
  document.getElementById('clock').textContent = new Date().toLocaleTimeString('en-GB', {hour12: false});
  setTimeout(tick, 1000 - Date.now() % 1000);
})();
