// fvb-media: receives one OMT or NDI source, scales and encodes it on the GPU and writes the result to stdout.
// One process per watched source. Input adapters, GPU pipeline and source clock come from FastVideo Native.
//
// stdout: "FVN1", kind u8, key u8, channels u16, pts u64, size u32 (big endian), payload.
//   kind 0 video access unit (Annex B), pts in 1/90000 s
//   kind 1 audio, interleaved float32 of all source channels (at most 8), pts in 1/48000 s
//   kind 2 picture format as JSON
// stdin: "keyframe", "stop"; end of input ends the process.
// Optional after BITRATE: MAXFPS (0 = source rate; otherwise every n-th picture so that the rate is at most
// MAXFPS, e.g. 50 -> 25) and "proxy" (suggests low quality to an OMT sender).
#define NOMINMAX
#include <Windows.h>
#include <io.h>
#include <fcntl.h>
#include <algorithm>
#include <array>
#include <atomic>
#include <chrono>
#include <cmath>
#include <cstring>
#include <iostream>
#include <memory>
#include <optional>
#include <string>
#include <thread>
#include <vector>
#include "source_clock.h"
#include "libomt.h"
#include "gpu_video.h"
#include "video_format.h"
#include "inputs.h"

#ifndef FVB_VERSION
#define FVB_VERSION "dev"
#endif

constexpr int MAX_CHANNELS=8;
std::atomic<bool> running{true},forceKey{true};

void be(std::ostream& s,uint64_t v,int n){for(int i=n-1;i>=0;--i)s.put(char(v>>(i*8)));}
void emit(int kind,bool key,int channels,int64_t pts,const void* data,size_t size){
    std::cout.write("FVN1",4);be(std::cout,kind,1);be(std::cout,key,1);be(std::cout,channels,2);be(std::cout,pts,8);be(std::cout,size,4);
    std::cout.write((const char*)data,size);std::cout.flush();
    if(!std::cout)running=false; // the server is gone
}

// Test source: moving bar, one tone per audio channel (channel n = n * 300 Hz).
int testSender(int seconds,int width,int height,int fps,bool interlaced){
    auto sender=omt_send_create("FVB2 test",OMTQuality_Default);if(!sender)throw std::runtime_error("test sender failed");
    const int samples=48000/fps;
    std::vector<uint8_t> pixels(size_t(width)*height*2);std::vector<float> audio(size_t(samples)*MAX_CHANNELS);
    auto start=std::chrono::steady_clock::now();
    for(int64_t k=0;k<int64_t(seconds)*fps;++k){
        const int bar=int(k*16%width)&~1;
        for(int x=0;x<width;x+=2){const bool in=x>=bar&&x<bar+64;uint8_t* p=pixels.data()+size_t(x)*2;p[0]=in?128:96;p[1]=p[3]=in?235:uint8_t(32+x*160/width);p[2]=in?128:160;}
        for(int y=1;y<height;++y)memcpy(pixels.data()+size_t(y)*width*2,pixels.data(),size_t(width)*2);
        OMTMediaFrame f{};f.Type=OMTFrameType_Video;f.Timestamp=k*10000000/fps;f.Codec=OMTCodec_UYVY;f.Width=width;f.Height=height;f.Stride=width*2;
        f.FrameRateN=fps;f.FrameRateD=1;f.ColorSpace=OMTColorSpace_BT709;f.Data=pixels.data();f.DataLength=int(pixels.size());
        if(interlaced)f.Flags=OMTVideoFlags_Interlaced;
        omt_send(sender,&f);
        for(int ch=0;ch<MAX_CHANNELS;++ch)for(int i=0;i<samples;++i)audio[size_t(ch)*samples+i]=float(.1*sin(2*3.141592653589793*300*(ch+1)*double(k*samples+i)/48000));
        f={};f.Type=OMTFrameType_Audio;f.Timestamp=k*10000000/fps;f.Codec=OMTCodec_FPA1;f.SampleRate=48000;f.Channels=MAX_CHANNELS;f.SamplesPerChannel=samples;f.Data=audio.data();f.DataLength=int(audio.size()*4);
        omt_send(sender,&f);
        std::this_thread::sleep_until(start+std::chrono::microseconds((k+1)*1000000/fps));
    }
    omt_send_destroy(sender);return 0;
}

// Encodes a few empty pictures the way a viewer's stream starts: proves that card, driver and encoder are usable.
int checkGpu(){
    GpuVideo gpu(1920,1080,1280,720,50,1,4000000,OMTColorSpace_BT709,"h264_auto","p4");
    const std::vector<uint8_t> grey(size_t(1920)*1080*2,128);size_t bytes=0;
    for(int i=0;i<3;++i){gpu.encode(grey.data(),1920*2,int64_t(i)*1800,i==0,[&](const uint8_t*,size_t n,int64_t,bool){bytes+=n;});gpu.finish();}
    if(!bytes)throw std::runtime_error("The video encoder of "+gpu.adapterName+" delivers nothing");
    std::cout<<gpu.adapterName<<"\n";return 0;
}

int main(int argc,char** argv){try{
    const std::string first=argc>1?argv[1]:"";
    omt_setloggingcallback([](const char* s){std::cerr<<"OMT "<<s<<"\n";});
    if(first=="--version"){std::cout<<FVB_VERSION<<"\n";return 0;}
    if(first=="--check-gpu")return checkGpu();
    if(first=="--list-omt"){
        for(int i=0;i<15;++i){int n=0;omt_discovery_getaddresses(&n);std::this_thread::sleep_for(std::chrono::milliseconds(100));}
        int n=0;char** list=omt_discovery_getaddresses(&n);for(int j=0;j<n;++j)std::cout<<list[j]<<"\n";return 0;
    }
    if(first=="--list-ndi"){ndi::Runtime runtime;for(const auto& name:ndi::findNdiSources(runtime,2))std::cout<<name<<"\n";return 0;}
    if(first=="--test-sender")return testSender(argc>2?std::stoi(argv[2]):60,argc>3?std::stoi(argv[3]):1920,argc>4?std::stoi(argv[4]):1080,argc>5?std::stoi(argv[5]):50,argc>6&&std::string(argv[6])=="interlaced");
    if(argc<6)throw std::runtime_error("Usage: fvb-media SOURCE h264|hevc MAXWIDTH MAXHEIGHT BITRATE [MAXFPS [proxy]]");
    const std::string codec=argv[2];
    const int maxWidth=std::stoi(argv[3]),maxHeight=std::stoi(argv[4]),bitrate=std::stoi(argv[5]);
    const int maxFps=argc>6?std::stoi(argv[6]):0;const bool proxy=argc>7&&std::string(argv[7])=="proxy";
    if((codec!="h264"&&codec!="hevc")||maxWidth<160||maxWidth>3840||maxHeight<90||maxHeight>2160||bitrate<100000||bitrate>80000000||maxFps<0||maxFps>120)throw std::runtime_error("Invalid output configuration");
    _setmode(_fileno(stdout),_O_BINARY);
    std::thread([]{std::string s;while(std::getline(std::cin,s)){if(s=="keyframe")forceKey=true;if(s=="stop")break;}running=false;}).detach();

    std::unique_ptr<MediaInput> receiver;
    if(first.starts_with("ndi://"))receiver=std::make_unique<NdiInput>(first.substr(6).c_str());
    else receiver=std::make_unique<OmtInput>(argv[1],proxy?OMTQuality_Low:OMTQuality_Default);

    std::unique_ptr<GpuVideo> gpu;
    int sw=0,sh=0,rn=0,rd=0,cs=-1;bool interlaced=false;
    int every=1;int64_t picture=0; // MAXFPS: only every n-th output picture (field or frame) is encoded
    SourceClock sourceClock;int64_t lastPts=-1;auto lastFrame=std::chrono::steady_clock::now();
    struct Pending{int64_t pts;std::chrono::steady_clock::time_point due;};std::optional<Pending> pending; // second field
    auto output=[](const uint8_t* p,size_t n,int64_t t,bool key){emit(0,key,0,t,p,n);};
    auto secondField=[&]{gpu->encode(nullptr,0,pending->pts,false,output,1,false);gpu->finish();pending.reset();};
    std::vector<float> interleaved;

    while(running){
        auto now=std::chrono::steady_clock::now();
        if(pending&&now>=pending->due)secondField();
        if(now-lastFrame>std::chrono::seconds(10))throw std::runtime_error("No pictures from the source for 10 seconds");
        int timeout=20;if(pending)timeout=std::clamp(int(std::chrono::duration_cast<std::chrono::milliseconds>(pending->due-now).count()),1,20);
        auto f=receiver->read(timeout);
        if(!f||f->Timestamp<0)continue;
        if(f->Type==OMTFrameType_Video){
            if(f->Codec!=OMTCodec_UYVY||!f->Data||f->Stride<f->Width*2||int64_t(f->Stride)*f->Height>f->DataLength)throw std::runtime_error("Source delivers no usable UYVY picture");
            const bool isInterlaced=bool(f->Flags&OMTVideoFlags_Interlaced);
            const VideoFormat format{f->Width,f->Height,f->FrameRateN,f->FrameRateD,isInterlaced};format.validate();
            if(pending)secondField();
            if(!gpu||sw!=f->Width||sh!=f->Height||rn!=f->FrameRateN||rd!=f->FrameRateD||cs!=f->ColorSpace||interlaced!=isInterlaced){
                gpu.reset();sw=f->Width;sh=f->Height;rn=f->FrameRateN;rd=f->FrameRateD;cs=f->ColorSpace;interlaced=isInterlaced;
                int width=0,height=0;outputSize(sw,sh,maxWidth,maxHeight,width,height);
                every=1;picture=0;
                if(maxFps>0)while(double(format.outputN())/(double(rd)*every)>maxFps+0.5)++every;
                gpu=std::make_unique<GpuVideo>(sw,sh,width,height,format.outputN(),rd*every,bitrate,cs,codec=="hevc"?"hevc_auto":"h264_auto","p4");
                forceKey=true;
                const std::string info="{\"width\":"+std::to_string(sw)+",\"height\":"+std::to_string(sh)+",\"fps\":"+std::to_string(double(format.outputN())/rd)
                    +",\"interlaced\":"+(interlaced?"true":"false")+",\"out_width\":"+std::to_string(width)+",\"out_height\":"+std::to_string(height)+"}";
                emit(2,false,0,0,info.data(),info.size());
                std::cerr<<"GPU "<<gpu->adapterName<<" "<<sw<<"x"<<sh<<(interlaced?"i":"p")<<" -> "<<width<<"x"<<height<<" "<<codec
                    <<(every>1?" every "+std::to_string(every)+". picture":"")<<(interlaced&&every%2==0?" (fields woven)":"")<<(proxy?" proxy":"")<<"\n";
            }
            const double arrival=std::chrono::duration<double>(std::chrono::steady_clock::now().time_since_epoch()).count();
            if(!sourceClock.observe(f->Timestamp,arrival))continue;
            const int64_t pts=sourceClock.ticks(f->Timestamp,90000);if(pts<=lastPts)continue;lastPts=pts;
            const int parity=receiver->fieldParity();const int field=parity>=0?parity:(isInterlaced?0:-1);
            lastFrame=std::chrono::steady_clock::now();
            const bool bothFields=isInterlaced&&parity<0; // one frame holds two output pictures
            const bool firstOn=picture%every==0,secondOn=(picture+1)%every==0;picture+=bothFields?2:1;
            // Half rate from a frame with both fields (50i -> 25): weave them into one full frame (as PsF) instead
            // of one interpolated field, so still pictures keep all lines; motion shows combing.
            const bool weave=bothFields&&every%2==0;
            if(firstOn){
                gpu->encode((const uint8_t*)f->Data,f->Stride,pts,forceKey.exchange(false),output,weave?-1:field);
                gpu->finish();
            }else if(bothFields&&secondOn){ // only the second field is due: it needs this frame uploaded
                gpu->encode((const uint8_t*)f->Data,f->Stride,pts+format.fieldTicks(1),forceKey.exchange(false),output,1);
                gpu->finish();
            }
            if(bothFields&&firstOn&&secondOn)pending=Pending{pts+format.fieldTicks(1),lastFrame+std::chrono::nanoseconds(int64_t(1000000000)*rd/format.outputN())};
        }else if(f->Type==OMTFrameType_Audio&&f->Codec==OMTCodec_FPA1&&f->SampleRate==48000&&f->Channels>=1&&f->Channels<=32&&f->SamplesPerChannel>0&&f->SamplesPerChannel<=24000&&f->Data&&int64_t(f->SamplesPerChannel)*f->Channels*4<=f->DataLength){
            if(!sourceClock.ready()||sourceClock.ticks(f->Timestamp,48000)<0)continue;
            const int n=f->SamplesPerChannel,channels=std::min(f->Channels,MAX_CHANNELS);const float* p=(const float*)f->Data; // planar
            interleaved.resize(size_t(n)*channels);
            for(int ch=0;ch<channels;++ch)for(int i=0;i<n;++i)interleaved[size_t(i)*channels+ch]=p[size_t(ch)*n+i];
            emit(1,false,channels,sourceClock.ticks(f->Timestamp,48000),interleaved.data(),interleaved.size()*4);
        }
    }
    gpu.reset();receiver.reset();return 0;
}catch(const std::exception& e){std::cerr<<"MEDIA_ERROR "<<e.what()<<"\n";return 1;}}
