#pragma once
#include <cmath>
#include <cstdint>
#include <limits>
#include <stdexcept>

// Confirm live video time before admitting either medium. Wall time is a
// monotonic clock in seconds; source time is the shared 100-ns SDK timecode.
class SourceClock {
    bool seen=false,live=false;
    int64_t previous=0,start=0,origin=0;
    double previousWall=0,startWall=0;
public:
    bool ready()const{return live;}
    bool observe(int64_t timestamp,double wall){
        if(timestamp<0||timestamp==std::numeric_limits<int64_t>::max())throw std::runtime_error("Missing source video timecode");
        if(!seen){seen=true;previous=start=timestamp;previousWall=startWall=wall;return false;}
        const double sourceDelta=double(timestamp-previous)/10000000.0;
        const double arrivalDelta=wall-previousWall;
        if(live){
            // Duplicates are harmless. A reset must restart the shared A/V
            // timeline, rather than discard video until its old PTS catches up.
            if(timestamp==previous)return false;
            if(sourceDelta<0||std::abs(sourceDelta-arrivalDelta)>1.0)throw std::runtime_error("Source timecode discontinuity; restarting common audio/video timeline");
            previous=timestamp;previousWall=wall;return true;
        }
        previous=timestamp;previousWall=wall;
        if(sourceDelta<=0||std::abs(sourceDelta-arrivalDelta)>.25||std::abs(double(timestamp-start)/10000000.0-(wall-startWall))>.1){start=timestamp;startWall=wall;return false;}
        if(wall-startWall<.75)return false;
        origin=timestamp;live=true;return true;
    }
    int64_t ticks(int64_t timestamp,int rate)const{
        if(!live)throw std::logic_error("Source clock not ready");
        const int64_t delta=timestamp-origin;
        return delta/10000000*rate+(delta%10000000)*rate/10000000;
    }
};
