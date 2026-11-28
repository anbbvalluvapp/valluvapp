//go:build linux

package main

import (
	"fmt"
	"os"
	"strings"
)

func getTotalRAMGB() int {
	data, err := os.ReadFile("/proc/meminfo")
	if err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			if strings.HasPrefix(line, "MemTotal:") {
				fields := strings.Fields(line)
				if len(fields) >= 2 {
					var kb uint64
					if _, err := fmt.Sscanf(fields[1], "%d", &kb); err == nil && kb > 0 {
						return int(kb / (1024 * 1024))
					}
				}
			}
		}
	}
	return 16
}
