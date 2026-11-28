//go:build !windows && !linux && !darwin

package main

func getTotalRAMGB() int {
	return 16 // Safe default fallback
}
