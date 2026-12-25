// Copyright (c) Tailscale Inc & contributors
// SPDX-License-Identifier: BSD-3-Clause

//go:build windows

// portable-tray is a helper for the Windows portable distribution.
// It starts tailscaled in the background (no console window), hosts
// the local web login UI, shows a system tray icon for connection
// control, and cleans everything up on exit.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"github.com/toqueteos/webbrowser"
	"golang.org/x/sys/windows"
	"tailscale.com/client/local"
	tssystray "tailscale.com/client/systray"
	"tailscale.com/client/web"
	"tailscale.com/ipn"
	"tailscale.com/paths"
)

var (
	port      = flag.String("port", "9088", "local web UI port")
	userspace = flag.Bool("userspace", false, "run tailscaled with userspace networking")
)

var (
	cleanupOnce sync.Once
	// shuttingDown is set to true right before the normal cleanup path
	// begins, so the daemon monitor knows not to force-exit.
	shuttingDown atomic.Bool
	// webStack holds references needed for shutdown.
	webStackRef *webStack
	localClient *local.Client
	daemonCmd   *exec.Cmd
	daemonLog   *os.File
	trayLog     *os.File
)

type webStack struct {
	httpSrv *http.Server
	webSrv  *web.Server
}

func main() {
	flag.Parse()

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
	if err := checkPort(*port); err != nil {
		fatalBox("Port %s is not available: %v", *port, err)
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

	webStackRef, err = startWeb(localClient, *port)
	if err != nil {
		cleanup()
		fatalBox("Failed to start web UI: %v", err)
	}

	baseURL := "http://localhost:" + *port
	url := baseURL + "/manage"
	if err := webbrowser.Open(url); err != nil {
		log.Printf("failed to open browser: %v (manually visit %s)", err, url)
	}

	// Monitor daemon: if it dies unexpectedly, clean up and exit.
	// (When the user quits normally, shuttingDown is set first and
	// this goroutine does nothing.)
	go func() {
		if err := daemonCmd.Wait(); err != nil {
			log.Printf("tailscaled exited: %v", err)
		}
		if shuttingDown.Load() {
			return // normal exit in progress; main handles cleanup
		}
		log.Printf("daemon monitor: daemon died unexpectedly, shutting down")
		cleanup()
		os.Exit(1)
	}()

	log.Printf("starting tray menu (web UI at %s)", url)
	(&tssystray.Menu{MoreSettingsURL: url}).Run(localClient)

	log.Printf("tray menu exited, cleaning up")
	shuttingDown.Store(true)
	cleanup()
}

// cleanup performs idempotent shutdown: web server, disconnect, kill daemon.
func cleanup() {
	cleanupOnce.Do(func() {
		if webStackRef != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			webStackRef.httpSrv.Shutdown(ctx)
			webStackRef.webSrv.Shutdown()
		}
		if daemonCmd != nil && daemonCmd.Process != nil {
			if localClient != nil {
				// Disconnect first so routes and DNS are cleaned up gracefully.
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				_, err := localClient.EditPrefs(ctx, &ipn.MaskedPrefs{
					Prefs:          ipn.Prefs{WantRunning: false},
					WantRunningSet: true,
				})
				cancel()
				if err != nil {
					// Daemon not responding (crashed or unready); kill immediately.
					log.Printf("cleanup: daemon not responding (%v); killing without grace period", err)
				} else {
					// Give the daemon a moment to clean up routes and DNS.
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

// setupLog redirects the standard logger to state/portable-tray.log.
func setupLog(stateDir string) *os.File {
	os.MkdirAll(stateDir, 0755)
	f, err := os.OpenFile(filepath.Join(stateDir, "portable-tray.log"),
		os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		// Fall back to discarding logs; there is nowhere better to report.
		log.SetOutput(os.NewFile(0, os.DevNull))
		return nil
	}
	log.SetOutput(f)
	return f
}

// checkStateDir ensures the state directory exists and is writable.
func checkStateDir(dir string) error {
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("create: %w", err)
	}
	test := filepath.Join(dir, ".write-test")
	if err := os.WriteFile(test, []byte("t"), 0644); err != nil {
		return fmt.Errorf("write test: %w", err)
	}
	os.Remove(test)
	return nil
}

// checkPort verifies the local port is available for the web UI.
func checkPort(port string) error {
	ln, err := net.Listen("tcp", "localhost:"+port)
	if err != nil {
		return err
	}
	return ln.Close()
}

// startDaemon spawns tailscaled.exe with no console window, logging to a file.
func startDaemon(base, stateDir string, userspace bool) (*exec.Cmd, *os.File, error) {
	bin := filepath.Join(base, "tailscaled.exe")
	args := []string{"--statedir", stateDir}
	if userspace {
		args = append(args, "--tun=userspace-networking")
	}

	logPath := filepath.Join(stateDir, "tailscaled.log")
	lf, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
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

// waitDaemon polls the LocalAPI until it responds or the timeout expires.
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

// startWeb hosts the local manage UI and the legacy read-only web login page on localhost.
func startWeb(lc *local.Client, port string) (*webStack, error) {
	ws, err := web.NewServer(web.ServerOpts{
		Mode:        web.LoginServerMode,
		LocalClient: lc,
	})
	if err != nil {
		return nil, fmt.Errorf("web.NewServer: %w", err)
	}
	m, err := newManage(lc, port)
	if err != nil {
		ws.Shutdown()
		return nil, fmt.Errorf("manage UI: %w", err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/manage", m.handlePage)
	mux.HandleFunc("/manage/api/", m.handleAPI)
	mux.HandleFunc("/manage/", m.handleManageTrailing)
	mux.Handle("/", ws)
	httpSrv := &http.Server{
		Addr:              "localhost:" + port,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	ln, err := net.Listen("tcp", httpSrv.Addr)
	if err != nil {
		ws.Shutdown()
		return nil, fmt.Errorf("listen %s: %w", httpSrv.Addr, err)
	}
	go httpSrv.Serve(ln)
	return &webStack{httpSrv: httpSrv, webSrv: ws}, nil
}

// fatalBox shows a Windows message box with the formatted error, then exits.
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

// MessageBox displays a Windows message box dialog.
func MessageBox(title, text string) {
	t, _ := syscall.UTF16PtrFromString(text)
	c, _ := syscall.UTF16PtrFromString(title)
	messageBoxW.Call(0, uintptr(unsafe.Pointer(t)), uintptr(unsafe.Pointer(c)), 0)
}
