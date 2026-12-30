// Copyright (c) Tailscale Inc & contributors
// SPDX-License-Identifier: BSD-3-Clause

//go:build windows

// portable-tray is a helper for the Windows portable distribution.
// It starts tailscaled in the background (no console window), shows a
// native management window and system tray icon, and cleans everything
// up on exit.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"github.com/egoist/mygo"
	"golang.org/x/sys/windows"
	"tailscale.com/client/local"
	"tailscale.com/ipn"
	"tailscale.com/paths"
)

var (
	userspace    = flag.Bool("userspace", false, "run tailscaled with userspace networking")
	migrateState = flag.Bool("migrate-state", false, "internal use: migrate and normalize a Tailscale state file")
	fixState     = flag.Bool("fix-state", false, "internal use: normalize profile ownership in a state file")
	inspectState = flag.Bool("inspect-state", false, "internal use: inspect profiles in a state file")
)

var (
	cleanupOnce  sync.Once
	shuttingDown atomic.Bool
	localClient  *local.Client
	daemonCmd    *exec.Cmd
	daemonLog    *os.File
	trayLog      *os.File
	daemonJob    windows.Handle
)

func main() {
	flag.Parse()

	if *migrateState {
		os.Exit(runStateTool("migrate", flag.Args()))
	}
	if *fixState {
		os.Exit(runStateTool("fix", flag.Args()))
	}
	if *inspectState {
		os.Exit(runStateTool("inspect", flag.Args()))
	}

	mygo.App.SetName("Tailscale Portable")
	mygo.App.SetMenu(nil)
	if !mygo.App.RequestSingleInstanceLock() {
		return
	}

	exe, err := os.Executable()
	if err != nil {
		fatalBox("Cannot determine executable path: %v", err)
	}
	base := filepath.Dir(exe)
	stateDir := filepath.Join(base, "state")

	trayLog = setupLog(stateDir)
	if trayLog != nil {
		defer trayLog.Close()
	}

	if err := checkStateDir(stateDir); err != nil {
		fatalBox("State directory check failed: %v", err)
	}

	for _, d := range []struct {
		name mygo.PathName
		path string
	}{
		{mygo.PathUserData, filepath.Join(stateDir, "mygo")},
		{mygo.PathCache, filepath.Join(stateDir, "mygo-cache")},
		{mygo.PathLogs, filepath.Join(stateDir, "mygo-logs")},
	} {
		if err := os.MkdirAll(d.path, 0o755); err != nil {
			fatalBox("Failed to create %s: %v", d.path, err)
		}
		mygo.App.SetPath(d.name, d.path)
	}

	localClient = &local.Client{Socket: paths.DefaultTailscaledSocket()}

	// Refuse to start when another tailscaled already serves the local
	// API (an official service that was not stopped, or a leftover from
	// an older run): two daemons can share one named-pipe name, and in
	// that case every LocalAPI call (including cleanup's shutdown
	// request) may hit the other daemon.
	probeCtx, probeCancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	if _, probeErr := localClient.StatusWithoutPeers(probeCtx); probeErr == nil {
		probeCancel()
		fatalBox("A tailscaled instance is already running (%s). Stop it first, then try again.", paths.DefaultTailscaledSocket())
	}
	probeCancel()

	daemonCmd, daemonLog, daemonJob, err = startDaemon(base, stateDir, *userspace)
	if err != nil {
		fatalBox("Failed to start tailscaled: %v", err)
	}

	if err := waitDaemon(localClient, daemonCmd, 20*time.Second); err != nil {
		cleanup()
		fatalBox("tailscaled did not become ready: %v", err)
	}

	model := newUIModel(newBackendFromClient(localClient), newAvatarCache(filepath.Join(stateDir, "mygo-cache", "avatars")))
	ctx, cancel := context.WithCancel(context.Background())
	if err := runGUI(model, localClient, ctx, cancel); err != nil {
		shuttingDown.Store(true)
		cancel()
		cleanup()
		fatalBox("Portable tray failed: %v", err)
	}
	shuttingDown.Store(true)
	cancel()
	cleanup()
}

func cleanup() {
	cleanupOnce.Do(func() {
		live := daemonCmd != nil && daemonCmd.Process != nil && !processExited(daemonCmd.Process.Pid)
		if live {
			if localClient != nil {
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				_, err := localClient.EditPrefs(ctx, &ipn.MaskedPrefs{
					Prefs:          ipn.Prefs{WantRunning: false},
					WantRunningSet: true,
				})
				cancel()
				if err != nil {
					log.Printf("cleanup: daemon not responding (%v); killing without grace period", err)
				} else {
					time.Sleep(2 * time.Second)
				}
			}
			daemonCmd.Process.Kill()
		}
		if daemonJob != 0 {
			// Closing the job kills the daemon and any of its
			// sub-processes that survived the kill above.
			windows.CloseHandle(daemonJob)
			daemonJob = 0
		}
		if daemonLog != nil {
			daemonLog.Close()
			daemonLog = nil
		}
	})
}

func setupLog(stateDir string) *os.File {
	os.MkdirAll(stateDir, 0o755)
	f, err := os.OpenFile(filepath.Join(stateDir, "portable-tray.log"),
		os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		log.SetOutput(os.NewFile(0, os.DevNull))
		return nil
	}
	log.SetOutput(f)
	return f
}

func checkStateDir(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create: %w", err)
	}
	test := filepath.Join(dir, ".write-test")
	if err := os.WriteFile(test, []byte("t"), 0o644); err != nil {
		return fmt.Errorf("write test: %w", err)
	}
	os.Remove(test)
	return nil
}

func startDaemon(base, stateDir string, userspace bool) (*exec.Cmd, *os.File, windows.Handle, error) {
	bin := filepath.Join(base, "tailscaled.exe")
	args := []string{"--statedir", stateDir}
	if userspace {
		args = append(args, "--tun=userspace-networking")
	}

	logPath := filepath.Join(stateDir, "tailscaled.log")
	lf, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, nil, 0, fmt.Errorf("open daemon log: %w", err)
	}

	cmd := exec.Command(bin, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_NO_WINDOW,
	}
	cmd.Stdout = lf
	cmd.Stderr = lf

	// The job keeps Windows from leaving an orphaned tailscaled (or its
	// sub-processes) behind when the helper is killed without running
	// cleanup.
	job, jobErr := createKillOnCloseJob()
	if jobErr != nil {
		log.Printf("portable-tray: kill-on-close job unavailable (%v); running without it", jobErr)
		job = 0
	}

	if err := cmd.Start(); err != nil {
		if job != 0 {
			windows.CloseHandle(job)
		}
		lf.Close()
		return nil, nil, 0, fmt.Errorf("start: %w", err)
	}
	if job != 0 {
		if err := assignToJob(job, cmd.Process.Pid); err != nil {
			log.Printf("portable-tray: joining the kill-on-close job failed (%v); running without it", err)
			windows.CloseHandle(job)
			job = 0
		}
	}
	return cmd, lf, job, nil
}

// createKillOnCloseJob creates a job object whose member processes are
// terminated by Windows when the last handle to the job is closed.
func createKillOnCloseJob() (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, fmt.Errorf("CreateJobObject: %w", err)
	}
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		windows.CloseHandle(job)
		return 0, fmt.Errorf("SetInformationJobObject: %w", err)
	}
	return job, nil
}

// assignToJob adds the process pid to the job object.
func assignToJob(job windows.Handle, pid int) error {
	h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		return fmt.Errorf("OpenProcess(%d): %w", pid, err)
	}
	defer windows.CloseHandle(h)
	if err := windows.AssignProcessToJobObject(job, h); err != nil {
		return fmt.Errorf("AssignProcessToJobObject: %w", err)
	}
	return nil
}

// processExited reports whether the process with the given pid has
// terminated or is otherwise no longer accessible.
func processExited(pid int) bool {
	if pid <= 0 {
		return true
	}
	h, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return true
	}
	defer windows.CloseHandle(h)
	ev, err := windows.WaitForSingleObject(h, 0)
	if err != nil {
		return true
	}
	return ev == windows.WAIT_OBJECT_0
}

func waitDaemon(lc *local.Client, cmd *exec.Cmd, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cmd.Process != nil && processExited(cmd.Process.Pid) {
			return fmt.Errorf("tailscaled exited early; another tailscaled may be occupying the local API, or it failed to start - check state\\tailscaled.log")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 1*time.Second)
		_, err := lc.StatusWithoutPeers(ctx)
		cancel()
		if err == nil {
			return nil
		}
		time.Sleep(500 * time.Millisecond)
	}
	return fmt.Errorf("timeout after %v", timeout)
}

func fatalBox(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	log.Printf("fatal: %s", msg)
	MessageBox("Tailscale Portable", msg)
	os.Exit(1)
}

var (
	user32DLL   = syscall.NewLazyDLL("user32.dll")
	messageBoxW = user32DLL.NewProc("MessageBoxW")
)

func MessageBox(title, text string) {
	t, _ := syscall.UTF16PtrFromString(text)
	c, _ := syscall.UTF16PtrFromString(title)
	messageBoxW.Call(0, uintptr(unsafe.Pointer(t)), uintptr(unsafe.Pointer(c)), 0)
}
