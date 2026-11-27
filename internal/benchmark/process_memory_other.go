//go:build !windows && !linux

package benchmark

import "runtime"

func readProcessMemory() (uint64, string, error) {
	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)
	return stats.Sys, "go_runtime_sys", nil
}
