//go:build windows

package execution

import (
	"errors"
	"fmt"
	"os/exec"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

func configureProcessTree(command *exec.Cmd) {
	// Do not allow go.exe to create a test child until the process is assigned
	// to its Job Object below.
	command.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_SUSPENDED}
}

// A Job Object terminates go.exe and all of its descendants as one unit.
type jobProcessTree struct {
	handle windows.Handle
}

func startProcessTree(command *exec.Cmd) (processTree, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, err
	}
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		return nil, closeJobAfterFailure(job, fmt.Errorf("configure Job Object: %w", err))
	}
	process, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(command.Process.Pid))
	if err != nil {
		return nil, closeJobAfterFailure(job, fmt.Errorf("open suspended go process: %w", err))
	}
	defer windows.CloseHandle(process)
	if err := windows.AssignProcessToJobObject(job, process); err != nil {
		return nil, closeJobAfterFailure(job, fmt.Errorf("assign go process to Job Object: %w", err))
	}
	if err := resumeInitialThread(command.Process.Pid); err != nil {
		return nil, terminateAndCloseJobAfterFailure(job, fmt.Errorf("resume suspended go process: %w", err))
	}
	return jobProcessTree{handle: job}, nil
}

func (tree jobProcessTree) terminate() error {
	return windows.TerminateJobObject(tree.handle, 1)
}

func (tree jobProcessTree) close() error {
	return windows.CloseHandle(tree.handle)
}

func closeJobAfterFailure(job windows.Handle, operationErr error) error {
	if closeErr := windows.CloseHandle(job); closeErr != nil {
		return errors.Join(operationErr, fmt.Errorf("close Job Object: %w", closeErr))
	}
	return operationErr
}

func terminateAndCloseJobAfterFailure(job windows.Handle, operationErr error) error {
	errorsToReport := []error{operationErr}
	if terminateErr := windows.TerminateJobObject(job, 1); terminateErr != nil {
		errorsToReport = append(errorsToReport, fmt.Errorf("terminate Job Object: %w", terminateErr))
	}
	if closeErr := windows.CloseHandle(job); closeErr != nil {
		errorsToReport = append(errorsToReport, fmt.Errorf("close Job Object: %w", closeErr))
	}
	return errors.Join(errorsToReport...)
}

func resumeInitialThread(processID int) error {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(snapshot)

	entry := windows.ThreadEntry32{Size: uint32(unsafe.Sizeof(windows.ThreadEntry32{}))}
	for err := windows.Thread32First(snapshot, &entry); err == nil; err = windows.Thread32Next(snapshot, &entry) {
		if entry.OwnerProcessID != uint32(processID) {
			continue
		}
		thread, openErr := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, entry.ThreadID)
		if openErr != nil {
			return openErr
		}
		defer windows.CloseHandle(thread)
		_, resumeErr := windows.ResumeThread(thread)
		return resumeErr
	}
	return err
}
