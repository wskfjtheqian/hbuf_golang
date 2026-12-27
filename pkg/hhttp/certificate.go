package hhttp

import (
	"context"
	"crypto/tls"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hlog"
)

// TLS 握手只读取已验证的密钥对，监听器的切换由 Http.mu 保护。
type certificateStore struct {
	current atomic.Pointer[tls.Certificate]
	watch   *certificateWatch
}

func (s *certificateStore) getCertificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	return s.current.Load(), nil
}

type certificateWatch struct {
	*fsnotify.Watcher
	crt, key string
	files    map[string]bool
}

// 先监听再读取，避免加载证书和启动监听之间遗漏更新。
func newCertificateWatch(crt, key string) (*certificateWatch, *tls.Certificate, error) {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, nil, err
	}
	w := &certificateWatch{Watcher: watcher, crt: crt, key: key}
	pair, err := w.load()
	if err != nil {
		w.Close()
		return nil, nil, err
	}
	return w, pair, nil
}

// 监听父目录，文件被 rename 替换后仍能收到后续事件。
// 逐级跟踪符号链接，兼容证书目录或链接目标整体切换。
func (w *certificateWatch) load() (*tls.Certificate, error) {
	files := make(map[string]bool)
	dirs := make(map[string]bool)
	add := func(path string) error {
		files[path] = true
		dir := filepath.Dir(path)
		if dirs[dir] {
			return nil
		}
		dirs[dir] = true
		return w.Add(dir)
	}
	for _, path := range []string{w.crt, w.key} {
		name, err := filepath.Abs(path)
		if err != nil {
			return nil, err
		}
		target, err := resolveCertificatePath(name, add, 0)
		if err != nil {
			return nil, err
		}
		if err := add(target); err != nil {
			return nil, err
		}
	}
	w.files = files
	for _, dir := range w.WatchList() {
		if !dirs[dir] {
			_ = w.Remove(dir)
		}
	}
	pair, err := tls.LoadX509KeyPair(w.crt, w.key)
	return &pair, err
}

func resolveCertificatePath(path string, add func(string) error, links int) (string, error) {
	if links > 40 {
		return "", fmt.Errorf("https: too many symbolic links in %s", path)
	}
	dir := filepath.Dir(path)
	if dir == path {
		return path, nil
	}
	parent, err := resolveCertificatePath(dir, add, links)
	if err != nil {
		return "", err
	}
	path = filepath.Join(parent, filepath.Base(path))
	target, err := os.Readlink(path)
	if err != nil {
		return path, nil
	}
	if err := add(path); err != nil {
		return "", err
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(parent, target)
	}
	return resolveCertificatePath(target, add, links+1)
}

func (a *Http) watchCertificate(ctx context.Context, w *certificateWatch) {
	// 合并一次续期产生的多次写入，空闲时不读取文件。
	var reload <-chan time.Time
	for {
		select {
		case event, ok := <-w.Events:
			if !ok {
				return
			}
			if !w.files[event.Name] {
				continue
			}
		case err, ok := <-w.Errors:
			if !ok {
				return
			}
			hlog.Warn(ctx, "HTTPS certificate watch error: %v", err)
		case <-reload:
			reload = nil
			pair, err := w.load()
			if err != nil {
				hlog.Warn(ctx, "HTTPS certificate reload failed, keeping current certificate: %v", err)
				continue
			}
			// 读文件期间可能已切换配置，旧监听器不能覆盖新证书。
			a.mu.Lock()
			if a.closed || a.cert == nil || a.cert.watch != w {
				a.mu.Unlock()
				return
			}
			a.cert.current.Store(pair)
			a.mu.Unlock()
			hlog.Info(ctx, "HTTPS certificate reloaded")
			continue
		}
		reload = time.After(100 * time.Millisecond)
	}
}
