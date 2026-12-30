// Copyright (c) Tailscale Inc & contributors
// SPDX-License-Identifier: BSD-3-Clause

//go:build windows

package main

import (
	"os"
	"os/exec"
	"testing"

	"golang.org/x/sys/windows"
)

func TestProcessExited(t *testing.T) {
	if processExited(os.Getpid()) {
		t.Error("processExited(self) = true, want false")
	}
	cmd := exec.Command("cmd", "/c", "exit")
	if err := cmd.Run(); err != nil {
		t.Fatalf("running probe child: %v", err)
	}
	if !processExited(cmd.Process.Pid) {
		t.Error("processExited(finished child) = false, want true")
	}
	if !processExited(0) {
		t.Error("processExited(0) = false, want true")
	}
}

func TestCreateKillOnCloseJob(t *testing.T) {
	job, err := createKillOnCloseJob()
	if err != nil {
		t.Fatalf("createKillOnCloseJob: %v", err)
	}
	if windows.CloseHandle(job) != nil {
		t.Errorf("closing job handle failed")
	}
}

func TestAssignToJob(t *testing.T) {
	cmd := exec.Command("cmd", "/c", "ping", "-n", "3", "127.0.0.1")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start probe child: %v", err)
	}
	defer func() {
		if err := cmd.Process.Kill(); err != nil {
			t.Logf("killing probe child (may already be gone): %v", err)
		}
	}()
	job, err := createKillOnCloseJob()
	if err != nil {
		t.Fatalf("createKillOnCloseJob: %v", err)
	}
	defer windows.CloseHandle(job)
	if err := assignToJob(job, cmd.Process.Pid); err != nil {
		t.Fatalf("assignToJob: %v", err)
	}
}
