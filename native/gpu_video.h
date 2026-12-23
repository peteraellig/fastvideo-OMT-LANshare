// GPU-only video processing: packed UYVY upload -> D3D11 shader -> video processor NV12 -> NVENC or Intel Quick Sync (direct GPU surface mapping).
// CPU receives/copies OMT packets; no CPU colour conversion or scaling is used here.
#pragma once
#include <d3d11.h>
#include <d3d10.h>
#include <d3dcompiler.h>
#include <dxgi.h>
#include <wrl/client.h>
#include <string>
#include <vector>
#include <cstdlib>
#include <cctype>
#include <memory>
#include "encoder_worker.h"
#include "rate_control.h"
#include <atomic>
#include <stdexcept>
extern "C" {
#include <libavutil/hwcontext.h>
#include <libavutil/hwcontext_d3d11va.h>
#include <libavutil/opt.h>
#include <libavcodec/avcodec.h>
}
using Microsoft::WRL::ComPtr;
inline void hrcheck(HRESULT h,const char* what){if(FAILED(h))throw std::runtime_error(std::string(what)+" HRESULT="+std::to_string((unsigned)h));}
inline AVBufferRef* checkedRef(AVBufferRef* source,const char* what){AVBufferRef* r=av_buffer_ref(source);if(!r)throw std::runtime_error(std::string("Out of memory while referencing ")+what);return r;}
inline void dictSet(AVDictionary** d,const char* key,const char* value,int flags){int n=av_dict_set(d,key,value,flags);if(n<0){av_dict_free(d);throw std::runtime_error(std::string("Cannot set encoder option ")+key);}}
inline void avcheck(int n,const char* what){if(n<0){char msg[256];av_strerror(n,msg,sizeof(msg));throw std::runtime_error(std::string(what)+": "+msg);}}

#include "gpu_stage_timer.h"
#include "direct_nv12.h"

class GpuVideo {
    AVBufferRef *deviceRef=nullptr,*framesRef=nullptr,*qsvDeviceRef=nullptr,*qsvFramesRef=nullptr;
    AVFrame* mappedFrame=nullptr;
    bool intel=false;
    bool profiling=false;
    std::unique_ptr<DirectNv12> direct;
    int currentField=-1;
    bool rgbDirty=false; // direct mode: the RGB surface is stale; rendered on demand for a lower resolution that uses the scaler
    std::unique_ptr<GpuStageTimer> stageTimer;
    std::chrono::steady_clock::time_point queuedAt;
    std::atomic<double> dispatchMs{0},mapMs{0},encodeMs{0}; // written by the encoder worker, read by the main thread
    std::unique_ptr<EncoderWorker> worker;
    struct EncodedPacket {std::vector<uint8_t> bytes;int64_t pts;bool key;};
    std::vector<EncodedPacket> completed;
    std::function<void(const uint8_t*,size_t,int64_t,bool)> pendingOutput;
    AVCodecContext* codec=nullptr;
    AVFrame* frame=nullptr;
    AVPacket* packet=nullptr;
    AVD3D11VADeviceContext* hw=nullptr;
    ComPtr<ID3D11Texture2D> upload,rgb;
    ComPtr<ID3D11ShaderResourceView> srv;
    ComPtr<ID3D11RenderTargetView> rtv;
    ComPtr<ID3D11VertexShader> vs;
    ComPtr<ID3D11PixelShader> ps[3]; // progressive, top field, bottom field
    ComPtr<ID3D11VideoProcessorEnumerator> enumerator;
    ComPtr<ID3D11VideoProcessor> processor;
    ComPtr<ID3D11VideoProcessorInputView> inputView;
    int sw,sh,ow,oh;
    uint64_t markerStamp=0;
    std::vector<uint8_t> markerRows;
    void stampUpload(){
        if(!markerStamp)return;
        uint8_t bytes[10]{0xfa,0x57};
        for(int i=0;i<6;++i)bytes[2+i]=uint8_t(markerStamp>>(8*(5-i)));
        uint16_t crc=0xffff;
        for(int i=0;i<8;++i){crc^=uint16_t(bytes[i])<<8;for(int b=0;b<8;++b)crc=(crc&0x8000)?uint16_t((crc<<1)^0x1021):uint16_t(crc<<1);}
        bytes[8]=uint8_t(crc>>8);bytes[9]=uint8_t(crc);
        const int rows=std::max(2,((sh*16/720)+1)&~1);
        markerRows.resize(size_t(sw)*2*rows);
        for(int x=0;x<sw;++x){int bit=std::min(79,x*80/sw);markerRows[x*2]=128;markerRows[x*2+1]=(bytes[bit/8]&(1<<(7-bit%8)))?235:16;}
        for(int y=1;y<rows;++y)memcpy(markerRows.data()+size_t(y)*sw*2,markerRows.data(),size_t(sw)*2);
        D3D11_BOX box{0,0,0,UINT(sw/2),UINT(rows),1};
        hw->device_context->UpdateSubresource(upload.Get(),0,&box,markerRows.data(),sw*2,0);
    }

    ComPtr<ID3D11Texture2D> previewTexture,previewStage;
    ComPtr<ID3D11VideoProcessorEnumerator> previewEnumerator;
    ComPtr<ID3D11VideoProcessor> previewProcessor;
    ComPtr<ID3D11VideoProcessorInputView> previewInput;
    ComPtr<ID3D11VideoProcessorOutputView> previewOutput;
public:
    void setMarkerTimestamp(uint64_t stamp){markerStamp=stamp;}
    std::string adapterName;
    LUID adapterLuid{}; // for the Windows GPU engine counters (GpuMonitor), which name adapters by LUID
    const char* h264Codec() const { return intel ? "h264_qsv" : "h264_nvenc"; }
    const char* av1Codec() const { return intel ? "av1_qsv" : "av1_nvenc"; }
    const char* processingPath() const {return direct?"color=D3D11_YUV_shader scaling=D3D11_area_shader nv12=direct_planes":"color=D3D11_pixel_shader scaling=D3D11_VideoProcessor nv12=D3D11_VideoProcessor";}
    const char* frameFormat() const { return intel ? "qsv_mapped_d3d11" : "d3d11"; }
    void enableProfiling(bool gpuStages=true){profiling=true;if(gpuStages)stageTimer=std::make_unique<GpuStageTimer>(hw->device,hw->device_context);}
    std::array<double,6> profileSample(){auto gpu=stageTimer?stageTimer->collect():std::array<double,3>{};return {gpu[0],gpu[1],gpu[2],dispatchMs,mapMs,encodeMs};}
    uint64_t shaderFrames=0,processorFrames=0,directFrames=0;
    std::atomic<uint64_t> encodedFrames{0}; // incremented by the encoder worker, read by the main thread
    bool directProcessing() const {return bool(direct);}
    GpuVideo(int width,int height,int outWidth,int outHeight,int fpsN,int fpsD,int bitrate,int colorSpace,const char* codecName="h264_auto",const char* preset="p4"):sw(width),sh(height),ow(outWidth),oh(outHeight){
        try {
        // Preserve NVIDIA preference; on Intel prefer dedicated Arc over the iGPU.
        // Optional exact/substring selection is inherited only by this process tree.
        char requested[256]{};DWORD requestedLength=GetEnvironmentVariableA("FASTVIDEO_GPU_ADAPTER",requested,sizeof(requested));
        if(requestedLength>=sizeof(requested))throw std::runtime_error("GPU adapter selector is too long");
        auto lower=[](std::string v){for(char& c:v)c=char(std::tolower((unsigned char)c));return v;};
        std::string codecChoice=codecName;
        bool forceIntel=codecChoice.ends_with("_qsv"),forceNvidia=codecChoice.ends_with("_nvenc");
        ComPtr<IDXGIFactory1> factory;hrcheck(CreateDXGIFactory1(IID_PPV_ARGS(&factory)),"DXGI factory");
        ComPtr<IDXGIAdapter1> adapter;int best=-1;
        for(UINT i=0;;++i){
            ComPtr<IDXGIAdapter1> a;HRESULT result=factory->EnumAdapters1(i,&a);if(result==DXGI_ERROR_NOT_FOUND)break;hrcheck(result,"DXGI adapter");
            DXGI_ADAPTER_DESC1 d{};hrcheck(a->GetDesc1(&d),"DXGI description");
            if((d.Flags&DXGI_ADAPTER_FLAG_SOFTWARE)||(d.VendorId!=0x10de&&d.VendorId!=0x8086))continue;
            if((forceIntel&&d.VendorId!=0x8086)||(forceNvidia&&d.VendorId!=0x10de))continue;
            char name[256]{};WideCharToMultiByte(CP_UTF8,0,d.Description,-1,name,sizeof(name),nullptr,nullptr);
            if(*requested&&lower(name).find(lower(requested))==std::string::npos)continue;
            int score=d.VendorId==0x10de?300:(d.DedicatedVideoMemory>512ull*1024*1024?200:100);
            if(score>best){best=score;adapter=a;adapterName=name;adapterLuid=d.AdapterLuid;intel=d.VendorId==0x8086;}
        }
        if(!adapter)throw std::runtime_error("No matching NVIDIA/Intel GPU: no software encoding fallback");
        if(codecChoice=="h264_auto")codecName=h264Codec();
        if(codecChoice=="hevc_auto")codecName=intel?"hevc_qsv":"hevc_nvenc";
        deviceRef=av_hwdevice_ctx_alloc(AV_HWDEVICE_TYPE_D3D11VA);if(!deviceRef)throw std::bad_alloc();
        hw=(AVD3D11VADeviceContext*)((AVHWDeviceContext*)deviceRef->data)->hwctx;
        hrcheck(D3D11CreateDevice(adapter.Get(),D3D_DRIVER_TYPE_UNKNOWN,nullptr,D3D11_CREATE_DEVICE_VIDEO_SUPPORT|D3D11_CREATE_DEVICE_BGRA_SUPPORT,nullptr,0,D3D11_SDK_VERSION,&hw->device,nullptr,&hw->device_context),"D3D11 device");
        if(intel){ComPtr<ID3D10Multithread> mt;hrcheck(hw->device->QueryInterface(IID_PPV_ARGS(&mt)),"Intel D3D multithread interface");mt->SetMultithreadProtected(TRUE);}
        avcheck(av_hwdevice_ctx_init(deviceRef),"D3D11 init");
        initFrames();
        D3D11_TEXTURE2D_DESC td{};td.Width=sw/2;td.Height=sh;td.MipLevels=1;td.ArraySize=1;td.Format=DXGI_FORMAT_R8G8B8A8_UNORM;td.SampleDesc.Count=1;td.Usage=D3D11_USAGE_DEFAULT;td.BindFlags=D3D11_BIND_SHADER_RESOURCE;
        hrcheck(hw->device->CreateTexture2D(&td,nullptr,&upload),"UYVY upload texture");
        hrcheck(hw->device->CreateShaderResourceView(upload.Get(),nullptr,&srv),"UYVY shader view");
        td.Width=sw;td.Format=DXGI_FORMAT_B8G8R8A8_UNORM;td.BindFlags=D3D11_BIND_RENDER_TARGET;
        hrcheck(hw->device->CreateTexture2D(&td,nullptr,&rgb),"GPU RGB texture");
        hrcheck(hw->device->CreateRenderTargetView(rgb.Get(),nullptr,&rtv),"GPU render view");
        const char* vertex="float4 main(uint id:SV_VertexID):SV_POSITION {return float4(id==1?3:-1,id==2?-3:1,0,1);}";
        // UYVY is uploaded byte-for-byte; every conversion operation below runs in a pixel shader.
        std::string conversion;
        // OMT enum values are 601 and 709; undefined SD follows BT.601.
        if(colorSpace==601||(colorSpace==0&&sh<=576))conversion="return float4(saturate(float3(1.164383*y+1.596027*v,1.164383*y-.391762*u-.812968*v,1.164383*y+2.017232*u)),1);}";
        else conversion="return float4(saturate(float3(1.164383*y+1.792741*v,1.164383*y-.213249*u-.532909*v,1.164383*y+2.112402*u)),1);}";
        ComPtr<ID3DBlob> code,errors;
        hrcheck(D3DCompile(vertex,strlen(vertex),nullptr,nullptr,nullptr,"main","vs_5_0",0,0,&code,&errors),"vertex shader compile");
        hrcheck(hw->device->CreateVertexShader(code->GetBufferPointer(),code->GetBufferSize(),nullptr,&vs),"vertex shader");code.Reset();
        for(int mode=0;mode<3;++mode){
            std::string pixel="Texture2D<float4> src:register(t0); float4 main(float4 pos:SV_POSITION):SV_TARGET {uint2 p=uint2(pos.xy);float4 s=src.Load(int3(p.x/2,p.y,0));";
            if(mode){int parity=mode-1;pixel+="if((p.y&1)!="+std::to_string(parity)+"){int a=max(int(p.y)-1,"+std::to_string(parity)+");int b=min(int(p.y)+1,"+std::to_string(sh-2+parity)+");s=(src.Load(int3(p.x/2,a,0))+src.Load(int3(p.x/2,b,0)))*.5;}";}
            pixel+="float y=((p.x&1)?s.a:s.g)-16.0/255;float u=s.r-128.0/255;float v=s.b-128.0/255;"+conversion;
            code.Reset();errors.Reset();hrcheck(D3DCompile(pixel.data(),pixel.size(),nullptr,nullptr,nullptr,"main","ps_5_0",0,0,&code,&errors),"colour/deinterlace shader compile");
            hrcheck(hw->device->CreatePixelShader(code->GetBufferPointer(),code->GetBufferSize(),nullptr,&ps[mode]),"colour/deinterlace shader");
        }
        char pipeline[32]{};GetEnvironmentVariableA("FASTVIDEO_GPU_PIPELINE",pipeline,sizeof(pipeline));
        std::string path=pipeline;
        if(!path.empty()&&path!="auto"&&path!="direct"&&path!="legacy")throw std::runtime_error("Invalid FASTVIDEO_GPU_PIPELINE (auto/direct/legacy)");
        bool wantDirect=(path=="direct"||(intel&&(path.empty()||path=="auto")))&&(colorSpace==709||(colorSpace==0&&sh>576));
        if(wantDirect){
            try{direct=std::make_unique<DirectNv12>(hw,sw,sh,ow,oh);
            AVFrame* probe=av_frame_alloc();if(!probe)throw std::bad_alloc();
            try{avcheck(av_hwframe_get_buffer(framesRef,probe,0),"Direct NV12 probe surface");ComPtr<ID3D11RenderTargetView> views[2];direct->views((ID3D11Texture2D*)probe->data[0],views);}catch(...){av_frame_free(&probe);throw;}av_frame_free(&probe);
            }catch(const std::exception& e){direct.reset();if(path=="direct")throw;std::cerr<<"GPU_DIRECT_UNAVAILABLE "<<e.what()<<"; using existing GPU path\n";}
        }
        if(!direct)initScaler(fpsN,fpsD);
        openEncoder(fpsN,fpsD,bitrate,codecName,preset);
        } catch(...) { release(); throw; }
    }
    // A second codec consumes the existing NV12 surface. It owns only an encoder:
    // no second upload, colour conversion, scaler, D3D device or CPU readback.
    GpuVideo(GpuVideo& source,int fpsN,int fpsD,int bitrate,const char* codecName,const char* preset):sw(source.sw),sh(source.sh),ow(source.ow),oh(source.oh){
        hw=source.hw;adapterName=source.adapterName;adapterLuid=source.adapterLuid;intel=source.intel;
        try{
        deviceRef=checkedRef(source.deviceRef,"the D3D11 device");framesRef=checkedRef(source.framesRef,"the frame pool");
        if(source.qsvDeviceRef)qsvDeviceRef=checkedRef(source.qsvDeviceRef,"the QSV device");
        if(source.qsvFramesRef)qsvFramesRef=checkedRef(source.qsvFramesRef,"the QSV frame pool");
        openEncoder(fpsN,fpsD,bitrate,codecName,preset);}catch(...){release();throw;}
    }
    // Lower resolution shares the original upload and RGB/deinterlaced surface.
    GpuVideo(GpuVideo& source,int outWidth,int outHeight,int fpsN,int fpsD,int bitrate,const char* codecName,const char* preset):sw(source.sw),sh(source.sh),ow(outWidth),oh(outHeight){
        hw=source.hw;rgb=source.rgb;srv=source.srv;vs=source.vs;adapterName=source.adapterName;adapterLuid=source.adapterLuid;intel=source.intel;
        try{deviceRef=checkedRef(source.deviceRef,"the D3D11 device");
        if(source.qsvDeviceRef)qsvDeviceRef=checkedRef(source.qsvDeviceRef,"the QSV device");
        initFrames();
        if(source.direct){
            // Like the main output the lower resolution probes the direct path on a real pool surface. If it cannot be
            // used, this output (and only it) falls back to the existing RGB + video processor path; losing the
            // lower resolution would otherwise stop the whole media process. FASTVIDEO_TEST_LOW_DIRECT_FAIL=1 forces it.
            try{
                char forced[8]{};GetEnvironmentVariableA("FASTVIDEO_TEST_LOW_DIRECT_FAIL",forced,sizeof(forced));
                if(std::string(forced)=="1")throw std::runtime_error("forced by FASTVIDEO_TEST_LOW_DIRECT_FAIL");
                direct=std::make_unique<DirectNv12>(hw,sw,sh,ow,oh);
                AVFrame* probe=av_frame_alloc();if(!probe)throw std::bad_alloc();
                try{avcheck(av_hwframe_get_buffer(framesRef,probe,0),"Direct NV12 probe surface (lower resolution)");ComPtr<ID3D11RenderTargetView> views[2];direct->views((ID3D11Texture2D*)probe->data[0],views);}catch(...){av_frame_free(&probe);throw;}av_frame_free(&probe);
            }catch(const std::exception& e){direct.reset();std::cerr<<"GPU_LOW_DIRECT_UNAVAILABLE "<<ow<<"x"<<oh<<" "<<e.what()<<"; the lower resolution uses the existing GPU path (RGB + video processor)\n";}
        }
        if(!direct)initScaler(fpsN,fpsD);
        openEncoder(fpsN,fpsD,bitrate,codecName,preset);}catch(...){release();throw;}
    }
private:
    void initFrames(){
        framesRef=av_hwframe_ctx_alloc(deviceRef);if(!framesRef)throw std::bad_alloc();
        auto fc=(AVHWFramesContext*)framesRef->data;fc->format=AV_PIX_FMT_D3D11;fc->sw_format=AV_PIX_FMT_NV12;fc->width=intel?((ow+15)&~15):ow;fc->height=intel?((oh+15)&~15):oh;fc->initial_pool_size=0;
        ((AVD3D11VAFramesContext*)fc->hwctx)->BindFlags=D3D11_BIND_RENDER_TARGET;
        avcheck(av_hwframe_ctx_init(framesRef),"GPU frame pool");
    }
    void initScaler(int fpsN,int fpsD){
        D3D11_VIDEO_PROCESSOR_CONTENT_DESC cd{};cd.InputFrameFormat=D3D11_VIDEO_FRAME_FORMAT_PROGRESSIVE;cd.InputWidth=sw;cd.InputHeight=sh;cd.OutputWidth=ow;cd.OutputHeight=oh;cd.InputFrameRate={UINT(fpsN),UINT(fpsD)};cd.OutputFrameRate=cd.InputFrameRate;cd.Usage=D3D11_VIDEO_USAGE_PLAYBACK_NORMAL;
        hrcheck(hw->video_device->CreateVideoProcessorEnumerator(&cd,&enumerator),"GPU processor enumerator");
        UINT flags=0;hrcheck(enumerator->CheckVideoProcessorFormat(DXGI_FORMAT_NV12,&flags),"NV12 support");if(!(flags&D3D11_VIDEO_PROCESSOR_FORMAT_SUPPORT_OUTPUT))throw std::runtime_error("GPU cannot output NV12");
        hrcheck(hw->video_device->CreateVideoProcessor(enumerator.Get(),0,&processor),"GPU video processor");
        D3D11_VIDEO_PROCESSOR_INPUT_VIEW_DESC iv{};iv.ViewDimension=D3D11_VPIV_DIMENSION_TEXTURE2D;
        hrcheck(hw->video_device->CreateVideoProcessorInputView(rgb.Get(),enumerator.Get(),&iv,&inputView),"GPU processor input");
        D3D11_VIDEO_PROCESSOR_COLOR_SPACE cs{};cs.RGB_Range=0;
        hw->video_context->VideoProcessorSetStreamColorSpace(processor.Get(),0,&cs);cs.YCbCr_Matrix=1;cs.Nominal_Range=1;
        hw->video_context->VideoProcessorSetOutputColorSpace(processor.Get(),&cs);
        hw->video_context->VideoProcessorSetStreamAutoProcessingMode(processor.Get(),0,FALSE);
        RECT srcRect{0,0,sw,sh},dstRect{0,0,ow,oh};hw->video_context->VideoProcessorSetStreamSourceRect(processor.Get(),0,TRUE,&srcRect);hw->video_context->VideoProcessorSetStreamDestRect(processor.Get(),0,TRUE,&dstRect);hw->video_context->VideoProcessorSetOutputTargetRect(processor.Get(),TRUE,&dstRect);
    }
    void openEncoder(int fpsN,int fpsD,int bitrate,const char* codecName,const char* preset){
        const AVCodec* enc=avcodec_find_encoder_by_name(codecName);if(!enc)throw std::runtime_error(std::string("FFmpeg lacks ")+codecName);
        if(intel){
            if(!qsvDeviceRef)avcheck(av_hwdevice_ctx_create_derived(&qsvDeviceRef,AV_HWDEVICE_TYPE_QSV,deviceRef,0),"QSV device from selected D3D11 adapter");
            if(!qsvFramesRef)avcheck(av_hwframe_ctx_create_derived(&qsvFramesRef,AV_PIX_FMT_QSV,qsvDeviceRef,framesRef,AV_HWFRAME_MAP_READ|AV_HWFRAME_MAP_DIRECT),"QSV direct surface pool");
            mappedFrame=av_frame_alloc();if(!mappedFrame)throw std::bad_alloc();
        }
        codec=avcodec_alloc_context3(enc);if(!codec)throw std::bad_alloc();
        codec->width=ow;codec->height=oh;codec->pix_fmt=intel?AV_PIX_FMT_QSV:AV_PIX_FMT_D3D11;codec->time_base={1,90000};codec->framerate={fpsN,fpsD};codec->bit_rate=bitrate;{const std::string rateCodec=codecName;const RateLimits limits=rateCodec=="hevc_qsv"?hevcQsvRateLimits(bitrate):(intel&&rateCodec!="h264_qsv")?RateLimits{0,0}:h264RateLimits(intel,ow,bitrate);codec->rc_max_rate=limits.maxRate;codec->rc_buffer_size=int(limits.bufferSize);}codec->gop_size=std::max(1,fpsN/fpsD);codec->max_b_frames=0;codec->hw_frames_ctx=av_buffer_ref(intel?qsvFramesRef:framesRef);codec->color_range=AVCOL_RANGE_MPEG;codec->colorspace=AVCOL_SPC_BT709;codec->color_primaries=AVCOL_PRI_BT709;codec->color_trc=AVCOL_TRC_BT709;
        AVDictionary* opts=nullptr;
        // Cyclic refresh also pumps AV1 gradients at low bitrates. Both codecs
        // use a long GOP; joins and loss recovery request independent frames.
        codec->gop_size=std::max(1,fpsN/fpsD)*60;
        if(intel){
            // Match the original B580 rate control: target bitrate, driver-selected VBV.
            // NVENC max-rate/small-VBV constraints are not portable to QSV.
            std::string p=preset;
            const char* qsvPreset=p=="p4"?"medium":p=="p5"?"slow":p=="p6"?"slower":p=="p7"?"veryslow":preset;
            dictSet(&opts,"preset",qsvPreset,0);dictSet(&opts,"async_depth","1",0);dictSet(&opts,"look_ahead","0",0);dictSet(&opts,"low_delay_brc","1",0);
            if(std::string(codecName)=="h264_qsv")dictSet(&opts,"profile","high",0);
            if(std::string(codecName)!="av1_qsv")dictSet(&opts,"forced_idr","1",0);
        }else{
            dictSet(&opts,"preset",preset,0);dictSet(&opts,"tune","ull",0);dictSet(&opts,"rc","cbr",0);dictSet(&opts,"zerolatency","1",0);dictSet(&opts,"delay","0",0);dictSet(&opts,"forced-idr","1",0);dictSet(&opts,"profile",std::string(codecName)=="h264_nvenc"?"high":(std::string(codecName)=="av1_nvenc"?"0":"main"),0);
        }
        int opened=avcodec_open2(codec,enc,&opts);av_dict_free(&opts);avcheck(opened,"GPU encoder open");
        frame=av_frame_alloc();packet=av_packet_alloc();if(!frame||!packet)throw std::bad_alloc();
        if(intel)worker=std::make_unique<EncoderWorker>();
    }
    template<class Output> void submit(Output output){
        if(worker){
            if(pendingOutput)throw std::logic_error("GPU output must be finished before next frame");
            pendingOutput=output;completed.clear();if(profiling)queuedAt=std::chrono::steady_clock::now();
            worker->run([this]{encodeNow([this](const uint8_t* p,size_t n,int64_t pts,bool key){completed.push_back({std::vector<uint8_t>(p,p+n),pts,key});});});
        }else encodeNow(output);
    }
    template<class Output> void encodeNow(Output output){
        auto begin=std::chrono::steady_clock::time_point{};
        if(profiling){begin=std::chrono::steady_clock::now();dispatchMs=worker?std::chrono::duration<double,std::milli>(begin-queuedAt).count():0;}
        AVFrame* input=frame;
        if(intel){
            av_frame_unref(mappedFrame);mappedFrame->format=AV_PIX_FMT_QSV;
            mappedFrame->hw_frames_ctx=av_buffer_ref(qsvFramesRef);if(!mappedFrame->hw_frames_ctx)throw std::bad_alloc();
            // This wraps the ID3D11Texture2D handle; DIRECT forbids a copy fallback.
            avcheck(av_hwframe_map(mappedFrame,frame,AV_HWFRAME_MAP_READ|AV_HWFRAME_MAP_DIRECT),"D3D11 to QSV direct map");
            avcheck(av_frame_copy_props(mappedFrame,frame),"QSV frame properties");input=mappedFrame;
        }
        if(profiling){auto now=std::chrono::steady_clock::now();mapMs=std::chrono::duration<double,std::milli>(now-begin).count();begin=now;}
        int sent=avcodec_send_frame(codec,input);
        if(sent<0){char detail[256];av_strerror(sent,detail,sizeof(detail));throw std::runtime_error(std::string("GPU encoder ")+codec->codec->name+" "+std::to_string(ow)+"x"+std::to_string(oh)+" pts="+std::to_string(input->pts)+" send frame: "+detail);}
        for(;;){int n=avcodec_receive_packet(codec,packet);if(n==AVERROR(EAGAIN)||n==AVERROR_EOF)break;avcheck(n,"GPU encoder receive");output(packet->data,packet->size,packet->pts,bool(packet->flags&AV_PKT_FLAG_KEY));++encodedFrames;av_packet_unref(packet);}
        if(profiling)encodeMs=std::chrono::duration<double,std::milli>(std::chrono::steady_clock::now()-begin).count();
        if(mappedFrame)av_frame_unref(mappedFrame);
    }
    void release(){worker.reset();av_packet_free(&packet);av_frame_free(&mappedFrame);av_frame_free(&frame);avcodec_free_context(&codec);av_buffer_unref(&qsvFramesRef);av_buffer_unref(&qsvDeviceRef);av_buffer_unref(&framesRef);av_buffer_unref(&deviceRef);}
public:
    // Call after submitting all four outputs; invokes sinks on the calling thread.
    void finish(){
        if(!worker||!pendingOutput)return;
        worker->wait();auto output=std::move(pendingOutput);pendingOutput=nullptr;
        for(const auto& p:completed)output(p.bytes.data(),p.bytes.size(),p.pts,p.key);
        completed.clear();
    }
    GpuVideo(const GpuVideo&)=delete;
    GpuVideo& operator=(const GpuVideo&)=delete;
    // The NV12 surface is shared, the forced IDR is not: av_frame_ref copies the source's pict_type, so it is set from this encoder's own request.
    template<class Output> void encodeShared(const GpuVideo& source,bool key,Output output){
        if(!source.frame||source.framesRef->data!=framesRef->data)throw std::runtime_error("GPU frame pool mismatch");
        av_frame_unref(frame);avcheck(av_frame_ref(frame,source.frame),"shared NV12 frame");frame->pict_type=key?AV_PICTURE_TYPE_I:AV_PICTURE_TYPE_NONE;submit(output);
    }
    template<class Output> void encode(const uint8_t* data,int stride,int64_t pts,bool key,Output output,int field=-1,bool uploadNew=true){
        av_frame_unref(frame);avcheck(av_hwframe_get_buffer(framesRef,frame,0),"GPU frame");
        if(stageTimer)stageTimer->begin();
        if(uploadNew){hw->device_context->UpdateSubresource(upload.Get(),0,nullptr,data,stride,0);stampUpload();}
        currentField=field;
        if(stageTimer)stageTimer->mark(1);
        if(!direct)prepareRGB(field);else rgbDirty=true;
        if(stageTimer)stageTimer->mark(2);
        scaleAndEncode(pts,key,output);
    }
private:
    void prepareRGB(int field){
        D3D11_VIEWPORT vp{0,0,float(sw),float(sh),0,1};hw->device_context->RSSetViewports(1,&vp);auto target=rtv.Get();hw->device_context->OMSetRenderTargets(1,&target,nullptr);hw->device_context->IASetPrimitiveTopology(D3D11_PRIMITIVE_TOPOLOGY_TRIANGLELIST);hw->device_context->VSSetShader(vs.Get(),nullptr,0);hw->device_context->PSSetShader(ps[field+1].Get(),nullptr,0);auto view=srv.Get();hw->device_context->PSSetShaderResources(0,1,&view);hw->device_context->Draw(3,0);++shaderFrames;
        ID3D11ShaderResourceView* nullSRV=nullptr;hw->device_context->PSSetShaderResources(0,1,&nullSRV);hw->device_context->OMSetRenderTargets(0,nullptr,nullptr);
    }
public:
    template<class Output> void encodeScaled(GpuVideo& source,int64_t pts,bool key,Output output){
        if(source.rgb.Get()!=rgb.Get()||source.hw!=hw)throw std::runtime_error("GPU scaler input mismatch");
        // Source in direct mode, this output on the scaler (fallback): the RGB surface is rendered now, once per input.
        if(!direct&&source.direct&&source.rgbDirty){source.prepareRGB(source.currentField);source.rgbDirty=false;}
        currentField=source.currentField;
        av_frame_unref(frame);avcheck(av_hwframe_get_buffer(framesRef,frame,0),"scaled GPU frame");
        if(stageTimer){stageTimer->begin();stageTimer->mark(1);stageTimer->mark(2);}
        scaleAndEncode(pts,key,output);
    }
private:
    template<class Output> void scaleAndEncode(int64_t pts,bool key,Output output){
        if(direct){direct->render((ID3D11Texture2D*)frame->data[0],srv.Get(),vs.Get(),currentField);++directFrames;}else{
        D3D11_VIDEO_PROCESSOR_OUTPUT_VIEW_DESC ov{};ov.ViewDimension=D3D11_VPOV_DIMENSION_TEXTURE2D;ov.Texture2D.MipSlice=0;
        ComPtr<ID3D11VideoProcessorOutputView> out;hrcheck(hw->video_device->CreateVideoProcessorOutputView((ID3D11Texture2D*)frame->data[0],enumerator.Get(),&ov,&out),"NV12 output view");
        D3D11_VIDEO_PROCESSOR_STREAM stream{};stream.Enable=TRUE;stream.pInputSurface=inputView.Get();
        hrcheck(hw->video_context->VideoProcessorBlt(processor.Get(),out.Get(),0,1,&stream),"GPU scale and NV12 conversion");++processorFrames;}
        if(stageTimer)stageTimer->mark(3);
        frame->pts=pts;frame->pict_type=key?AV_PICTURE_TYPE_I:AV_PICTURE_TYPE_NONE;
        submit(output);
    }
public:
    // Test-only readback; never called by the live stream or its metrics.
    std::vector<uint8_t> probeNV12(){
        auto texture=(ID3D11Texture2D*)frame->data[0];D3D11_TEXTURE2D_DESC desc{};texture->GetDesc(&desc);
        desc.Usage=D3D11_USAGE_STAGING;desc.BindFlags=0;desc.CPUAccessFlags=D3D11_CPU_ACCESS_READ;desc.MiscFlags=0;
        ComPtr<ID3D11Texture2D> staging;hrcheck(hw->device->CreateTexture2D(&desc,nullptr,&staging),"NV12 test staging");
        hw->device_context->CopyResource(staging.Get(),texture);D3D11_MAPPED_SUBRESOURCE map{};hrcheck(hw->device_context->Map(staging.Get(),0,D3D11_MAP_READ,0,&map),"NV12 test readback");
        std::vector<uint8_t> data(size_t(ow)*oh*3/2);
        for(int y=0;y<oh;++y)memcpy(data.data()+size_t(y)*ow,(uint8_t*)map.pData+size_t(y)*map.RowPitch,ow);
        for(int y=0;y<oh/2;++y)memcpy(data.data()+size_t(ow)*oh+size_t(y)*ow,(uint8_t*)map.pData+size_t(desc.Height+y)*map.RowPitch,ow);
        hw->device_context->Unmap(staging.Get(),0);return data;
    }
    std::vector<uint8_t> preview(){
        if(direct)prepareRGB(currentField);
        if(!previewTexture){
            D3D11_VIDEO_PROCESSOR_CONTENT_DESC cd{};cd.InputFrameFormat=D3D11_VIDEO_FRAME_FORMAT_PROGRESSIVE;cd.InputWidth=sw;cd.InputHeight=sh;cd.OutputWidth=320;cd.OutputHeight=180;cd.InputFrameRate={1,1};cd.OutputFrameRate={1,1};cd.Usage=D3D11_VIDEO_USAGE_PLAYBACK_NORMAL;
            hrcheck(hw->video_device->CreateVideoProcessorEnumerator(&cd,&previewEnumerator),"preview enumerator");
            hrcheck(hw->video_device->CreateVideoProcessor(previewEnumerator.Get(),0,&previewProcessor),"preview processor");
            D3D11_TEXTURE2D_DESC td{};td.Width=320;td.Height=180;td.MipLevels=1;td.ArraySize=1;td.Format=DXGI_FORMAT_B8G8R8A8_UNORM;td.SampleDesc.Count=1;td.BindFlags=D3D11_BIND_RENDER_TARGET;
            hrcheck(hw->device->CreateTexture2D(&td,nullptr,&previewTexture),"preview texture");td.BindFlags=0;td.Usage=D3D11_USAGE_STAGING;td.CPUAccessFlags=D3D11_CPU_ACCESS_READ;
            hrcheck(hw->device->CreateTexture2D(&td,nullptr,&previewStage),"preview staging");
            D3D11_VIDEO_PROCESSOR_INPUT_VIEW_DESC iv{};iv.ViewDimension=D3D11_VPIV_DIMENSION_TEXTURE2D;
            hrcheck(hw->video_device->CreateVideoProcessorInputView(rgb.Get(),previewEnumerator.Get(),&iv,&previewInput),"preview input");
            D3D11_VIDEO_PROCESSOR_OUTPUT_VIEW_DESC ov{};ov.ViewDimension=D3D11_VPOV_DIMENSION_TEXTURE2D;
            hrcheck(hw->video_device->CreateVideoProcessorOutputView(previewTexture.Get(),previewEnumerator.Get(),&ov,&previewOutput),"preview output");
            RECT src{0,0,sw,sh},dst{0,0,320,180};hw->video_context->VideoProcessorSetStreamSourceRect(previewProcessor.Get(),0,TRUE,&src);hw->video_context->VideoProcessorSetStreamDestRect(previewProcessor.Get(),0,TRUE,&dst);hw->video_context->VideoProcessorSetOutputTargetRect(previewProcessor.Get(),TRUE,&dst);
            D3D11_VIDEO_PROCESSOR_COLOR_SPACE cs{};hw->video_context->VideoProcessorSetStreamColorSpace(previewProcessor.Get(),0,&cs);hw->video_context->VideoProcessorSetOutputColorSpace(previewProcessor.Get(),&cs);hw->video_context->VideoProcessorSetStreamAutoProcessingMode(previewProcessor.Get(),0,FALSE);
        }
        D3D11_VIDEO_PROCESSOR_STREAM stream{};stream.Enable=TRUE;stream.pInputSurface=previewInput.Get();
        hrcheck(hw->video_context->VideoProcessorBlt(previewProcessor.Get(),previewOutput.Get(),0,1,&stream),"GPU preview scale");
        hw->device_context->CopyResource(previewStage.Get(),previewTexture.Get());D3D11_MAPPED_SUBRESOURCE map{};
        hrcheck(hw->device_context->Map(previewStage.Get(),0,D3D11_MAP_READ,0,&map),"preview readback");
        std::vector<uint8_t> pixels(320*180*4);for(int y=0;y<180;++y)memcpy(pixels.data()+y*320*4,(uint8_t*)map.pData+y*map.RowPitch,320*4);
        hw->device_context->Unmap(previewStage.Get(),0);return pixels;
    }
    // Test-only readback verifies that each output contains only its own temporal field.
    int probeRed(int x,int y){
        if(direct)prepareRGB(currentField);
        D3D11_TEXTURE2D_DESC td{};rgb->GetDesc(&td);td.Usage=D3D11_USAGE_STAGING;td.BindFlags=0;td.CPUAccessFlags=D3D11_CPU_ACCESS_READ;
        ComPtr<ID3D11Texture2D> staging;hrcheck(hw->device->CreateTexture2D(&td,nullptr,&staging),"test staging");hw->device_context->CopyResource(staging.Get(),rgb.Get());D3D11_MAPPED_SUBRESOURCE map{};hrcheck(hw->device_context->Map(staging.Get(),0,D3D11_MAP_READ,0,&map),"test readback");int value=((uint8_t*)map.pData)[y*map.RowPitch+x*4+2];hw->device_context->Unmap(staging.Get(),0);return value;
    }
    ~GpuVideo(){release();}
};
