package canal

import (
	"context"
	"crypto/tls"
	"net"
	"slices"
	"strings"
	"time"

	"github.com/wskfjtheqian/hbuf_golang/pkg/hlog"
)

// Dialer 自定义拨号函数（与 go-mysql client.Dialer 同签名，避免对 client 包的依赖）。
type Dialer func(ctx context.Context, network, address string) (net.Conn, error)

type Config struct {
	Host                    string         `yaml:"Host"`                 //数据库主机地址
	User                    string         `yaml:"User"`                 //数据库用户名
	Password                string         `yaml:"Password"`             //数据库密码
	IncludeSchemas          []string       `yaml:"IncludeDBs"`           //支持的库
	ExcludeSchemas          []string       `yaml:"ExcludeDBs"`           //排除的库
	IncludeTables           []string       `yaml:"IncludeTables"`        //支持的表
	ExcludeTables           []string       `yaml:"ExcludeTables"`        //排除的表
	ServerID                uint32         `yaml:"ServerID"`             //服务器ID
	Charset                 string         `yaml:"Charset"`              //字符集
	Flavor                  string         `yaml:"Flavor"`               //数据库类型
	LogDir                  string         `yaml:"LogDir"`               //日志目录
	InstanceId              InstanceId     `yaml:"InstanceId"`           //实例ID，日志文件名前缀
	ParseTime               bool           `yaml:"ParseTime"`            //是否开启时间解析
	TLSConfig               *tls.Config    `yaml:"-"`                    //TLS 安全连接配置（运行时字段，不参与 yaml 序列化）
	UseDecimal              bool           `yaml:"UseDecimal"`           //是否用 decimal.Decimal 解析 DECIMAL 列（false 则用 float64）
	Dialer                  Dialer         `yaml:"-"`                    //自定义拨号函数（运行时字段，不参与 yaml 序列化）
	HeartbeatPeriod         time.Duration  `yaml:"HeartbeatPeriod"`      //心跳间隔（无数据时维持连接与延迟检测）
	ReadTimeout             time.Duration  `yaml:"ReadTimeout"`          //读超时时间
	SemiSyncEnabled         bool           `yaml:"SemiSyncEnabled"`      //是否开启半同步复制
	MaxReconnectAttempts    int            `yaml:"MaxReconnectAttempts"` //连接断开后最大重连次数
	DisableRetrySync        bool           `yaml:"DisableRetrySync"`     //是否禁用断点重试同步（出错后从断点位点续传）
	TimestampStringLocation *time.Location `yaml:"-"`                    //时间戳转字符串的时区（运行时字段，不参与 yaml 序列化）
	Localhost               string         `yaml:"Localhost"`            //主机标识（注册到源库的 hostname）
	EventCacheCount         int            `yaml:"EventCacheCount"`      //binlog 事件缓存条数
	FillZeroLogPos          bool           `yaml:"FillZeroLogPos"`       //binlog 位点为零时是否填充零位点
	Duration                time.Duration  `yaml:"Duration"`             //切隔文件时间间隔(最小值2s)
	BatchSize               int            `yaml:"BatchSize"`            //大于maxLine行数则切隔文件（最大值50000）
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
	if c.InstanceId == 0 {
		hlog.Error(ctx, "canal config instanceId must be nonzero")
		return false
	}
	// Duration 零值由 LogEvent 兜底（默认 1s），仅显式小于 2s 时拒绝。
	if c.Duration != 0 && c.Duration < 2*time.Second {
		hlog.Error(ctx, "canal config duration must be at least 2s, got %v", c.Duration)
		return false
	}
	// BatchSize 零值由 dump 兜底（默认 10000），仅超过 100000 上限时拒绝。
	if c.BatchSize > 100000 {
		hlog.Error(ctx, "canal config batchSize must be at most 100000, got %d", c.BatchSize)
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

	// 两份独立配置的拨号函数可能捕获不同的状态，按不相等处理；
	// TLSConfig 按指针比较：不同 TLS 配置对象视为配置变更。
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
		c.InstanceId == other.InstanceId &&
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
		c.FillZeroLogPos == other.FillZeroLogPos &&
		c.Duration == other.Duration &&
		c.BatchSize == other.BatchSize
}
