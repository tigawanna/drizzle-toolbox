//go:build linux

package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// launched is when the kernel started this process.
var launched = func() time.Time {
	up, _ := os.ReadFile("/proc/uptime")
	seconds, _ := strconv.ParseFloat(strings.Fields(string(up) + " 0")[0], 64)
	return time.Now().Add(-time.Duration((seconds - ticks(stat(os.Getpid()), 21)) * float64(time.Second)))
}()

// usage is what the app takes, over all of its processes: a webview has several.
type usage struct {
	Processes int     `json:"processes"`
	MB        float64 `json:"mb"`    // memory, with shared pages split between their users
	GPUMB     float64 `json:"gpuMb"` // buffers the graphics driver holds for it
}

// stat returns the fields of /proc/pid/stat, starting at the third (index 2).
func stat(pid int) []string {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return nil
	}
	_, rest, _ := bytes.Cut(data[bytes.LastIndexByte(data, ')'):], []byte(" "))
	return append([]string{"", ""}, strings.Fields(string(rest))...)
}

// ticks reads a time field, in seconds. The kernel counts it in hundredths.
func ticks(fields []string, i int) float64 {
	if i >= len(fields) {
		return 0
	}
	n, _ := strconv.ParseFloat(fields[i], 64)
	return n / 100
}

// family lists this process and everything it started.
func family() []int {
	parents := map[int]int{}
	entries, _ := filepath.Glob("/proc/[0-9]*")
	for _, e := range entries {
		pid, _ := strconv.Atoi(filepath.Base(e))
		if f := stat(pid); len(f) > 3 {
			parents[pid], _ = strconv.Atoi(f[3])
		}
	}
	var out []int
	for pid := range parents {
		for up := pid; up > 1; up = parents[up] {
			if up == os.Getpid() {
				out = append(out, pid)
				break
			}
		}
	}
	return out
}

func cpuTime() time.Duration {
	total := 0.
	for _, pid := range family() {
		f := stat(pid)
		total += ticks(f, 13) + ticks(f, 14)
	}
	return time.Duration(total * float64(time.Second))
}

func measure() usage {
	var u usage
	clients := map[string]float64{} // one graphics client can be open several times
	for _, pid := range family() {
		u.Processes++
		rollup, err := os.ReadFile(fmt.Sprintf("/proc/%d/smaps_rollup", pid))
		if err != nil {
			fmt.Fprintln(os.Stderr, "memory of process", pid, "is missing:", err)
		}
		u.MB += field(rollup, "Pss:") / 1024
		infos, _ := filepath.Glob(fmt.Sprintf("/proc/%d/fdinfo/*", pid))
		for _, path := range infos {
			info, _ := os.ReadFile(path)
			if id := field(info, "drm-client-id:"); id > 0 {
				clients[fmt.Sprint(id)] = field(info, "drm-resident-system0:") / 1024
			}
		}
	}
	for _, mb := range clients {
		u.GPUMB += mb
	}
	u.MB, u.GPUMB = round(u.MB), round(u.GPUMB)
	return u
}

// field finds "name: 123 kB" in a proc file. Graphics drivers may say MiB instead.
func field(data []byte, name string) float64 {
	for line := range strings.Lines(string(data)) {
		if rest, ok := strings.CutPrefix(line, name); ok {
			parts := strings.Fields(rest)
			if len(parts) == 0 {
				return 0
			}
			n, _ := strconv.ParseFloat(parts[0], 64)
			if len(parts) > 1 && parts[1] == "MiB" {
				n *= 1024
			}
			return n
		}
	}
	return 0
}
