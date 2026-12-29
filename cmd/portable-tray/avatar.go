// Copyright (c) Tailscale Inc & contributors
// SPDX-License-Identifier: BSD-3-Clause

//go:build windows

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
)

// avatarFailureTTL is how long a failed avatar URL is not retried.
const avatarFailureTTL = 5 * time.Minute

type avatarCache struct {
	dir    string
	client *http.Client

	mu       sync.Mutex
	mem      map[string]ui.ImageSource
	inflight map[string]*avatarFetch
	failed   map[string]time.Time
}

type avatarFetch struct {
	done chan struct{}
	src  ui.ImageSource
}

func newAvatarCache(dir string) *avatarCache {
	return &avatarCache{
		dir:      dir,
		client:   &http.Client{Timeout: 8 * time.Second},
		mem:      make(map[string]ui.ImageSource),
		inflight: make(map[string]*avatarFetch),
		failed:   make(map[string]time.Time),
	}
}

func (a *avatarCache) existing(rawURL string) ui.ImageSource {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.mem[rawURL]
}

func (a *avatarCache) cachePath(rawURL string) string {
	if a == nil || a.dir == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(rawURL))
	return filepath.Join(a.dir, hex.EncodeToString(sum[:]))
}

// load returns the avatar image for rawURL, downloading it at most once
// at a time: concurrent callers for the same URL wait for the first
// fetch instead of starting their own. Failures are remembered for
// avatarFailureTTL so a dead URL does not get re-requested on every
// UI refresh.
func (a *avatarCache) load(ctx context.Context, rawURL string) ui.ImageSource {
	if a == nil || !isHTTPURL(rawURL) {
		return nil
	}
	if src := a.existing(rawURL); src != nil {
		return src
	}

	a.mu.Lock()
	if time.Since(a.failed[rawURL]) < avatarFailureTTL {
		a.mu.Unlock()
		return nil
	}
	if f, ok := a.inflight[rawURL]; ok {
		a.mu.Unlock()
		select {
		case <-f.done:
		case <-ctx.Done():
			return nil
		}
		return f.src
	}
	f := &avatarFetch{done: make(chan struct{})}
	a.inflight[rawURL] = f
	a.mu.Unlock()

	src := a.fetch(ctx, rawURL)

	a.mu.Lock()
	delete(a.inflight, rawURL)
	if src != nil {
		a.mem[rawURL] = src
		delete(a.failed, rawURL)
	} else {
		a.failed[rawURL] = time.Now()
	}
	a.mu.Unlock()

	f.src = src
	close(f.done)
	return src
}

func (a *avatarCache) fetch(ctx context.Context, rawURL string) ui.ImageSource {
	var data []byte
	path := a.cachePath(rawURL)
	if path != "" {
		if b, err := os.ReadFile(path); err == nil && len(b) > 0 {
			data = b
		}
	}
	if data == nil {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		if err != nil {
			return nil
		}
		resp, err := a.client.Do(req)
		if err != nil {
			return nil
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil
		}
		b, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
		if err != nil || len(b) == 0 {
			return nil
		}
		data = b
	}

	src, err := ui.DecodeBitmapScaled(data, 128)
	if err != nil {
		return nil
	}

	if path != "" {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err == nil {
			tmp := path + ".tmp"
			if err := os.WriteFile(tmp, data, 0o600); err == nil {
				_ = os.Rename(tmp, path)
			}
		}
	}
	return src
}
