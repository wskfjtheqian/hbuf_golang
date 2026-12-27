package hhttp

import (
	"context"

	"github.com/wskfjtheqian/hbuf_golang/pkg/hlog"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hutl"
)

var LogHTTP = hlog.INFO + 200

type Config struct {
	Addr *string `yaml:"Addr"`
	// HTTPS 运行期间每秒检查一次文件内容，证书和私钥匹配后一起生效。
	Crt *string `yaml:"Crt"` // PEM 证书链文件路径
	Key *string `yaml:"Key"` // PEM 私钥文件路径
}

func (c *Config) Validate(ctx context.Context) bool {
	if c == nil {
		return true
	}

	valid := true
	if c.Addr == nil || *c.Addr == "" {
		valid = false
		hlog.Error(ctx, "Addr is empty")
	}
	return valid
}

func (c *Config) Equal(other *Config) bool {
	if c == nil && other == nil {
		return true
	}
	if c == nil || other == nil {
		return false
	}
	return hutl.Equal(c.Addr, other.Addr) &&
		hutl.Equal(c.Crt, other.Crt) &&
		hutl.Equal(c.Key, other.Key)
}
