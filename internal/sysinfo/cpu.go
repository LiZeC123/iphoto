package sysinfo

import (
	"os"
	"os/exec"
	"runtime"
	"strings"
)

func cpuModel() string {
	switch runtime.GOOS {
	case "linux":
		data, _ := os.ReadFile("/proc/cpuinfo")
		for _, line := range strings.Split(string(data), "\n") {
			parts := strings.SplitN(line, ":", 2)
			if len(parts) == 2 {
				name := strings.ToLower(strings.TrimSpace(parts[0]))
				if name == "model name" || name == "hardware" {
					return strings.TrimSpace(parts[1])
				}
			}
		}
	case "darwin":
		if out, err := exec.Command("sysctl", "-n", "machdep.cpu.brand_string").Output(); err == nil {
			return strings.TrimSpace(string(out))
		}
	case "windows":
		for _, key := range []string{"PROCESSOR_IDENTIFIER", "PROCESSOR_ARCHITECTURE"} {
			if value := strings.TrimSpace(os.Getenv(key)); value != "" {
				return value
			}
		}
	}
	return runtime.GOARCH
}
