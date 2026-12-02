package doris

import (
	"context"
	"strings"

	"github.com/wskfjtheqian/hbuf_golang/pkg/hlog"
)

type Config struct {
	Host              string `yaml:"Host"`     // 数据库主机地址
	Username          string `yaml:"Username"` // 数据库用户名
	Password          string `yaml:"Password"` // 数据库密码
	Schema            string `yaml:"Schema"`   // 数据库名称
	LoadURL           string `yaml:"LoadURL"`
	SchemaPrefix      string `yaml:"SchemaPrefix"`      // SchemaPrefix 目标库名前缀。同步到 Doris 时，源 MySQL 库名会拼接该前缀作为目标库名，
	MaxBadConnRetries int    `yaml:"MaxBadConnRetries"` //重试次数
}

func (c *Config) Validate(ctx context.Context) bool {
	if c == nil {
		hlog.Error(ctx, "doris config is nil")
		return false
	}
	if strings.TrimSpace(c.Host) == "" {
		hlog.Error(ctx, "doris config host is empty")
		return false
	}
	if strings.TrimSpace(c.Username) == "" {
		hlog.Error(ctx, "doris config username is empty")
		return false
	}
	if strings.TrimSpace(c.LoadURL) == "" {
		hlog.Error(ctx, "doris config loadURL is empty")
		return false
	}
	return true
}

func (c *Config) Equal(other *Config) bool {
	if c == nil || other == nil {
		return c == other
	}
	return *c == *other
}
