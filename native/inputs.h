// Native input adapters. OMT/NDI ABI and capture patterns reused from SDI Converter 2.
#pragma once
#include "ndi_runtime.h"
#include <limits>

struct InputPacket {
    OMTMediaFrame frame{};
    std::vector<uint8_t> video;
    std::vector<float> audio;
    OMTMediaFrame* bind(){frame.Data=frame.Type==OMTFrameType_Video?static_cast<void*>(video.data()):static_cast<void*>(audio.data());return &frame;}
};
struct InputTraffic {uint64_t video=0,audio=0;};
class MediaInput {
public:
    virtual ~MediaInput()=default;
    virtual OMTMediaFrame* read(int timeout)=0;
    virtual InputTraffic traffic()=0;
    virtual int fieldParity()const{return -1;}
};
class OmtInput:public MediaInput {
    omt_receive_t* receiver=nullptr;
public:
    // quality: what this receiver suggests to the sender (Default = no suggestion); the sender decides.
    explicit OmtInput(const char* source,OMTQuality quality=OMTQuality_Default){for(int i=0;i<20;++i){int count=0;omt_discovery_getaddresses(&count);std::this_thread::sleep_for(std::chrono::milliseconds(100));}receiver=omt_receive_create(source,static_cast<OMTFrameType>(6),OMTPreferredVideoFormat_UYVY,OMTReceiveFlags_None);if(!receiver)throw std::runtime_error("OMT receive create failed");if(quality!=OMTQuality_Default)omt_receive_setsuggestedquality(receiver,quality);}
    ~OmtInput(){if(receiver)omt_receive_destroy(receiver);}
    // Waiting audio first: with large pictures there is always one waiting, and audio would starve behind them.
    OMTMediaFrame* read(int timeout)override{if(auto audio=omt_receive(receiver,OMTFrameType_Audio,0))return audio;return omt_receive(receiver,static_cast<OMTFrameType>(6),timeout);}
    InputTraffic traffic()override{OMTStatistics v{},a{};omt_receive_getvideostatistics(receiver,&v);omt_receive_getaudiostatistics(receiver,&a);return {uint64_t(std::max<int64_t>(0,v.BytesReceived)),uint64_t(std::max<int64_t>(0,a.BytesReceived))};}
};

class NdiInput:public MediaInput {
    ndi::Runtime runtime;
    void* receiver=nullptr;
    InputPacket current;
    int parity=-1;
    InputTraffic bytes;
    static int64_t clock(int64_t tc){if(tc<0||tc==std::numeric_limits<int64_t>::max())throw std::runtime_error("NDI source must provide valid audio/video timecodes");return tc;}
public:
    explicit NdiInput(const char* name){ndi::RecvSettings settings{{name,nullptr},ndi::colorFormatFastest,ndi::bandwidthHighest,true,"FastVideo native"};receiver=runtime.recvCreate(&settings);if(!receiver)throw std::runtime_error("NDI receiver creation failed");}
    ~NdiInput(){if(receiver)runtime.recvDestroy(receiver);}
    int fieldParity()const override{return parity;}
    InputTraffic traffic()override{return bytes;}
    OMTMediaFrame* read(int timeout)override{
        parity=-1;ndi::VideoFrame v{};ndi::AudioFrame a{};int type=runtime.recvCapture(receiver,&v,&a,nullptr,timeout);
        if(type==1){try{
            constexpr uint32_t uyvy='U'|('Y'<<8)|('V'<<16)|('Y'<<24);
            constexpr uint32_t uyva='U'|('Y'<<8)|('V'<<16)|('A'<<24); // UYVY picture followed by an alpha plane
            if((v.fourcc!=uyvy&&v.fourcc!=uyva)||!v.data||v.width<2||v.width>3840||v.width%2||v.height<1||v.height>2160||v.stride<v.width*2||v.stride>65536||v.rateN<=0||v.rateN>120000||v.rateD<=0||v.rateD>10000)throw std::runtime_error("Unsupported NDI picture "+std::string((const char*)&v.fourcc,4)+" "+std::to_string(v.width)+"x"+std::to_string(v.height)+" stride "+std::to_string(v.stride));
            bool single=v.formatType==2||v.formatType==3;if(v.formatType<0||v.formatType>3)throw std::runtime_error("Unknown NDI scan type");
            auto& f=current.frame;f={};f.Type=OMTFrameType_Video;f.Codec=OMTCodec_UYVY;f.Timestamp=clock(v.timecode);f.Width=v.width;f.Height=v.height*(single?2:1);f.Stride=v.width*2;f.FrameRateN=v.rateN;f.FrameRateD=v.rateD;f.ColorSpace=OMTColorSpace_BT709;f.Flags=(single||v.formatType==0)?OMTVideoFlags_Interlaced:OMTVideoFlags_None;
            if(single){parity=v.formatType-2;if(int64_t(f.FrameRateN)>int64_t(30)*f.FrameRateD)f.FrameRateD*=2;}
            VideoFormat{f.Width,f.Height,f.FrameRateN,f.FrameRateD,bool(f.Flags&OMTVideoFlags_Interlaced)}.validate();
            current.video.resize(size_t(f.Stride)*f.Height);
            // Only copy SDK bytes; missing field lines are reconstructed by the GPU shader.
            for(int row=0;row<v.height;++row)std::memcpy(current.video.data()+size_t(single?row*2+parity:row)*f.Stride,v.data+size_t(row)*v.stride,f.Stride);
            bytes.video+=uint64_t(v.stride)*v.height;f.DataLength=int(current.video.size());
            runtime.freeVideo(receiver,&v);return current.bind();
        }catch(...){runtime.freeVideo(receiver,&v);throw;}}
        if(type==2){try{
            if(a.sampleRate!=48000||a.channels<1||a.channels>32||a.samples<1||a.samples>24000||!a.data||a.channelStride<a.samples*4||a.channelStride%4)throw std::runtime_error("NDI audio must be valid 48 kHz planar float");
            auto& f=current.frame;f={};f.Type=OMTFrameType_Audio;f.Codec=OMTCodec_FPA1;f.Timestamp=clock(a.timecode);f.SampleRate=48000;f.Channels=a.channels;f.SamplesPerChannel=a.samples;
            current.audio.resize(size_t(a.samples)*a.channels);
            // Preserve the sender's PCM level, as in Python FastVideo's NDIReceiver.
            // The generic SDI-reference conversion (-20 dB) is not applied here.
            for(int ch=0;ch<a.channels;++ch)for(int i=0;i<a.samples;++i)current.audio[size_t(ch)*a.samples+i]=a.data[size_t(ch)*(a.channelStride/4)+i];
            f.DataLength=int(current.audio.size()*4);bytes.audio+=uint64_t(a.channelStride)*a.channels;runtime.freeAudio(receiver,&a);return current.bind();
        }catch(...){runtime.freeAudio(receiver,&a);throw;}}
        if(type==4)throw std::runtime_error("NDI receiver reported an error");return nullptr;
    }
};
