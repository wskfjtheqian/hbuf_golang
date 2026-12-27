package hcfg

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/wskfjtheqian/hbuf_golang/pkg/herror"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hlog"
)

type fileConfig struct {
	path     string
	value    atomic.Pointer[string]
	onChange OnChange
	hostname string
	watcher  *fsnotify.Watcher
	watchErr error
	keyVal   map[string]any
}

func (c *fileConfig) Yaml() string {
	if value := c.value.Load(); value != nil {
		return *value
	}
	return ""
}

func (c *fileConfig) CheckConfig() int {
	return 0
}

func (c *fileConfig) OnChange(onChange OnChange) {
	c.onChange = onChange
}

func NewFileConfig(ctx context.Context, hostname string, path string, val map[string]any) Watch {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		hlog.Error(ctx, "watch error: %s", err)
	}
	return &fileConfig{
		watcher:  watcher,
		watchErr: err,
		hostname: hostname,
		path:     path,
		keyVal:   val,
	}
}

func (c *fileConfig) Close(ctx context.Context) error {
	if c.watcher == nil {
		return nil
	}
	return c.watcher.Close()
}

func (c *fileConfig) Watch(ctx context.Context) error {
	if c.watchErr != nil {
		return c.watchErr
	}
	// 先监听父目录再读取，避免首次回调期间漏掉替换，也不依赖原文件的生命周期。
	if err := c.watcher.Add(filepath.Dir(c.path)); err != nil {
		c.Close(ctx)
		return err
	}
	if err := c.load(ctx); err != nil {
		c.Close(ctx)
		return err
	}
	go c.watchChanges(ctx)
	return nil
}

func (c *fileConfig) load(ctx context.Context) error {
	buffer, err := os.ReadFile(c.path)
	if err != nil {
		return herror.Wrap(err)
	}
	value := string(buffer)
	old := c.value.Load()
	if old != nil && *old == value {
		return nil
	}
	if c.onChange != nil {
		config, err := generateConfig(ctx, value, c.keyVal)
		if err != nil {
			return err
		}
		if err := c.onChange(ctx, config); err != nil {
			return err
		}
	}
	c.value.Store(&value)
	if old != nil {
		hlog.Info(ctx, "config file changed: %s", c.path)
	}
	return nil
}

func (c *fileConfig) watchChanges(ctx context.Context) {
	defer c.Close(ctx)
	hlog.Info(ctx, "start watch config file: %s", c.path)
	path := filepath.Clean(c.path)
	var reload <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case event, ok := <-c.watcher.Events:
			if !ok {
				return
			}
			// 重命名移入目录会在目标路径产生 Create，普通覆盖产生 Write。
			if filepath.Clean(event.Name) != path || !event.Has(fsnotify.Create|fsnotify.Write) {
				continue
			}
		case err, ok := <-c.watcher.Errors:
			if !ok {
				return
			}
			hlog.Error(ctx, "watch error: %s", err)
		case <-reload:
			reload = nil
			if ctx.Err() != nil {
				return
			}
			ctx1 := hlog.WithContext(ctx, "")
			if err := c.load(ctx1); err != nil {
				hlog.Error(ctx1, "reload config file %s failed: %v", c.path, err)
			}
			continue
		}
		// 合并临时文件替换或连续写入产生的一批事件。
		reload = time.After(100 * time.Millisecond)
	}
}
