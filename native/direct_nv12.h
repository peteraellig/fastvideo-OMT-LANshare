#pragma once

// Fused GPU UYVY -> scaled NV12. Preserve YUV samples, avoiding the RGB roundtrip.
// Each output pixel integrates its source footprint (area filter). Bob uses only
// the selected temporal field; out-of-range samples replicate its edge row.
class DirectNv12 {
    AVD3D11VADeviceContext* hw;
    ComPtr<ID3D11PixelShader> shaders[3][2];
public:
    DirectNv12(AVD3D11VADeviceContext* device,int sw,int sh,int ow,int oh):hw(device){
        for(int mode=0;mode<3;++mode)for(int plane=0;plane<2;++plane){
            std::string source="Texture2D<float4> src:register(t0);\n";
            source+="float3 pixel(int2 p){p=clamp(p,int2(0,0),int2("+std::to_string(sw-1)+","+std::to_string(sh-1)+"));float4 v=src.Load(int3(p.x/2,p.y,0));";
            if(mode){int parity=mode-1;source+="if((p.y&1)!="+std::to_string(parity)+"){int a=max(p.y-1,"+std::to_string(parity)+");int b=min(p.y+1,"+std::to_string(sh-2+parity)+");v=(src.Load(int3(p.x/2,a,0))+src.Load(int3(p.x/2,b,0)))*0.5;}";}
            source+="return float3((p.x&1)?v.a:v.g,v.r,v.b);}\n";
            source+="float4 main(float4 pos:SV_POSITION):SV_TARGET{float2 scale=float2("+std::to_string(double(sw)*(plane?2:1)/ow)+","+std::to_string(double(sh)*(plane?2:1)/oh)+");float2 lo=floor(pos.xy)*scale,hi=lo+scale;float3 sum=0;float weight=0;";
            source+="[loop]for(int y=int(floor(lo.y));y<int(ceil(hi.y));++y){float wy=max(0,min(hi.y,y+1.0)-max(lo.y,float(y)));[loop]for(int x=int(floor(lo.x));x<int(ceil(hi.x));++x){float w=wy*max(0,min(hi.x,x+1.0)-max(lo.x,float(x)));sum+=pixel(int2(x,y))*w;weight+=w;}}float3 value=sum/max(weight,0.00001);";
            source+=plane?"return float4(value.gb,0,1);}":"return float4(value.r,0,0,1);}";
            ComPtr<ID3DBlob> code,errors;HRESULT result=D3DCompile(source.data(),source.size(),nullptr,nullptr,nullptr,"main","ps_5_0",D3DCOMPILE_OPTIMIZATION_LEVEL3,0,&code,&errors);
            if(FAILED(result))throw std::runtime_error("Direct NV12 shader: "+std::string(errors?(const char*)errors->GetBufferPointer():"compile failure"));
            hrcheck(hw->device->CreatePixelShader(code->GetBufferPointer(),code->GetBufferSize(),nullptr,&shaders[mode][plane]),"Direct NV12 shader");
        }
    }
    void views(ID3D11Texture2D* texture,ComPtr<ID3D11RenderTargetView> (&targets)[2]){
        D3D11_RENDER_TARGET_VIEW_DESC desc{};desc.ViewDimension=D3D11_RTV_DIMENSION_TEXTURE2D;
        for(int p=0;p<2;++p){desc.Format=p?DXGI_FORMAT_R8G8_UNORM:DXGI_FORMAT_R8_UNORM;hrcheck(hw->device->CreateRenderTargetView(texture,&desc,&targets[p]),"NV12 plane render target");}
    }
    void render(ID3D11Texture2D* texture,ID3D11ShaderResourceView* input,ID3D11VertexShader* vertex,int field){
        ComPtr<ID3D11RenderTargetView> targets[2];views(texture,targets);
        D3D11_TEXTURE2D_DESC desc{};texture->GetDesc(&desc);
        hw->device_context->IASetPrimitiveTopology(D3D11_PRIMITIVE_TOPOLOGY_TRIANGLELIST);hw->device_context->VSSetShader(vertex,nullptr,0);hw->device_context->PSSetShaderResources(0,1,&input);
        for(int plane=0;plane<2;++plane){
            D3D11_VIEWPORT viewport{0,0,float(desc.Width/(plane?2:1)),float(desc.Height/(plane?2:1)),0,1};hw->device_context->RSSetViewports(1,&viewport);
            auto target=targets[plane].Get();hw->device_context->OMSetRenderTargets(1,&target,nullptr);hw->device_context->PSSetShader(shaders[field+1][plane].Get(),nullptr,0);hw->device_context->Draw(3,0);
        }
        ID3D11ShaderResourceView* empty=nullptr;hw->device_context->PSSetShaderResources(0,1,&empty);hw->device_context->OMSetRenderTargets(0,nullptr,nullptr);
    }
};
