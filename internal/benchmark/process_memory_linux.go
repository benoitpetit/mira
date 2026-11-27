//go:build linux

package benchmark

import (
	"bufio"
	"fmt"
	"os"
	"strconv"
	"strings"
)

func readProcessMemory() (uint64, string, error) {
	file, err := os.Open("/proc/self/status")
	if err != nil {
		return 0, "", err
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) >= 2 && fields[0] == "VmRSS:" {
			kibibytes, err := strconv.ParseUint(fields[1], 10, 64)
			if err != nil {
				return 0, "", fmt.Errorf("parse process resident set size: %w", err)
			}
			return kibibytes * 1024, "resident_set", nil
		}
	}
	if err := scanner.Err(); err != nil {
		return 0, "", err
	}
	return 0, "", fmt.Errorf("VmRSS was not present in /proc/self/status")
}
