package cdc

import (
	"context"
	"sync"

	"github.com/wskfjtheqian/hbuf_golang/pkg/cdc/canal"
	"github.com/wskfjtheqian/hbuf_golang/pkg/cdc/ddl"
	"github.com/wskfjtheqian/hbuf_golang/pkg/cdc/doris"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hlog"
)

type Config struct {
	Canals []canal.Config `yaml:"Canals"`
	Doris  *doris.Config  `yaml:"Doris"`
}

func (c *Config) Validate(ctx context.Context) bool {
	if c == nil {
		hlog.Error(ctx, "config is nil")
		return false
	}
	if c.Doris == nil {
		hlog.Error(ctx, "config doris is nil")
		return false
	}
	if !c.Doris.Validate(ctx) {
		return false
	}
	for i := range c.Canals {
		if !c.Canals[i].Validate(ctx) {
			return false
		}
	}
	return true
}

func (c *Config) Equal(other *Config) bool {
	if c == nil && other == nil {
		return true
	}
	if c == nil || other == nil {
		return false
	}
	if len(c.Canals) != len(other.Canals) {
		return false
	}
	for i := range c.Canals {
		if !c.Canals[i].Equal(&other.Canals[i]) {
			return false
		}
	}
	return c.Doris.Equal(other.Doris)

}

type Engine struct {
	ctx  context.Context
	cfg  *Config
	lock sync.RWMutex

	canals map[ddl.InstanceId]*canal.Canal
	doris  *doris.Doris
}

func (e *Engine) SetConfig(ctx context.Context) error {

	return nil
}

func (e *Engine) Start(ctx context.Context) error {
	if e.ctx.Err() != nil {
		return e.ctx.Err()
	}
	err := e.doris.WaitLoadStreamComplete(ctx)
	if err != nil {
		return err
	}

	return nil
}
