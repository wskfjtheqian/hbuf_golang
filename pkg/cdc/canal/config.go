package canal

import (
	"context"
	"crypto/tls"
	"slices"
	"strings"
	"time"

	"github.com/go-mysql-org/go-mysql/client"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hlog"
)

type Config struct {
	Host                    string   `yaml:"Host"`          //数据库主机地址
	User                    string   `yaml:"User"`          //数据库用户名
	Password                string   `yaml:"Password"`      //数据库密码
	IncludeSchemas          []string `yaml:"IncludeDBs"`    //支持的库
	ExcludeSchemas          []string `yaml:"ExcludeDBs"`    //排除的库
	IncludeTables           []string `yaml:"IncludeTables"` //支持的表
	ExcludeTables           []string `yaml:"ExcludeTables"` //排除的表
	ServerID                uint32   `yaml:"ServerID"`      //服务器ID
	Charset                 string   `yaml:"Charset"`       //字符集
	Flavor                  string   `yaml:"Flavor"`        //数据库类型
	LogDir                  string   `yaml:"LogDir"`        //日志目录
	ParseTime               bool     `yaml:"ParseTime"`     //是否开启时间解析
	TLSConfig               *tls.Config
	UseDecimal              bool
	Dialer                  client.Dialer
	HeartbeatPeriod         time.Duration
	ReadTimeout             time.Duration
	SemiSyncEnabled         bool
	MaxReconnectAttempts    int
	DisableRetrySync        bool
	TimestampStringLocation *time.Location
	Localhost               string
	EventCacheCount         int
	FillZeroLogPos          bool
}

func (c *Config) Validate(ctx context.Context) bool {
	if c == nil {
		hlog.Error(ctx, "canal config is nil")
		return false
	}
	if strings.TrimSpace(c.Host) == "" {
		hlog.Error(ctx, "canal config host is empty")
		return false
	}
	if strings.TrimSpace(c.User) == "" {
		hlog.Error(ctx, "canal config user is empty")
		return false
	}
	if c.ServerID == 0 {
		hlog.Error(ctx, "canal config serverID must be nonzero")
		return false
	}
	return true
}

func (c *Config) Equal(other *Config) bool {
	if c == other {
		return true
	}
	if c == nil || other == nil {
		return false
	}

	// 两份独立配置的拨号函数可能捕获不同的状态，按不相等处理。
	return c.Host == other.Host &&
		c.User == other.User &&
		c.Password == other.Password &&
		slices.Equal(c.IncludeSchemas, other.IncludeSchemas) &&
		slices.Equal(c.ExcludeSchemas, other.ExcludeSchemas) &&
		slices.Equal(c.IncludeTables, other.IncludeTables) &&
		slices.Equal(c.ExcludeTables, other.ExcludeTables) &&
		c.ServerID == other.ServerID &&
		c.Charset == other.Charset &&
		c.Flavor == other.Flavor &&
		c.LogDir == other.LogDir &&
		c.ParseTime == other.ParseTime &&
		c.TLSConfig == other.TLSConfig &&
		c.UseDecimal == other.UseDecimal &&
		c.Dialer == nil && other.Dialer == nil &&
		c.HeartbeatPeriod == other.HeartbeatPeriod &&
		c.ReadTimeout == other.ReadTimeout &&
		c.SemiSyncEnabled == other.SemiSyncEnabled &&
		c.MaxReconnectAttempts == other.MaxReconnectAttempts &&
		c.DisableRetrySync == other.DisableRetrySync &&
		c.TimestampStringLocation == other.TimestampStringLocation &&
		c.Localhost == other.Localhost &&
		c.EventCacheCount == other.EventCacheCount &&
		c.FillZeroLogPos == other.FillZeroLogPos
}
