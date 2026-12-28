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

	daemonCmd, daemonLog, err = startDaemon(base, stateDir, *userspace)
	if err != nil {
		fatalBox("Failed to start tailscaled: %v", err)
	}

	if err := waitDaemon(localClient, 20*time.Second); err != nil {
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
		if daemonCmd != nil && daemonCmd.Process != nil {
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
		if daemonLog != nil {
			daemonLog.Close()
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

func startDaemon(base, stateDir string, userspace bool) (*exec.Cmd, *os.File, error) {
	bin := filepath.Join(base, "tailscaled.exe")
	args := []string{"--statedir", stateDir}
	if userspace {
		args = append(args, "--tun=userspace-networking")
	}

	logPath := filepath.Join(stateDir, "tailscaled.log")
	lf, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, nil, fmt.Errorf("open daemon log: %w", err)
	}

	cmd := exec.Command(bin, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_NO_WINDOW,
	}
	cmd.Stdout = lf
	cmd.Stderr = lf

	if err := cmd.Start(); err != nil {
		lf.Close()
		return nil, nil, fmt.Errorf("start: %w", err)
	}
	return cmd, lf, nil
}

func waitDaemon(lc *local.Client, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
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
