package main

import (
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// The computer's load for the footer of the program window. CPU and RAM as in FastVideo,
// LANshare's share from the job that holds this program and every media process,
// GPU and NVENC through NVML (whole device, NVIDIA only), network from the hardware adapters.

// sentBytes counts what the viewers get: RTP payload plus about 50 bytes per packet
// (RTP 12, SRTP tag 10, UDP 8, IPv4 20).
var sentBytes atomic.Uint64

const packetOverhead = 50

var (
	kernel32           = windows.NewLazySystemDLL("kernel32.dll")
	getSystemTimes     = kernel32.NewProc("GetSystemTimes")
	globalMemoryStatus = kernel32.NewProc("GlobalMemoryStatusEx")
	processMemoryInfo  = kernel32.NewProc("K32GetProcessMemoryInfo")
)

type systemStats struct {
	CPUName  string  `json:"cpuName"`
	CPU      float64 `json:"cpu"`      // % of all cores
	CPUOwn   float64 `json:"cpuOwn"`   // LANshare, % of all cores
	RAMTotal uint64  `json:"ramTotal"` // bytes
	RAMUsed  uint64  `json:"ramUsed"`  // bytes
	RAMOwn   uint64  `json:"ramOwn"`   // working sets of LANshare's processes
	NetOut   float64 `json:"netOut"`   // Mbit/s, all hardware adapters
	NetIn    float64 `json:"netIn"`    // Mbit/s
	NetOwn   float64 `json:"netOwn"`   // Mbit/s to the viewers
	GPUName  string  `json:"gpuName"`  // empty without NVML
	GPU      int     `json:"gpu"`      // %, -1 unknown
	Encoder  int     `json:"encoder"`  // %, -1 unknown
	Valid    bool    `json:"valid"`    // false until two samples exist
}

type systemSampler struct {
	job     windows.Handle
	gpu     *nvml
	mu      sync.Mutex
	latest  systemStats
	cpuName string
	// previous sample
	at                         time.Time
	idle, kernel, user, jobCPU uint64
	netIn, netOut, own         uint64
}

func startSystemSampler(job windows.Handle) *systemSampler {
	s := &systemSampler{job: job, gpu: openNVML(), cpuName: cpuName()}
	s.sample()
	go func() {
		for range time.Tick(2 * time.Second) {
			s.sample()
		}
	}()
	return s
}

func (s *systemSampler) stats() systemStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.latest
}

func (s *systemSampler) sample() {
	now := time.Now()
	st := systemStats{CPUName: s.cpuName, GPU: -1, Encoder: -1}
	var idleF, kernelF, userF syscall.Filetime
	ok, _, _ := getSystemTimes.Call(uintptr(unsafe.Pointer(&idleF)), uintptr(unsafe.Pointer(&kernelF)), uintptr(unsafe.Pointer(&userF)))
	value := func(f syscall.Filetime) uint64 { return uint64(f.HighDateTime)<<32 | uint64(f.LowDateTime) }
	idle, kernel, user := value(idleF), value(kernelF), value(userF)
	jobCPU := s.jobTimes()
	netIn, netOut := networkOctets()
	own := sentBytes.Load()

	if ok != 0 && !s.at.IsZero() {
		total := float64((kernel - s.kernel) + (user - s.user)) // kernel time includes idle: all cores × wall time
		seconds := now.Sub(s.at).Seconds()
		if total > 0 && seconds > 0 {
			st.CPU = clampPercent(100 * (1 - float64(idle-s.idle)/total))
			st.CPUOwn = clampPercent(100 * float64(jobCPU-s.jobCPU) / total)
			mbit := func(now, before uint64) float64 {
				if now < before { // adapter list changed
					return 0
				}
				return float64(now-before) * 8 / seconds / 1e6
			}
			st.NetIn, st.NetOut, st.NetOwn = mbit(netIn, s.netIn), mbit(netOut, s.netOut), mbit(own, s.own)
			st.Valid = true
		}
	}
	s.at, s.idle, s.kernel, s.user, s.jobCPU = now, idle, kernel, user, jobCPU
	s.netIn, s.netOut, s.own = netIn, netOut, own

	var memory struct {
		Length, Load                                                               uint32
		Total, Available, PageTotal, PageFree, VirtualTotal, VirtualFree, Extended uint64
	}
	memory.Length = uint32(unsafe.Sizeof(memory))
	globalMemoryStatus.Call(uintptr(unsafe.Pointer(&memory)))
	st.RAMTotal, st.RAMUsed = memory.Total, memory.Total-memory.Available
	st.RAMOwn = s.jobMemory()
	if s.gpu != nil {
		st.GPUName = s.gpu.name
		st.GPU, st.Encoder = s.gpu.utilization()
	}
	s.mu.Lock()
	s.latest = st
	s.mu.Unlock()
}

func clampPercent(v float64) float64 { return min(100, max(0, v)) }

// jobTimes is the CPU time (100 ns) of every process that ever ran in the job, ended ones included.
func (s *systemSampler) jobTimes() uint64 {
	if s.job == 0 {
		return 0
	}
	var info struct {
		TotalUserTime, TotalKernelTime, ThisPeriodUserTime, ThisPeriodKernelTime int64
		PageFaults, TotalProcesses, ActiveProcesses, TotalTerminatedProcesses    uint32
	}
	if windows.QueryInformationJobObject(s.job, windows.JobObjectBasicAccountingInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)), nil) != nil {
		return 0
	}
	return uint64(info.TotalUserTime + info.TotalKernelTime)
}

// jobMemory adds the working sets of the processes now in the job.
func (s *systemSampler) jobMemory() uint64 {
	if s.job == 0 {
		return 0
	}
	var list struct {
		Assigned, InList uint32
		IDs              [128]uintptr
	}
	if windows.QueryInformationJobObject(s.job, windows.JobObjectBasicProcessIdList,
		uintptr(unsafe.Pointer(&list)), uint32(unsafe.Sizeof(list)), nil) != nil {
		return 0
	}
	var sum uint64
	for _, id := range list.IDs[:min(int(list.InList), len(list.IDs))] {
		process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(id))
		if err != nil {
			continue
		}
		var counters struct {
			Size, PageFaults                                         uint32
			PeakWorkingSet, WorkingSet                               uintptr
			PeakPagedPool, PagedPool, PeakNonPagedPool, NonPagedPool uintptr
			Pagefile, PeakPagefile                                   uintptr
		}
		counters.Size = uint32(unsafe.Sizeof(counters))
		if ok, _, _ := processMemoryInfo.Call(uintptr(process), uintptr(unsafe.Pointer(&counters)), uintptr(counters.Size)); ok != 0 {
			sum += uint64(counters.WorkingSet)
		}
		windows.CloseHandle(process)
	}
	return sum
}

// networkOctets sums the physical adapters that are up; virtual adapters and filters would count twice.
func networkOctets() (in, out uint64) {
	var table *windows.MibIfTable2
	if windows.GetIfTable2Ex(windows.MibIfTableNormal, &table) != nil {
		return 0, 0
	}
	defer windows.FreeMibTable(unsafe.Pointer(table))
	rows := unsafe.Slice(&table.Table[0], table.NumEntries)
	for i := range rows {
		row := &rows[i]
		const hardwareInterface = 1 // InterfaceAndOperStatusFlags bit 0
		if row.InterfaceAndOperStatusFlags&hardwareInterface == 0 || row.OperStatus != windows.IfOperStatusUp ||
			row.Type == windows.IF_TYPE_SOFTWARE_LOOPBACK {
			continue
		}
		in += row.InOctets
		out += row.OutOctets
	}
	return in, out
}

func cpuName() string {
	name := os.Getenv("PROCESSOR_IDENTIFIER")
	if key, err := registry.OpenKey(registry.LOCAL_MACHINE, `HARDWARE\DESCRIPTION\System\CentralProcessor\0`, registry.QUERY_VALUE); err == nil {
		if value, _, err := key.GetStringValue("ProcessorNameString"); err == nil {
			name = value
		}
		key.Close()
	}
	return strings.Join(strings.Fields(name), " ")
}

// nvml reads the first NVIDIA GPU, as FastVideo's gpu_monitor.h does: no subprocess, whole device.
type nvml struct {
	device             uintptr
	name               string
	rates, encoderRate *windows.LazyProc
}

func openNVML() *nvml {
	dir, err := windows.GetSystemDirectory()
	if err != nil {
		return nil
	}
	dll := windows.NewLazyDLL(dir + `\nvml.dll`)
	if dll.Load() != nil {
		return nil
	}
	call := func(name string, args ...uintptr) bool {
		proc := dll.NewProc(name)
		if proc.Find() != nil {
			return false
		}
		r, _, _ := proc.Call(args...)
		return r == 0
	}
	var count uint32
	g := &nvml{rates: dll.NewProc("nvmlDeviceGetUtilizationRates"), encoderRate: dll.NewProc("nvmlDeviceGetEncoderUtilization")}
	if !call("nvmlInit_v2") || !call("nvmlDeviceGetCount_v2", uintptr(unsafe.Pointer(&count))) || count == 0 ||
		!call("nvmlDeviceGetHandleByIndex_v2", 0, uintptr(unsafe.Pointer(&g.device))) {
		return nil
	}
	var label [96]byte
	if call("nvmlDeviceGetName", g.device, uintptr(unsafe.Pointer(&label[0])), uintptr(len(label))) {
		g.name = windows.ByteSliceToString(label[:])
	}
	return g
}

func (g *nvml) utilization() (gpu, encoder int) {
	gpu, encoder = -1, -1
	var rates struct{ GPU, Memory uint32 }
	if g.rates.Find() == nil {
		if r, _, _ := g.rates.Call(g.device, uintptr(unsafe.Pointer(&rates))); r == 0 && rates.GPU <= 100 {
			gpu = int(rates.GPU)
		}
	}
	var value, period uint32
	if g.encoderRate.Find() == nil {
		if r, _, _ := g.encoderRate.Call(g.device, uintptr(unsafe.Pointer(&value)), uintptr(unsafe.Pointer(&period))); r == 0 && value <= 100 {
			encoder = int(value)
		}
	}
	return gpu, encoder
}
