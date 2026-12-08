#pragma once
#include <array>
#include <chrono>
#include <thread>

// Diagnostic-only GPU timestamps. Read after encoder completion, outside the
// measured pipeline. Never enabled by the live streaming path.
class GpuStageTimer {
    ComPtr<ID3D11Query> disjoint;
    std::array<ComPtr<ID3D11Query>,4> stamps;
    ID3D11DeviceContext* context;
    void read(ID3D11Query* query,void* data,UINT bytes){
        auto limit=std::chrono::steady_clock::now()+std::chrono::seconds(2);
        for(;;){HRESULT result=context->GetData(query,data,bytes,0);if(result==S_OK)return;hrcheck(result,"GPU timing query");
            if(std::chrono::steady_clock::now()>limit)throw std::runtime_error("GPU timing query timeout");std::this_thread::yield();}
    }
public:
    GpuStageTimer(ID3D11Device* device,ID3D11DeviceContext* dc):context(dc){
        D3D11_QUERY_DESC desc{D3D11_QUERY_TIMESTAMP_DISJOINT,0};hrcheck(device->CreateQuery(&desc,&disjoint),"GPU disjoint query");
        desc.Query=D3D11_QUERY_TIMESTAMP;for(auto& stamp:stamps)hrcheck(device->CreateQuery(&desc,&stamp),"GPU timestamp query");
    }
    void begin(){context->Begin(disjoint.Get());mark(0);}
    void mark(int index){context->End(stamps[index].Get());if(index==3)context->End(disjoint.Get());}
    std::array<double,3> collect(){
        D3D11_QUERY_DATA_TIMESTAMP_DISJOINT clock{};read(disjoint.Get(),&clock,sizeof(clock));
        if(clock.Disjoint||!clock.Frequency)throw std::runtime_error("Disjoint GPU timing sample");
        std::array<UINT64,4> ticks{};for(int i=0;i<4;++i)read(stamps[i].Get(),&ticks[i],sizeof(ticks[i]));
        return {1000.0*(ticks[1]-ticks[0])/clock.Frequency,1000.0*(ticks[2]-ticks[1])/clock.Frequency,1000.0*(ticks[3]-ticks[2])/clock.Frequency};
    }
};
