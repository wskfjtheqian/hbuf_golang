package hcfg

import (
	"context"
	"strings"
	"sync"

	"github.com/wskfjtheqian/hbuf_golang/pkg/herror"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hlog"
	clientv3 "go.etcd.io/etcd/client/v3"
)

type etcdConfig struct {
	endpoints []string
	key       string
	client    *clientv3.Client
	closeOnce sync.Once
	value     string
	onChange  OnChange
	keyVal    map[string]any
}

func (c *etcdConfig) OnChange(onChange OnChange) {
	c.onChange = onChange
}

func NewEtcdConfig(ctx context.Context, hostname string, endpoints string, val map[string]any) Watch {
	ret := &etcdConfig{
		key:       hostname + "__config",
		endpoints: strings.Split(endpoints, ","),
		keyVal:    val,
	}
	etc := clientv3.Config{
		Endpoints: ret.endpoints,
	}
	client, err := clientv3.New(etc)
	if err != nil {
		hlog.Error(ctx, "Etcd server connection failed, please check the configuration is correct:%s", err)
	}
	ret.client = client
	return ret
}

func (c *etcdConfig) Close(ctx context.Context) error {
	var err error
	c.closeOnce.Do(func() {
		err = c.client.Close()
	})
	return err
}

func (c *etcdConfig) Watch(ctx context.Context) error {
	var revision int64
	if 0 == len(c.value) {
		get, err := c.client.Get(ctx, c.key)
		if err != nil {
			return err
		}
		if 0 == len(get.Kvs) {
			return herror.NewError("get config file error")
		}
		revision = get.Header.GetRevision() + 1
		c.value = string(get.Kvs[0].Value)
		if nil != c.onChange {
			config, err := generateConfig(ctx, c.value, c.keyVal)
			if err != nil {
				herror.PrintStack(ctx, err)
				return err
			}
			err = c.onChange(ctx, config)
			if err != nil {
				return err
			}
		}
	}

	// 从首次读取的下一版本异步监听，避免建立订阅期间漏掉变更。
	go c.watchChanges(ctx, revision)
	return nil
}

// watchChanges 处理后续配置变更，监听结束时释放客户端。
func (c *etcdConfig) watchChanges(ctx context.Context, revision int64) {
	defer c.Close(ctx)
	rch := c.client.Watch(ctx, c.key, clientv3.WithRev(revision))
	for wResp := range rch {
		ctx1 := hlog.WithContext(ctx, "")
		for _, ev := range wResp.Events {
			if ctx.Err() != nil {
				return
			}
			var value string
			if clientv3.EventTypeDelete == ev.Type {
				value = ""
			} else {
				value = string(ev.Kv.Value)
			}
			if value != c.value && nil != c.onChange {
				hlog.Info(ctx1, "config file change: %s", value)
				config, err := generateConfig(ctx1, value, c.keyVal)
				if err != nil {
					herror.PrintStack(ctx1, err)
					return
				}
				hlog.Debug(ctx1, "config change:%s", config)
				err = c.onChange(ctx1, config)
				if err != nil {
					herror.PrintStack(ctx1, err)
				}
			}
			c.value = value
		}
	}
}
