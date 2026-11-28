//go:build darwin

package main

import (
	"fmt"
	"os/exec"
	"strings"
)

func getTotalRAMGB() int {
	out, err := exec.Command("sysctl", "-n", "hw.memsize").Output()
	if err == nil {
		var bytes uint64
		if _, err := fmt.Sscanf(strings.TrimSpace(string(out)), "%d", &bytes); err == nil && bytes > 0 {
			return int(bytes / (1024 * 1024 * 1024))
		}
	}
	return 16
}
