//go:build !windows

package main

import (
	"bufio"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"syscall"
)

func hideConsole(cmd *exec.Cmd) {
	// Kill the engine if Haven dies (Linux only).
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
}

func attachToJob(cmd *exec.Cmd) {}

func processRSS(pid int) int64 {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/status")
	if err != nil {
		return 0
	}
	for _, l := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(l, "VmRSS:") {
			f := strings.Fields(l)
			if len(f) >= 2 {
				n, _ := strconv.ParseInt(f[1], 10, 64)
				return n * 1024
			}
		}
	}
	return 0
}

func memInfo() (total, avail uint64) {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return 0, 0
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fl := strings.Fields(sc.Text())
		if len(fl) < 2 {
			continue
		}
		n, _ := strconv.ParseUint(fl[1], 10, 64)
		switch fl[0] {
		case "MemTotal:":
			total = n * 1024
		case "MemAvailable:":
			avail = n * 1024
		}
	}
	return
}

func diskFree(path string) (uint64, bool) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, false
	}
	return st.Bavail * uint64(st.Bsize), true
}

func cpuCores() (physical, performance int) {
	b, err := os.ReadFile("/proc/cpuinfo")
	if err != nil {
		n := runtime.NumCPU()
		return n, n
	}
	seen := map[string]bool{}
	phys, core := "", ""
	for _, l := range strings.Split(string(b), "\n") {
		k, v, ok := strings.Cut(l, ":")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		switch k {
		case "physical id":
			phys = v
		case "core id":
			core = v
			seen[phys+"/"+core] = true
		}
	}
	physical = len(seen)
	if physical == 0 {
		physical = runtime.NumCPU()
	}
	return physical, physical
}

func openURL(u string) error {
	for _, c := range []string{"xdg-open", "open"} {
		if p, err := exec.LookPath(c); err == nil {
			return exec.Command(p, u).Start()
		}
	}
	return os.ErrNotExist
}

func openFolder(p string) error { return openURL(p) }

func sameDevice(a, b string) bool {
	var sa, sb syscall.Stat_t
	if syscall.Stat(a, &sa) != nil || syscall.Stat(b, &sb) != nil {
		return false
	}
	return sa.Dev == sb.Dev
}

// pickModelFile: there is no native file dialog outside Windows; the page uses its own picker.
func pickModelFile() (string, error) { return "", errNoDialog }
