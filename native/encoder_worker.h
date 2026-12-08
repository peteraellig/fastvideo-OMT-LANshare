#pragma once
#include <condition_variable>
#include <functional>
#include <future>
#include <mutex>
#include <thread>

// One persistent worker and at most one outstanding frame per encoder.
// FFmpeg's QSV send/receive blocks while synchronizing hardware. Independent
// sessions can wait concurrently, while packet emission stays on the main thread.
class EncoderWorker {
    std::mutex mutex;
    std::condition_variable ready;
    std::packaged_task<void()> job;
    std::future<void> completion;
    bool stopping=false;
    std::thread thread;
public:
    EncoderWorker():thread([this]{
        for(;;){
            std::packaged_task<void()> next;
            {std::unique_lock lock(mutex);ready.wait(lock,[this]{return stopping||job.valid();});
                if(stopping&&!job.valid())return;next=std::move(job);}
            next();
        }
    }){}
    void run(std::function<void()> work){
        if(completion.valid())throw std::logic_error("Encoder frame not collected");
        {std::lock_guard lock(mutex);job=std::packaged_task<void()>(std::move(work));completion=job.get_future();}
        ready.notify_one();
    }
    void wait(){if(completion.valid())completion.get();}
    ~EncoderWorker(){
        try{wait();}catch(...){}
        {std::lock_guard lock(mutex);stopping=true;}ready.notify_one();thread.join();
    }
};
