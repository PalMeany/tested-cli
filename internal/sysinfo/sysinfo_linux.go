//go:build linux

package sysinfo

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

func collectOS(in *Info) {
	if b, err := os.ReadFile("/proc/cpuinfo"); err == nil {
		model, cores, sockets, mhz, flags := ParseCPUInfo(string(b))
		in.CPUModel, in.Cores, in.Sockets, in.CurMHz, in.CPUFlags = model, cores, sockets, mhz, flags
	}
	if in.CPUModel == "" {
		in.CPUModel = readTrim("/proc/device-tree/model")
	}
	if in.CPUModel == "" {
		in.CPUModel = "unknown " + in.Arch
	}
	in.MaxMHz = khzFile("/sys/devices/system/cpu/cpu0/cpufreq/cpuinfo_max_freq")
	in.BaseMHz = khzFile("/sys/devices/system/cpu/cpu0/cpufreq/base_frequency")
	if cur := CurrentMHz(); cur > 0 {
		in.CurMHz = cur
	}
	if b, err := os.ReadFile("/proc/meminfo"); err == nil {
		in.RAMBytes, in.RAMAvailable, in.SwapBytes = ParseMeminfo(string(b))
	}
	in.Kernel = readTrim("/proc/sys/kernel/osrelease")
	if s := readTrim("/etc/os-release"); s != "" {
		in.OS = ParseOSRelease(s)
	} else if s := readTrim("/usr/lib/os-release"); s != "" {
		in.OS = ParseOSRelease(s)
	} else {
		in.OS = "Linux"
	}
	in.TCPCC = readTrim("/proc/sys/net/ipv4/tcp_congestion_control")
	in.Qdisc = readTrim("/proc/sys/net/core/default_qdisc")
	if f := strings.Fields(readTrim("/proc/uptime")); len(f) > 0 {
		in.UptimeSec, _ = strconv.ParseFloat(f[0], 64)
	}
	if f := strings.Fields(readTrim("/proc/loadavg")); len(f) >= 3 {
		in.LoadAvg = strings.Join(f[:3], " ")
	}
	in.Virt, in.VirtDetail = DetectVirt(gatherVirt(in))
}

func gatherVirt(in *Info) VirtInput {
	v := VirtInput{
		SysVendor:      readTrim("/sys/class/dmi/id/sys_vendor"),
		ProductName:    readTrim("/sys/class/dmi/id/product_name"),
		BoardVendor:    readTrim("/sys/class/dmi/id/board_vendor"),
		BiosVendor:     readTrim("/sys/class/dmi/id/bios_vendor"),
		HypervisorType: readTrim("/sys/hypervisor/type"),
		Container:      readTrim("/run/systemd/container"),
		HasVZ:          exists("/proc/vz"),
		HasBC:          exists("/proc/bc"),
		HasDockerEnv:   exists("/.dockerenv") || exists("/run/.containerenv"),
		HasXenCaps:     exists("/proc/xen/capabilities"),
	}
	for _, f := range in.CPUFlags {
		if f == "hypervisor" {
			v.HypervisorFlag = true
		}
	}
	if v.Container == "" {
		if b, err := os.ReadFile("/proc/1/environ"); err == nil {
			for _, kv := range strings.Split(string(b), "\x00") {
				if strings.HasPrefix(kv, "container=") {
					v.Container = strings.TrimPrefix(kv, "container=")
				}
			}
		}
	}
	if strings.Contains(strings.ToLower(in.Kernel), "microsoft") {
		v.WSL = true
	}
	v.CgroupHint = readTrim("/proc/1/cgroup")
	if len(v.CgroupHint) > 400 {
		v.CgroupHint = v.CgroupHint[:400]
	}
	return v
}

// CurrentMHz averages scaling_cur_freq across CPUs (falls back to /proc/cpuinfo "cpu MHz").
func CurrentMHz() float64 {
	var t float64
	n := 0
	for i := 0; i < 1024; i++ {
		p := fmt.Sprintf("/sys/devices/system/cpu/cpu%d/cpufreq/scaling_cur_freq", i)
		f := khzFile(p)
		if f == 0 {
			if i == 0 {
				break
			}
			continue
		}
		t += f
		n++
	}
	if n > 0 {
		return t / float64(n)
	}
	if b, err := os.ReadFile("/proc/cpuinfo"); err == nil {
		_, _, _, mhz, _ := ParseCPUInfo(string(b))
		return mhz
	}
	return 0
}
