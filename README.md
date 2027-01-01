# fastvideo OMT LANshare 0.1.0.26

Also available for **[macOS (Apple silicon)](https://github.com/peteraellig/fastvideo-OMT-LANshare-macos)**.

There are still very few OMT players, and NDI apps for tablets and phones are rare. fastvideo OMT LANshare lets you watch OMT and NDI sources directly in a browser on your tablet, mobile-phone, or another computer with a browser. No app is required.

## Download

[Download the Windows x64 installer (version 0.1.0.26)](https://github.com/peteraellig/fastvideo-OMT-LANshare/releases/download/v0.1.0.26/FastVideo-OMT-LANshare-Setup-0.1.0.26.exe) · [Latest release](https://github.com/peteraellig/fastvideo-OMT-LANshare/releases/latest) · [Changelog](CHANGELOG.md)

Install fastvideo OMT LANshare on a Windows PC on the same network as your OMT and NDI sources. On any device connected to that network, open the address shown by the program (for example, `http://fastvideo.local:8895`) and select a source. Video plays almost live, with about 40 ms of delay* (two frames at 50 fps). Several devices can watch at the same time, even when tuned to the same source. Each viewer can choose their own audio channels.  
<sub>* The program ran on an i9 Laptop with an NVIDIA 4080 GPU, in a WiFi6 Network.</sub>  

You’ll need a Windows PC with an NVIDIA GPU or Intel graphics with Quick Sync. For NDI sources, you’ll also need the free NDI Tools. fastvideo OMT LANshare is designed for use on your own local network only.  


 
![fastvideo OMT LANshare on Windows](images/main.png)

| Settings | iPad | iPhone |
| :---: | :---: | :---: |
| <img src="images/settings.png" alt="fastvideo OMT LANshare settings" width="243"> | <img src="images/ipad.PNG" alt="fastvideo OMT LANshare on iPad" width="320"> | <img src="images/iphone.PNG" alt="fastvideo OMT LANshare on iPhone" width="111"> |

## New in 0.1.0.26

LANshare checks for updates automatically at startup. When a new version is available, you can install it from the notification or the setup page. Stereo pairs now play with separate left and right channels in the browser. If LANshare fails to start, `server.log` records the reason.

## How it works

The Windows PC discovers OMT and NDI sources on the LAN. When a viewer selects a source, the native C++ component receives the feed and encodes the video on the GPU. The Go server streams it to the browser over WebRTC. Viewers watching the same source at the same picture setting share one video encode.

- **Video settings on the PC.** Choose H.264 or H.265, a maximum output size of Proxy (640×360), 720p, 1080p or UHD, and a low, normal or high bandwidth setting. Smaller sources keep their original size.
- **Proxy mode in the browser.** On a weak connection, select **Proxy** in the picture menu for up to 640×360 at up to 25/30 fps. Each device chooses its own picture quality.
- **Audio selection in the browser.** Each viewer can listen to a stereo pair (1/2, 3/4, 5/6 or 7/8) or play one of the eight input channels through both speakers.

## Build from source

On 64-bit Windows, install Go 1.27 or later and Visual Studio or Visual Studio Build Tools with the **Desktop development with C++** workload and the Windows SDK.

From the repository root, run the following in PowerShell. The first command downloads the Go dependencies into the local module cache. The build script then compiles the C++ and Go components, runs the Go tests and checks the server with `go vet`.

```powershell
go -C server mod download all
.\Build.ps1 -Go (Get-Command go.exe).Source
```

The build writes the server (`fvb.exe`), the media worker (`fvb-media.exe`) and their runtime libraries to `bin\`. Run `.\Start.cmd` to open the application.

### Build the Windows installer

Install Inno Setup 6 or 7 in its default location. From the repository root, run the packaging script in PowerShell. It rebuilds the application and writes the versioned setup executable to `dist\`.

```powershell
go -C fastvideo_updater mod download all
.\installer\Build-Installer.ps1 -Go (Get-Command go.exe).Source
```

## Video encoding and latency

The **Codec** setting selects H.264 High Profile or H.265 Main Profile. On iPad, H.265 playback requires Safari 18 or later.

- **GPU processing.** Colour conversion, deinterlacing and scaling run on the GPU. NVIDIA GPUs encode with NVENC, and Intel GPUs encode with Quick Sync.
- **Low latency.** Both encoders disable B-frames. NVENC uses ultra-low-latency tuning with zero-latency mode enabled. Quick Sync uses low-delay bitrate control with lookahead disabled. These settings help keep the delay* around 40 ms, or two frames at 50 fps. Actual latency also depends on the network and the playback device.   <sub>* The program ran on an i9 Laptop with an NVIDIA 4080 GPU, in a WiFi6 Network.</sub>    
- **Keyframes.** The encoder schedules a keyframe roughly every 60 seconds to save bandwidth. When a viewer connects or a browser reports that it needs a fresh picture after packet loss, the server requests a keyframe so playback can start or recover promptly.

### Video bitrate

The **Bandwidth** setting selects a target video bitrate for each codec and output size. NVENC uses constant bitrate (CBR). Quick Sync uses the configured target with driver-managed rate limits at 720p and above.

You can edit the Normal targets for each codec and size in **Settings**. The factory defaults are shown below.

| Codec | Proxy | 720p | 1080p | UHD |
| --- | ---: | ---: | ---: | ---: |
| H.264, Normal | 2 Mbit/s | 8 Mbit/s | 10 Mbit/s | 30 Mbit/s |
| H.265, Normal | 1.5 Mbit/s | 6 Mbit/s | 7 Mbit/s | 25 Mbit/s |

**Low** uses 50% of the Normal target, and **High** uses 175%.
