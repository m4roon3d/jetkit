//go:build windows

package main

import (
	"encoding/json"
	"os"
	"runtime"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	kernel32            = windows.NewLazySystemDLL("kernel32.dll")
	procGetSystemTimes  = kernel32.NewProc("GetSystemTimes")
	procGlobalMemStatus = kernel32.NewProc("GlobalMemoryStatusEx")
	procGetTickCount64  = kernel32.NewProc("GetTickCount64")
	procDiskFree        = kernel32.NewProc("GetDiskFreeSpaceExW")

	pdh                 = windows.NewLazySystemDLL("pdh.dll")
	procPdhOpenQuery    = pdh.NewProc("PdhOpenQueryW")
	procPdhAddEnglish   = pdh.NewProc("PdhAddEnglishCounterW")
	procPdhCollect      = pdh.NewProc("PdhCollectQueryData")
	procPdhGetFormatted = pdh.NewProc("PdhGetFormattedCounterValue")
	procPdhCloseQuery   = pdh.NewProc("PdhCloseQuery")
)

func syscallUTF16(s string) (unsafe.Pointer, error) {
	p, err := windows.UTF16PtrFromString(s)
	return unsafe.Pointer(p), err
}

func ft(f windows.Filetime) uint64 { return uint64(f.HighDateTime)<<32 | uint64(f.LowDateTime) }

func systemTimes() (idle, total uint64) {
	var i, k, u windows.Filetime
	procGetSystemTimes.Call(uintptr(unsafe.Pointer(&i)), uintptr(unsafe.Pointer(&k)), uintptr(unsafe.Pointer(&u)))
	return ft(i), ft(k) + ft(u) // kernel time includes idle time
}

type memStatusEx struct {
	Length               uint32
	MemoryLoad           uint32
	TotalPhys            uint64
	AvailPhys            uint64
	TotalPageFile        uint64
	AvailPageFile        uint64
	TotalVirtual         uint64
	AvailVirtual         uint64
	AvailExtendedVirtual uint64
}

func memStatus() memStatusEx {
	m := memStatusEx{Length: uint32(unsafe.Sizeof(memStatusEx{}))}
	procGlobalMemStatus.Call(uintptr(unsafe.Pointer(&m)))
	return m
}

func uptime() time.Duration {
	r, _, _ := procGetTickCount64.Call()
	return time.Duration(r) * time.Millisecond
}

func diskFree(path string) (free, total uint64, ok bool) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return
	}
	var avail, tot, totFree uint64
	r, _, _ := procDiskFree.Call(uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&avail)), uintptr(unsafe.Pointer(&tot)), uintptr(unsafe.Pointer(&totFree)))
	return avail, tot, r != 0
}

func systemDrive() string {
	if d := os.Getenv("SystemDrive"); d != "" {
		return d + `\`
	}
	return `C:\`
}

// procSample is one process at one moment.
type procSample struct {
	PID   uint32
	Name  string
	CPU   uint64 // 100-ns units, user+kernel
	Mem   uint64 // private working set (what Task Manager shows as Memory)
	IO    uint64 // bytes read+written
	Start int64
}

func sampleProcesses() map[uint32]procSample {
	buf := make([]byte, 1<<20)
	for {
		var n uint32
		err := windows.NtQuerySystemInformation(windows.SystemProcessInformation, unsafe.Pointer(&buf[0]), uint32(len(buf)), &n)
		if err == nil {
			break
		}
		if len(buf) >= 64<<20 {
			return nil
		}
		buf = make([]byte, len(buf)*2)
	}
	out := map[uint32]procSample{}
	off := 0
	for {
		p := (*windows.SYSTEM_PROCESS_INFORMATION)(unsafe.Pointer(&buf[off]))
		pid := uint32(p.UniqueProcessID)
		name := "System Idle Process"
		if p.ImageName.Length > 0 {
			name = p.ImageName.String()
		}
		if pid != 0 {
			out[pid] = procSample{
				PID: pid, Name: name,
				CPU:   uint64(p.UserTime + p.KernelTime),
				Mem:   uint64(p.WorkingSetPrivateSize),
				IO:    uint64(p.ReadTransferCount + p.WriteTransferCount),
				Start: p.CreateTime,
			}
		}
		if p.NextEntryOffset == 0 {
			break
		}
		off += int(p.NextEntryOffset)
	}
	return out
}

// diskBusy samples the "% Idle Time" counter of all physical disks over the given window.
type pdhCounterValue struct {
	CStatus uint32
	_       uint32
	Double  float64
}

func startDiskCounter() (query, counter uintptr, ok bool) {
	if procPdhOpenQuery.Find() != nil {
		return 0, 0, false
	}
	if r, _, _ := procPdhOpenQuery.Call(0, 0, uintptr(unsafe.Pointer(&query))); r != 0 {
		return 0, 0, false
	}
	path, _ := windows.UTF16PtrFromString(`\PhysicalDisk(_Total)\% Idle Time`)
	if r, _, _ := procPdhAddEnglish.Call(query, uintptr(unsafe.Pointer(path)), 0, uintptr(unsafe.Pointer(&counter))); r != 0 {
		procPdhCloseQuery.Call(query)
		return 0, 0, false
	}
	procPdhCollect.Call(query)
	return query, counter, true
}

func finishDiskCounter(query, counter uintptr) (float64, bool) {
	defer procPdhCloseQuery.Call(query)
	procPdhCollect.Call(query)
	var v pdhCounterValue
	if r, _, _ := procPdhGetFormatted.Call(counter, 0x00000200|0x00008000, 0, uintptr(unsafe.Pointer(&v))); r != 0 {
		return 0, false
	}
	busy := 100 - v.Double
	if busy < 0 {
		busy = 0
	}
	if busy > 100 {
		busy = 100
	}
	return busy, true
}

func registerSnapshot() {
	register("snapshot", func(json.RawMessage) (any, error) {
		const window = 1500 * time.Millisecond
		q, c, diskOK := startDiskCounter()
		i0, t0 := systemTimes()
		p0 := sampleProcesses()
		start := time.Now()
		time.Sleep(window)
		i1, t1 := systemTimes()
		p1 := sampleProcesses()
		elapsed := time.Since(start)

		snap := Snapshot{Cores: runtime.NumCPU()}
		if t1 > t0 {
			snap.CPU = 100 * (1 - float64(i1-i0)/float64(t1-t0))
		}
		if diskOK {
			snap.Disk, snap.DiskKnown = finishDiskCounter(q, c)
		}
		m := memStatus()
		snap.MemTotal, snap.MemUsed = m.TotalPhys, m.TotalPhys-m.AvailPhys
		snap.CommitTotal, snap.CommitUsed = m.TotalPageFile, m.TotalPageFile-m.AvailPageFile
		snap.UptimeHours = uptime().Hours()
		snap.SysDrive = systemDrive()
		snap.DriveFree, snap.DriveTotal, _ = diskFree(snap.SysDrive)
		if s, err := activeScheme(); err == nil {
			snap.PowerPlan, snap.PowerSaver = s.Name, s.GUID == guidSaver
		}

		denom := float64(elapsed.Nanoseconds()/100) * float64(snap.Cores)
		var procs []ProcStat
		for pid, b := range p1 {
			ps := ProcStat{PID: pid, Name: b.Name, Mem: b.Mem}
			if a, ok := p0[pid]; ok && a.Start == b.Start {
				if b.CPU > a.CPU && denom > 0 {
					ps.CPU = 100 * float64(b.CPU-a.CPU) / denom
				}
				if b.IO > a.IO {
					ps.IO = float64(b.IO-a.IO) / elapsed.Seconds()
				}
			}
			procs = append(procs, ps)
		}
		buildSnapshot(&snap, procs)
		return snap, nil
	})
}
