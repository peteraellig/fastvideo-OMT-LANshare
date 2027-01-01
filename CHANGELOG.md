# FastVideo OMT LANshare – Changelog

(0.1.0.24 and 0.1.0.25 are versions for macOS only.)

## 0.1.0.26 – 2027-01-01
- Fixed: a pair of channels was played as mono in the browser (left and right mixed on both sides).
- Fixed: the reason for a failed start (for example "port is in use") was missing in `server.log`.
- New: a newer version is announced at the program start in a window of its own and as a note on the setup page; it can be installed from there.
- Part of FastVideo IO-SDI-OMT: `fvb.exe --child` runs without a window, reports its state on stdout and ends with the other program.
- `fvb-media.exe --check-gpu` tells whether an NVIDIA or Intel encoder can be used.

## 0.1.0.23 – 2026-12-23
- The setup page and all settings are only available on the PC itself (`localhost`), no longer from other devices.

## 0.1.0.22 – 2026-12-23
- Access code (Settings, optional): devices enter it once and stay signed in for 90 days. A new code disconnects
  all devices. After 5 wrong codes a device has to wait 5 minutes. This PC needs no code over `localhost`.

## 0.1.0.21 – 2026-12-23
- Player bar: button between Picture and Audio switches the sound of this device off and on.

## 0.1.0.20 – 2026-12-23
- Fixed: H.265 on Intel Arc (seen on the B570) stopped at the first picture with "Invalid data found when
  processing input". The Intel H.265 encoder now gets a maximum bit rate and a buffer size.
- Project moved to the folder OMT-Lanshare; the setup is now created in `dist`.

## 0.1.0.19 – 2026-12-08
- Setup page: footer with CPU, RAM, network (total / LANshare) and GPU/NVENC load.

## 0.1.0.18 – 2026-12-08
- Subtitle below the logo, shorter address text.

## 0.1.0.17 – 2026-12-08
- New default bit rates; logo is back on the iPhone.

## 0.1.0.16 – 2026-12-08
- Tidier player bar with the two-line logo; on small screens the choices take a second row.

## 0.1.0.15 – 2026-12-08
- Picture choice per device: Full or Proxy (640×360, at most 25/30 pictures per second).
- Half frame rate from interlaced OMT 50i: both fields are woven into one full frame.

## 0.1.0.14 – 2026-12-08
- Bandwidth choices show their Mbit/s for the size and codec in use.

## 0.1.0.13 – 2026-12-08
- Settings window, picture size Proxy 640×360, frame rate limit "max. 25/30p", own bit rates per size and codec.

## 0.1.0.12 – 2026-12-08
- New name, logo and icon.
- Setup page: copy buttons for the addresses, firewall status in green/red, source list window.
- Player: the control bar hides after 2 seconds.
