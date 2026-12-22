//go:build windows

package sandboxadapter

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	windowsCreateNewProcessGroup = 0x00000200
	windowsQueryLimited          = 0x1000
	windowsSynchronize           = 0x00100000
	windowsStillActive           = 259
	windowsAbandoned             = 0x80
	windowsInvalidParameter      = syscall.Errno(87)
	windowsAccessDenied          = syscall.Errno(5)
	processQueryLimitedInfo      = 0x1000
	windowsMinSafeSandboxPID     = 1000
	windowsCreateSuspended       = 0x00000004
)

var (
	kernel32                  = syscall.NewLazyDLL("kernel32.dll")
	createToolhelp32Snapshot  = kernel32.NewProc("CreateToolhelp32Snapshot")
	process32First            = kernel32.NewProc("Process32FirstW")
	process32Next             = kernel32.NewProc("Process32NextW")
	terminateWindowsProcess   = kernel32.NewProc("TerminateProcess")
	closeWindowsHandle        = kernel32.NewProc("CloseHandle")
	getProcessTimes           = kernel32.NewProc("GetProcessTimes")
	waitForSingleObject       = kernel32.NewProc("WaitForSingleObject")
	processIDToSessionID      = kernel32.NewProc("ProcessIdToSessionId")
	queryFullProcessImageName = kernel32.NewProc("QueryFullProcessImageNameW")
	thread32First             = kernel32.NewProc("Thread32First")
	thread32Next              = kernel32.NewProc("Thread32Next")
	enumerateWindowsProcesses = func() ([]windowsProcessIdentity, error) {
		snapshot, _, _ := createToolhelp32Snapshot.Call(0x2, 0)
		if snapshot == 0 || snapshot == uintptr(syscall.InvalidHandle) {
			return nil, errors.New("CreateToolhelp32Snapshot failed")
		}
		defer closeWindowsHandle.Call(snapshot)
		entries := []windowsProcessIdentity{}
		entry := processEntry32{Size: uint32(unsafe.Sizeof(processEntry32{}))}
		ok, _, _ := process32First.Call(snapshot, uintptr(unsafe.Pointer(&entry)))
		for ok != 0 {
			if identity, err := captureWindowsIdentity(entry.ProcessID); err == nil {
				entries = append(entries, windowsProcessIdentity{
					pid: entry.ProcessID, parentPID: entry.ParentProcessID,
					creationTime: identity.creationTime, imageName: syscall.UTF16ToString(entry.ExeFile[:]),
				})
			}
			entry.Size = uint32(unsafe.Sizeof(processEntry32{}))
			ok, _, _ = process32Next.Call(snapshot, uintptr(unsafe.Pointer(&entry)))
		}
		return entries, nil
	}
	terminateProcess = func(handle uintptr, exitCode uint32) (ok bool, err error) {
		result, _, callErr := terminateWindowsProcess.Call(handle, uintptr(exitCode))
		if result == 0 {
			return false, callErr
		}
		return true, nil
	}
)

type processEntry32 struct {
	Size              uint32
	Usage             uint32
	ProcessID         uint32
	DefaultHeapID     uintptr
	ModuleID          uint32
	Threads           uint32
	ParentProcessID   uint32
	PriorityClassBase int32
	Flags             uint32
	ExeFile           [260]uint16
}

type threadEntry32 struct {
	Size           uint32
	Usage          uint32
	ThreadID       uint32
	OwnerProcessID uint32
	BasePri        int32
	DeltaPri       int32
	Flags          uint32
}

type windowsProcessIdentity struct {
	pid          uint32
	parentPID    uint32
	creationTime uint64
	imageName    string
	sid          *syscall.SID
}

type windowsProcessTracker struct {
	activeMu     sync.RWMutex
	mu           sync.Mutex
	root         windowsProcessIdentity
	targets      []windowsProcessIdentity
	job          windows.Handle
	attached     bool
	scanStop     chan struct{}
	scanDone     chan struct{}
	scanOnce     sync.Once
	attachMu     sync.Mutex
	cleanOnce    func()
	cleanDone    chan struct{}
	cleanStarted bool
	cleanErr     error
}

func newWindowsProcessTracker() (*windowsProcessTracker, error) {
	return &windowsProcessTracker{cleanOnce: func() {}}, nil
}

func (t *windowsProcessTracker) configure(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windowsCreateSuspended,
	}
}

func (t *windowsProcessTracker) release(cmd *exec.Cmd) error {
	_ = cmd
	t.stopScan()
	return nil
}

func (t *windowsProcessTracker) attach(cmd *exec.Cmd) error {
	t.attachMu.Lock()
	defer t.attachMu.Unlock()
	job, err := createKillOnCloseJob()
	if err != nil {
		return err
	}
	if err := assignSuspendedToJob(cmd, job); err != nil {
		_ = windows.TerminateJobObject(job, 1)
		_ = windows.CloseHandle(job)
		return err
	}
	root, err := captureWindowsIdentity(uint32(cmd.Process.Pid))
	if err != nil {
		_ = windows.TerminateJobObject(job, 1)
		_ = windows.CloseHandle(job)
		return err
	}
	t.mu.Lock()
	t.root = root
	t.targets = []windowsProcessIdentity{root}
	t.job = job
	t.attached = true
	t.cleanDone = make(chan struct{})
	t.cleanStarted = false
	t.cleanErr = nil
	t.cleanOnce = sync.OnceFunc(func() {
		t.mu.Lock()
		t.cleanStarted = true
		done := t.cleanDone
		t.mu.Unlock()
		if done == nil {
			return
		}
		defer close(done)
		t.finishJob()
	})
	t.scanStop = make(chan struct{})
	t.scanDone = make(chan struct{})
	stop := t.scanStop
	done := t.scanDone
	t.mu.Unlock()
	go func() {
		defer close(done)
		<-stop
	}()
	return nil
}

func assignSuspendedToJob(cmd *exec.Cmd, job windows.Handle) error {
	processHandle, err := windows.OpenProcess(
		windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid))
	if err != nil {
		return err
	}
	defer windows.CloseHandle(processHandle)
	if err := windows.AssignProcessToJobObject(job, processHandle); err != nil {
		return fmt.Errorf("assign suspended process to job: %w", err)
	}
	if err := resumeSuspendedProcess(uint32(cmd.Process.Pid)); err != nil {
		return fmt.Errorf("resume process in job: %w", err)
	}
	return nil
}

func createKillOnCloseJob() (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, err
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		_ = windows.CloseHandle(job)
		return 0, fmt.Errorf("configure kill-on-close job: %w", err)
	}
	return job, nil
}

func resumeSuspendedProcess(pid uint32) error {
	snapshot, _, _ := createToolhelp32Snapshot.Call(0x4, 0)
	if snapshot == 0 || snapshot == uintptr(syscall.InvalidHandle) {
		return errors.New("CreateToolhelp32Snapshot(threads) failed")
	}
	defer closeWindowsHandle.Call(snapshot)
	entry := threadEntry32{Size: uint32(unsafe.Sizeof(threadEntry32{}))}
	ok, _, _ := thread32First.Call(snapshot, uintptr(unsafe.Pointer(&entry)))
	resumed := 0
	for ok != 0 {
		if entry.OwnerProcessID == pid {
			thread, err := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, entry.ThreadID)
			if err != nil {
				return err
			}
			_, resumeErr := windows.ResumeThread(thread)
			_ = windows.CloseHandle(thread)
			if resumeErr != nil {
				return resumeErr
			}
			resumed++
		}
		entry.Size = uint32(unsafe.Sizeof(threadEntry32{}))
		ok, _, _ = thread32Next.Call(snapshot, uintptr(unsafe.Pointer(&entry)))
	}
	if resumed == 0 {
		return errors.New("suspended process primary thread not found")
	}
	return nil
}

func (t *windowsProcessTracker) rootIdentity() windowsProcessIdentity {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.root
}

func (t *windowsProcessTracker) stopScanLocked() chan struct{} {
	return t.scanStop
}

func (t *windowsProcessTracker) scanTargets(root windowsProcessIdentity,
	seen map[uint32]bool, stop <-chan struct{}) bool {
	select {
	case <-stop:
		return false
	default:
	}
	t.mu.Lock()
	if !t.attached {
		t.mu.Unlock()
		return false
	}
	t.mu.Unlock()
	t.activeMu.RLock()
	defer t.activeMu.RUnlock()
	entries, err := enumerateWindowsProcesses()
	if err != nil {
		return true
	}
	identities := trackedDescendants(root, entries, seen)
	t.mu.Lock()
	defer t.mu.Unlock()
	select {
	case <-stop:
		return false
	default:
	}
	if !t.attached {
		return false
	}
	t.targets = append(t.targets, identities...)
	return true
}

func trackedDescendants(root windowsProcessIdentity,
	entries []windowsProcessIdentity, seen map[uint32]bool) []windowsProcessIdentity {
	return trackedDescendantTree(root, entries, seen, allowedDescendantIdentity)
}

func trackedDescendantsWithoutSafety(root windowsProcessIdentity,
	entries []windowsProcessIdentity, seen map[uint32]bool) []windowsProcessIdentity {
	return trackedDescendantTree(root, entries, seen,
		func(identity windowsProcessIdentity) bool {
			// Synthetic parent-chain fixtures use low PIDs. Production roots
			// are validated against a live Windows process before attachment.
			return identity.creationTime != 0 || identity.pid < windowsMinSafeSandboxPID
		})
}

func trackedDescendantTree(root windowsProcessIdentity, entries []windowsProcessIdentity,
	seen map[uint32]bool, allowed func(windowsProcessIdentity) bool) []windowsProcessIdentity {
	byPID := make(map[uint32]windowsProcessIdentity, len(entries))
	children := make(map[uint32][]windowsProcessIdentity)
	for _, entry := range entries {
		if entry.pid == 0 || entry.pid == root.pid {
			continue
		}
		byPID[entry.pid] = entry
		children[entry.parentPID] = append(children[entry.parentPID], entry)
	}
	_ = byPID
	selfPID := uint32(os.Getpid())
	targets := make([]windowsProcessIdentity, 0)
	queue := []windowsProcessIdentity{root}
	for len(queue) > 0 {
		parent := queue[0]
		queue = queue[1:]
		for _, child := range children[parent.pid] {
			if seen[child.pid] || child.pid == selfPID || child.creationTime == 0 ||
				!allowed(child) {
				continue
			}
			seen[child.pid] = true
			targets = append(targets, child)
			queue = append(queue, child)
		}
	}
	return targets
}

func protectedWindowsProcessName(imageName string) bool {
	name := strings.ToLower(filepath.Base(strings.TrimSpace(imageName)))
	switch name {
	case "", "system", "secure system", "registry", "smss.exe", "csrss.exe", "wininit.exe",
		"winlogon.exe", "services.exe", "lsass.exe", "lsaiso.exe", "svchost.exe",
		"fontdrvhost.exe", "dwm.exe", "sihost.exe", "explorer.exe", "codex.exe",
		"chatgpt.exe", "pwsh.exe", "powershell.exe", "cmd.exe", "conhost.exe":
		return false
	}
	return true
}

func allowedDescendantIdentity(identity windowsProcessIdentity) bool {
	if identity.pid == uint32(os.Getpid()) ||
		!windowsProcessInSession(identity.pid, currentWindowsSessionID()) ||
		!windowsSameOwner(identity.sid) {
		return false
	}
	// Toolhelp can return an empty ExeFile while the process is still valid.
	// The full image name is queried only for an already-scoped process.
	return !protectedWindowsProcessName(windowsProcessImagePath(identity.pid))
}

func windowsProcessInSession(pid, sessionID uint32) bool {
	var actual uint32
	ok, _, _ := processIDToSessionID.Call(uintptr(pid), uintptr(unsafe.Pointer(&actual)))
	return ok != 0 && actual == sessionID
}

func currentWindowsSessionID() uint32 {
	var sessionID uint32
	ok, _, _ := processIDToSessionID.Call(uintptr(os.Getpid()), uintptr(unsafe.Pointer(&sessionID)))
	if ok == 0 {
		return ^uint32(0)
	}
	return sessionID
}

func windowsSameOwner(expected *syscall.SID) bool {
	if expected == nil {
		return false
	}
	token, err := syscall.OpenCurrentProcessToken()
	if err != nil {
		return false
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		return false
	}
	actualSID, err := user.User.Sid.String()
	if err != nil {
		return false
	}
	expectedSID, err := expected.String()
	return err == nil && strings.EqualFold(actualSID, expectedSID)
}

func windowsProcessImagePath(pid uint32) string {
	handle, err := syscall.OpenProcess(processQueryLimitedInfo, false, pid)
	if err != nil {
		return ""
	}
	defer closeWindowsHandle.Call(uintptr(handle))
	buffer := make([]uint16, syscall.MAX_LONG_PATH)
	size := uint32(len(buffer))
	result, _, _ := queryFullProcessImageName.Call(uintptr(handle), 0,
		uintptr(unsafe.Pointer(&buffer[0])), uintptr(unsafe.Pointer(&size)))
	if result == 0 {
		return ""
	}
	return syscall.UTF16ToString(buffer[:size])
}

func windowsWaitExited(status uintptr) bool {
	return status == 0 || status == windowsAbandoned
}

func windowsCreationTime(handle uintptr) (uint64, error) {
	var creation, exit, kernel, user syscall.Filetime
	ok, _, callErr := getProcessTimes.Call(
		handle,
		uintptr(unsafe.Pointer(&creation)),
		uintptr(unsafe.Pointer(&exit)),
		uintptr(unsafe.Pointer(&kernel)),
		uintptr(unsafe.Pointer(&user)),
	)
	if ok == 0 {
		return 0, callErr
	}
	return uint64(creation.HighDateTime)<<32 | uint64(creation.LowDateTime), nil
}

func captureWindowsIdentity(pid uint32) (windowsProcessIdentity, error) {
	handle, err := syscall.OpenProcess(
		windowsQueryLimited|syscall.PROCESS_TERMINATE, false, pid)
	if err != nil {
		return windowsProcessIdentity{}, err
	}
	defer closeWindowsHandle.Call(uintptr(handle))
	var token syscall.Token
	if err := syscall.OpenProcessToken(syscall.Handle(handle), syscall.TOKEN_QUERY, &token); err != nil {
		return windowsProcessIdentity{}, err
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		return windowsProcessIdentity{}, err
	}
	sid, err := user.User.Sid.Copy()
	if err != nil {
		return windowsProcessIdentity{}, err
	}
	created, err := windowsCreationTime(uintptr(handle))
	if err != nil {
		return windowsProcessIdentity{}, err
	}
	return windowsProcessIdentity{pid: pid, creationTime: created, sid: sid}, nil
}

func terminateWindowsIdentity(identity windowsProcessIdentity) error {
	return terminateWindowsIdentityWithin(identity, 200)
}

func isLiveWindowsTeardownError(err error) bool {
	return err != nil && !errors.Is(err, syscall.ERROR_ACCESS_DENIED) &&
		!errors.Is(err, windowsInvalidParameter)
}

func terminateWindowsIdentityWithin(identity windowsProcessIdentity, waitMillis uintptr) error {
	handle, err := syscall.OpenProcess(
		syscall.SYNCHRONIZE|windowsQueryLimited|syscall.PROCESS_TERMINATE,
		false, identity.pid)
	if err != nil {
		return err
	}
	defer closeWindowsHandle.Call(uintptr(handle))
	created, err := windowsCreationTime(uintptr(handle))
	if err != nil || created != identity.creationTime {
		return errors.New("Windows process identity changed")
	}
	status, _, _ := waitForSingleObject.Call(uintptr(handle), 0)
	switch status {
	case 0, windowsAbandoned:
		return nil
	case 258:
		// WAIT_TIMEOUT means the process remains active and must be terminated.
	case windowsStillActive:
	default:
		return errors.New("unexpected Windows process wait status")
	}
	ok, callErr := terminateProcess(uintptr(handle), 1)
	if !ok {
		if callErr == nil {
			callErr = errors.New("unknown Windows error")
		}
		return fmt.Errorf("TerminateProcess failed: %w", callErr)
	}
	if status, _, _ = waitForSingleObject.Call(uintptr(handle), waitMillis); !windowsWaitExited(status) {
		return errors.New("Windows process exit not confirmed")
	}
	return nil
}

func (t *windowsProcessTracker) snapshotDescendants(root windowsProcessIdentity) []windowsProcessIdentity {
	entries, err := enumerateWindowsProcesses()
	if err != nil {
		return nil
	}
	return trackedDescendants(root, entries, map[uint32]bool{root.pid: true})
}

type cleanupMonitor struct {
	identities []windowsProcessIdentity
	report     *processCleanupReport
	signal     chan struct{}
	stop       chan struct{}
	stopOnce   sync.Once
	lease      *monitorCleanupLease
}

type monitorCleanupLease struct {
	tracker *windowsProcessTracker
	once    sync.Once
}

func (l *monitorCleanupLease) identities() []windowsProcessIdentity {
	if l == nil || l.tracker == nil {
		return nil
	}
	l.tracker.mu.Lock()
	defer l.tracker.mu.Unlock()
	return append([]windowsProcessIdentity(nil), l.tracker.targets...)
}

func (l *monitorCleanupLease) stop() {
	if l == nil || l.tracker == nil {
		return
	}
	l.once.Do(l.tracker.stopScan)
}

func (t *windowsProcessTracker) monitor(cmd *exec.Cmd, root windowsProcessIdentity) cleanupMonitorResult {
	t.mu.Lock()
	targets := append([]windowsProcessIdentity(nil), t.targets...)
	t.mu.Unlock()
	if len(targets) == 0 {
		targets = []windowsProcessIdentity{root}
	}
	lease := &monitorCleanupLease{tracker: t}
	monitor := &cleanupMonitor{
		identities: targets,
		report: &processCleanupReport{
			status: cleanupRefused,
			reason: "cleanup not completed",
			done:   make(chan struct{}),
		},
		signal: make(chan struct{}),
		stop:   make(chan struct{}),
		lease:  lease,
	}
	go monitor.observe()
	return cleanupMonitorResult{
		report: monitor.report,
		signal: monitor.signal,
		stop:   monitor.stop,
		lease:  lease,
	}
}

func (t *windowsProcessTracker) stopScan() {
	t.scanOnce.Do(func() {
		t.mu.Lock()
		stop := t.scanStop
		done := t.scanDone
		t.mu.Unlock()
		if stop != nil {
			close(stop)
		}
		if done != nil {
			<-done
		}
	})
}

func (m *cleanupMonitor) observe() {
	defer close(m.signal)
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	observed := false
	for {
		select {
		case <-m.stop:
			m.complete(observed)
			return
		case <-ticker.C:
			live := []windowsProcessIdentity{}
			for _, identity := range m.identities {
				if processIdentityAlive(identity.pid, identity.creationTime) {
					live = append(live, identity)
				}
			}
			if len(live) == 0 && m.report.status == cleanupRefused &&
				observed {
				m.report.reason = "live process disappeared before teardown"
			} else if len(live) > 0 {
				observed = true
				m.report.reason = "observed live process"
				m.identities = live
			}
		}
	}
}

func (m *cleanupMonitor) complete(observed bool) {
	live := []windowsProcessIdentity{}
	for _, identity := range m.identities {
		if processIdentityAlive(identity.pid, identity.creationTime) {
			live = append(live, identity)
		}
	}
	if len(live) > 0 {
		m.report.status = cleanupRefused
		m.report.reason = "live process observed after timeout"
	} else if observed {
		m.report.status = cleanupVerified
		m.report.reason = ""
	} else {
		m.report.status = cleanupRefused
		m.report.reason = "no pre-teardown live observation"
	}
	close(m.report.done)
}

func (t *windowsProcessTracker) inspectCleanup() (processCleanupReport, []trackedProcessLiveState) {
	t.mu.Lock()
	root := t.root
	targets := append([]windowsProcessIdentity(nil), t.targets...)
	t.mu.Unlock()
	seen := map[uint32]bool{}
	live := []trackedProcessLiveState{}
	for _, target := range append([]windowsProcessIdentity{root}, targets...) {
		if seen[target.pid] {
			continue
		}
		seen[target.pid] = true
		alive := processIdentityAlive(target.pid, target.creationTime)
		live = append(live, trackedProcessLiveState{pid: target.pid, alive: alive})
	}
	if len(live) == 0 {
		return processCleanupReport{status: cleanupVerified}, live
	}
	for _, process := range live {
		if process.alive {
			return processCleanupReport{
				status: cleanupRefused, reason: "tracked process identity still alive",
			}, live
		}
	}
	return processCleanupReport{status: cleanupVerified}, live
}

func (t *windowsProcessTracker) cleanupTree() error {
	t.cleanOnce()
	return t.finishCleanup()
}

func (t *windowsProcessTracker) finishCleanup() error {
	t.attachMu.Lock()
	t.mu.Lock()
	done := t.cleanDone
	t.mu.Unlock()
	if done == nil {
		t.attachMu.Unlock()
		return nil
	}
	t.attachMu.Unlock()
	<-done
	return t.cleanErr
}

func (t *windowsProcessTracker) finishJob() {
	t.mu.Lock()
	t.attached = false
	job := t.job
	t.job = 0
	t.targets = nil
	t.mu.Unlock()
	t.stopScan()
	if job == 0 {
		return
	}
	if err := windows.TerminateJobObject(job, 1); err != nil &&
		!errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		t.cleanErr = fmt.Errorf("TerminateJobObject: %w", err)
	}
	if err := windows.CloseHandle(job); err != nil && t.cleanErr == nil {
		t.cleanErr = fmt.Errorf("CloseHandle(job): %w", err)
	}
}

func (t *windowsProcessTracker) close() {
	_ = t.cleanupTree()
}

func (t *windowsProcessTracker) terminateTreeOnly() error {
	return t.cleanupTree()
}

func (t *windowsProcessTracker) terminateIdentity(identity windowsProcessIdentity) error {
	return terminateWindowsIdentity(identity)
}

func processCreationTime(pid uint32) (uint64, error) {
	handle, err := syscall.OpenProcess(windowsQueryLimited, false, pid)
	if err != nil {
		return 0, err
	}
	defer closeWindowsHandle.Call(uintptr(handle))
	return windowsCreationTime(uintptr(handle))
}

func processIdentityAlive(pid uint32, creationTime uint64) bool {
	handle, err := syscall.OpenProcess(windowsQueryLimited, false, pid)
	if err != nil {
		return false
	}
	defer closeWindowsHandle.Call(uintptr(handle))
	created, err := windowsCreationTime(uintptr(handle))
	if err != nil || created != creationTime {
		return false
	}
	status, _, _ := waitForSingleObject.Call(uintptr(handle), 0)
	return status == 258 || status == windowsStillActive
}

func terminateProcessForTest(pid uint32, expectedCreationTime uint64) error {
	handle, err := syscall.OpenProcess(
		syscall.SYNCHRONIZE|windowsQueryLimited|syscall.PROCESS_TERMINATE, false, pid)
	if err != nil {
		return err
	}
	defer closeWindowsHandle.Call(uintptr(handle))
	created, err := windowsCreationTime(uintptr(handle))
	if err != nil {
		return err
	}
	if expectedCreationTime != 0 && created != expectedCreationTime {
		return errors.New("Windows process identity changed")
	}
	status, _, _ := waitForSingleObject.Call(uintptr(handle), 0)
	if windowsWaitExited(status) {
		return nil
	}
	if status == 258 {
		// WAIT_TIMEOUT is the normal indication that termination is still needed.
	} else if status != windowsStillActive {
		return errors.New("unexpected Windows process wait status")
	}
	ok, callErr := terminateProcess(uintptr(handle), 1)
	if !ok {
		return callErr
	}
	if status, _, _ = waitForSingleObject.Call(uintptr(handle), 200); !windowsWaitExited(status) {
		return errors.New("Windows process did not terminate")
	}
	return nil
}
