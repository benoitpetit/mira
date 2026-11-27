//go:build windows

package benchmark

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

type processMemoryCounters struct {
	Size                    uint32
	PageFaultCount          uint32
	PeakWorkingSetSize      uintptr
	WorkingSetSize          uintptr
	QuotaPeakPagedPoolUsage uintptr
	QuotaPagedPoolUsage     uintptr
	QuotaPeakNonPagedPool   uintptr
	QuotaNonPagedPool       uintptr
	PagefileUsage           uintptr
	PeakPagefileUsage       uintptr
	PrivateUsage            uintptr
}

func readProcessMemory() (uint64, string, error) {
	process, err := windows.GetCurrentProcess()
	if err != nil {
		return 0, "", err
	}
	api := windows.NewLazySystemDLL("psapi.dll").NewProc("GetProcessMemoryInfo")
	counters := processMemoryCounters{Size: uint32(unsafe.Sizeof(processMemoryCounters{}))}
	result, _, callErr := api.Call(uintptr(process), uintptr(unsafe.Pointer(&counters)), uintptr(counters.Size))
	if result == 0 {
		if callErr != windows.ERROR_SUCCESS {
			return 0, "", fmt.Errorf("GetProcessMemoryInfo: %w", callErr)
		}
		return 0, "", fmt.Errorf("GetProcessMemoryInfo returned failure")
	}
	return uint64(counters.WorkingSetSize), "working_set", nil
}
