//go:build windows

package harness

import (
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const createNoWindow = 0x08000000

func configureCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | createNoWindow,
	}
	ext := strings.ToLower(filepath.Ext(cmd.Args[0]))
	if ext != ".cmd" && ext != ".bat" {
		return
	}
	script := cmd.Path
	cmd.Path = "cmd.exe"
	if p, err := exec.LookPath(cmd.Path); err == nil {
		cmd.Path = p
	}
	// /s strips the outer quotes surrounding the command. The inner quotes
	// keep paths with spaces intact when cmd.exe executes the batch file.
	var line strings.Builder
	line.WriteString(syscall.EscapeArg(cmd.Path))
	line.WriteString(` /d /v:off /s /c ""`)
	line.WriteString(script)
	line.WriteByte('"')
	for _, arg := range cmd.Args[1:] {
		line.WriteByte(' ')
		escaped := syscall.EscapeArg(arg)
		if !strings.HasPrefix(escaped, `"`) && strings.ContainsAny(arg, "&|<>()^") {
			// A leading space makes EscapeArg quote the argument and double
			// trailing backslashes. Remove the space inside the opening quote.
			escaped = `"` + syscall.EscapeArg(" " + arg)[2:]
		}
		line.WriteString(escaped)
	}
	line.WriteByte('"')
	cmd.SysProcAttr.CmdLine = line.String()
}

func attachProcessTree(cmd *exec.Cmd) (func() error, error) {
	if cmd.Process == nil {
		return func() error { return nil }, nil
	}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, err
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	); err != nil {
		_ = windows.CloseHandle(job)
		return nil, err
	}

	procHandle, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE|windows.SYNCHRONIZE, false, uint32(cmd.Process.Pid))
	if err != nil {
		_ = windows.CloseHandle(job)
		return nil, err
	}
	assignErr := windows.AssignProcessToJobObject(job, procHandle)
	_ = windows.CloseHandle(procHandle)
	if assignErr != nil {
		_ = windows.CloseHandle(job)
		return nil, assignErr
	}

	var once sync.Once
	var termErr error
	return func() error {
		once.Do(func() {
			termErr = windows.TerminateJobObject(job, 1)
			_ = windows.CloseHandle(job)
		})
		return termErr
	}, nil
}
