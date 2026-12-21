//go:build windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	kernel32                 = windows.NewLazySystemDLL("kernel32.dll")
	psapi                    = windows.NewLazySystemDLL("psapi.dll")
	procGlobalMemoryStatusEx = kernel32.NewProc("GlobalMemoryStatusEx")
	procGetProcessMemoryInfo = psapi.NewProc("GetProcessMemoryInfo")
	procGetLogicalProcInfoEx = kernel32.NewProc("GetLogicalProcessorInformationEx")
	jobHandle                windows.Handle
)

func init() {
	// A job object that kills the engine if Haven exits for any reason.
	h, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(h, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		windows.CloseHandle(h)
		return
	}
	jobHandle = h
}

func hideConsole(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
}

func attachToJob(cmd *exec.Cmd) {
	if jobHandle == 0 || cmd.Process == nil {
		return
	}
	h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid))
	if err != nil {
		return
	}
	defer windows.CloseHandle(h)
	_ = windows.AssignProcessToJobObject(jobHandle, h)
}

type processMemoryCounters struct {
	cb                         uint32
	PageFaultCount             uint32
	PeakWorkingSetSize         uintptr
	WorkingSetSize             uintptr
	QuotaPeakPagedPoolUsage    uintptr
	QuotaPagedPoolUsage        uintptr
	QuotaPeakNonPagedPoolUsage uintptr
	QuotaNonPagedPoolUsage     uintptr
	PagefileUsage              uintptr
	PeakPagefileUsage          uintptr
	PrivateUsage               uintptr
}

func processRSS(pid int) int64 {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.PROCESS_VM_READ, false, uint32(pid))
	if err != nil {
		return 0
	}
	defer windows.CloseHandle(h)
	var c processMemoryCounters
	c.cb = uint32(unsafe.Sizeof(c))
	r, _, _ := procGetProcessMemoryInfo.Call(uintptr(h), uintptr(unsafe.Pointer(&c)), uintptr(c.cb))
	if r == 0 {
		return 0
	}
	// Private bytes is what the model really holds (working set can be trimmed by Windows).
	if c.PrivateUsage > c.WorkingSetSize {
		return int64(c.PrivateUsage)
	}
	return int64(c.WorkingSetSize)
}

type memoryStatusEx struct {
	Length               uint32
	MemoryLoad           uint32
	TotalPhys            uint64
	AvailPhys            uint64
	TotalPageFile        uint64
	AvailPageFile        uint64
	TotalVirtual         uint64
	AvailVirtual         uint64
	AvailExtendedVirtual uint64
}

func memInfo() (total, avail uint64) {
	var m memoryStatusEx
	m.Length = uint32(unsafe.Sizeof(m))
	r, _, _ := procGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&m)))
	if r == 0 {
		return 0, 0
	}
	return m.TotalPhys, m.AvailPhys
}

func diskFree(path string) (uint64, bool) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, false
	}
	var free, total, totalFree uint64
	if err := windows.GetDiskFreeSpaceEx(p, &free, &total, &totalFree); err != nil {
		return 0, false
	}
	return free, true
}

// cpuCores returns physical cores and performance cores (Intel hybrid CPUs
// such as 12th-gen Core have fast P-cores and slower E-cores).
func cpuCores() (physical, performance int) {
	const relationProcessorCore = 0
	var size uint32
	procGetLogicalProcInfoEx.Call(relationProcessorCore, 0, uintptr(unsafe.Pointer(&size)))
	if size == 0 {
		return 0, 0
	}
	buf := make([]byte, size)
	r, _, _ := procGetLogicalProcInfoEx.Call(relationProcessorCore, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
	if r == 0 {
		return 0, 0
	}
	maxClass := byte(0)
	var classes []byte
	for off := uint32(0); off+8 <= size; {
		rel := *(*uint32)(unsafe.Pointer(&buf[off]))
		sz := *(*uint32)(unsafe.Pointer(&buf[off+4]))
		if sz == 0 {
			break
		}
		if rel == relationProcessorCore && off+10 <= size {
			// PROCESSOR_RELATIONSHIP: Flags (BYTE) at +8, EfficiencyClass (BYTE) at +9
			ec := buf[off+9]
			classes = append(classes, ec)
			if ec > maxClass {
				maxClass = ec
			}
		}
		off += sz
	}
	physical = len(classes)
	for _, c := range classes {
		if c == maxClass {
			performance++
		}
	}
	return physical, performance
}

func openURL(u string) error {
	return windows.ShellExecute(0, windows.StringToUTF16Ptr("open"), windows.StringToUTF16Ptr(u), nil, nil, windows.SW_SHOWNORMAL)
}

func openFolder(p string) error { return openURL(p) }

func sameDevice(a, b string) bool { return false }

var (
	comdlg32               = windows.NewLazySystemDLL("comdlg32.dll")
	procGetOpenFileNameW   = comdlg32.NewProc("GetOpenFileNameW")
	procCommDlgExtendedErr = comdlg32.NewProc("CommDlgExtendedError")
	ole32                  = windows.NewLazySystemDLL("ole32.dll")
	procCoInitializeEx     = ole32.NewProc("CoInitializeEx")
	procCoUninitialize     = ole32.NewProc("CoUninitialize")
	dialogOwner            uintptr // the Haven window, set by runWindow
)

// openFileNameW is OPENFILENAMEW (152 bytes on 64-bit Windows).
type openFileNameW struct {
	StructSize    uint32
	Owner         uintptr
	Instance      uintptr
	Filter        *uint16
	CustomFilter  *uint16
	MaxCustFilter uint32
	FilterIndex   uint32
	File          *uint16
	MaxFile       uint32
	FileTitle     *uint16
	MaxFileTitle  uint32
	InitialDir    *uint16
	Title         *uint16
	Flags         uint32
	FileOffset    uint16
	FileExtension uint16
	DefExt        *uint16
	CustData      uintptr
	Hook          uintptr
	TemplateName  *uint16
	Reserved      uintptr
	Reserved2     uint32
	FlagsEx       uint32
}

// pickModelFile shows the Windows "Open" dialog for a .gguf file.
// It returns "" if the person cancels.
func pickModelFile() (string, error) {
	type result struct {
		path string
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		// The dialog needs a single-threaded COM apartment on its own OS thread.
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		procCoInitializeEx.Call(0, 0x2|0x4) // COINIT_APARTMENTTHREADED | COINIT_DISABLE_OLE1DDE
		defer procCoUninitialize.Call()

		buf := make([]uint16, 32768)
		filter := utf16z("AI model files (*.gguf)\x00*.gguf\x00All files (*.*)\x00*.*\x00")
		title, _ := windows.UTF16PtrFromString("Import a model file")
		var initial *uint16
		if h, err := os.UserHomeDir(); err == nil {
			if st, err := os.Stat(filepath.Join(h, "Downloads")); err == nil && st.IsDir() {
				initial, _ = windows.UTF16PtrFromString(filepath.Join(h, "Downloads"))
			}
		}
		ofn := openFileNameW{
			Owner: dialogOwner, Filter: &filter[0], FilterIndex: 1, File: &buf[0], MaxFile: uint32(len(buf)),
			InitialDir: initial, Title: title,
			// OFN_EXPLORER | OFN_FILEMUSTEXIST | OFN_PATHMUSTEXIST | OFN_HIDEREADONLY | OFN_NOCHANGEDIR | OFN_DONTADDTORECENT
			Flags: 0x00080000 | 0x00001000 | 0x00000800 | 0x00000004 | 0x00000008 | 0x02000000,
		}
		ofn.StructSize = uint32(unsafe.Sizeof(ofn))
		r, _, _ := procGetOpenFileNameW.Call(uintptr(unsafe.Pointer(&ofn)))
		if r == 0 {
			if code, _, _ := procCommDlgExtendedErr.Call(); code != 0 {
				ch <- result{"", fmt.Errorf("the file dialog failed (code %#x)", code)}
				return
			}
			ch <- result{"", nil} // cancelled
			return
		}
		ch <- result{windows.UTF16ToString(buf), nil}
	}()
	res := <-ch
	return res.path, res.err
}

// utf16z encodes a string that already contains its own NUL separators.
func utf16z(s string) []uint16 {
	u := utf16.Encode([]rune(s))
	return append(u, 0)
}
