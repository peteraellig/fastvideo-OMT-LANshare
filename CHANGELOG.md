# FastVideo OMT LANshare – Changelog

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
