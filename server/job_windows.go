package main

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// killChildrenOnExit puts this process into a job whose members Windows ends when the handle closes,
// so no media process survives the server, however it ends. The handle is deliberately never closed;
// the footer also reads LANshare's CPU time and memory from it.
func killChildrenOnExit() (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, err
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{
		BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{LimitFlags: windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE},
	}
	if _, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		return 0, err
	}
	return job, windows.AssignProcessToJobObject(job, windows.CurrentProcess())
}
