// Rate control limits of the H264 encoders.
// NVIDIA: maximum rate = target, small VBV (a quarter second).
// Intel QSV at 1280x720 and above: left to the driver (0, 0), as validated on the Arc B580.
// Intel QSV for the small 640x360 output: the driver-selected VBV starved it. Measured on an Intel iGPU with the
// --idr-refine-probe (600 kbit/s target): the average was 53 kbit/s and the forced IDR (quality switch, join, loss
// recovery) had 2 KB and 14 to 16 dB, i.e. a blocky picture that only slowly improved. With an explicit VBV (maximum
// rate = target, buffer = half a second) the average is 598 kbit/s and the IDR 11 KB at 34 dB, like NVENC.
#pragma once

struct RateLimits{long long maxRate;long long bufferSize;};

inline RateLimits h264RateLimits(bool intel,int outputWidth,long long bitrate){
    if(!intel)return {bitrate,bitrate/4};
    if(outputWidth<=640)return {bitrate,bitrate/2};
    return {0,0};
}
