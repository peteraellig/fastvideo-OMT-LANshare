#pragma once
#include <algorithm>
#include <cstdint>
#include <stdexcept>

// Any packed-UYVY size up to UHD. Interlaced input becomes one picture per field (bob).
struct VideoFormat {
    int width,height,n,d;
    bool interlaced;
    int outputN()const{return n*(interlaced?2:1);}
    int64_t fieldTicks(int field)const{return int64_t(field)*90000*d/outputN();}
    void validate()const{
        if(n<=0||d<=0||n>120000||d>10000||int64_t(outputN())>int64_t(120)*d)throw std::runtime_error("Unsupported source frame rate");
        if(width<160||width>3840||width%2||height<90||height>2160||(interlaced&&height%2))throw std::runtime_error("Unsupported source size (160x90 to 3840x2160, even width)");
    }
};

// Source size, scaled down to fit if necessary (never up); even numbers for NV12.
inline void outputSize(int width,int height,int maxWidth,int maxHeight,int& outWidth,int& outHeight){
    const double scale=std::min({1.0,double(maxWidth)/width,double(maxHeight)/height});
    outWidth=std::max(2,int(width*scale+.001)/2*2);outHeight=std::max(2,int(height*scale+.001)/2*2);
}
