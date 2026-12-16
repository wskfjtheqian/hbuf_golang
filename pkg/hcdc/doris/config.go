package doris

import (
	"context"
	"net/url"
	"strings"
	"time"

	"github.com/wskfjtheqian/hbuf_golang/pkg/hlog"
)

type Config struct {
	Host              string        `yaml:"Host"`              // 数据库主机地址
	Username          string        `yaml:"Username"`          // 数据库用户名
	Password          string        `yaml:"Password"`          // 数据库密码
	Schema            string        `yaml:"Schema"`            // 数据库名称
	LoadURL           string        `yaml:"LoadURL"`           //Stream Load 上传地址（如 http://127.0.0.1:8440/）
	LogDir            string        `yaml:"LogDir"`            // 日志文件目录，ScanFile 扫描的目录（与 canal 端写入同目录）。
	SchemaPrefix      string        `yaml:"SchemaPrefix"`      // 业务库和 cdc_record 记录库共用的目标库名前缀
	MaxBadConnRetries int           `yaml:"MaxBadConnRetries"` //ErrBadConn 重试次数（负数不合法）
	ScanInterval      time.Duration `yaml:"ScanInterval"`      //日志目录扫描间隔（零值回退默认 1s，最小值 1s）
	Params            string        `yaml:"Params"`            // 连接参数
	CloudCluster      string        `yaml:"CloudCluster"`      // 云集群名称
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
	if strings.TrimSpace(c.LogDir) == "" {
		hlog.Error(ctx, "doris config logDir is empty")
		return false
	}
	if c.MaxBadConnRetries < 0 {
		hlog.Error(ctx, "doris config maxBadConnRetries must be nonnegative, got %d", c.MaxBadConnRetries)
		return false
	}
	// ScanInterval 零值回退默认 1s（与 canal 端默认 flush 间隔对齐），仅显式小于 1s 时拒绝。
	if c.ScanInterval != 0 && c.ScanInterval < time.Second {
		hlog.Error(ctx, "doris config scanInterval must be at least 1s, got %v", c.ScanInterval)
		return false
	}
	// LoadURL 是 StreamLoad 的上传地址，必须可解析且为 http/https 协议。
	parse, err := url.Parse(strings.TrimSpace(c.LoadURL))
	if err != nil || parse.Host == "" || (parse.Scheme != "http" && parse.Scheme != "https") {
		hlog.Error(ctx, "doris config loadURL is invalid: %s", c.LoadURL)
		return false
	}
	if strings.TrimSpace(c.Params) != "" {
		if _, err := url.ParseQuery(c.Params); err != nil {
			hlog.Error(ctx, "doris config params is invalid: %s", c.Params)
			return false
		}
	}
	return true
}

func (c *Config) Equal(other *Config) bool {
	if c == nil || other == nil {
		return c == other
	}
	// 逐字段显式比较（与 canal.Config.Equal 风格一致）：结构体整体比较
	// 依赖全部字段可比较，未来新增 slice/map 字段会直接编译失败。
	return c.Host == other.Host &&
		c.Username == other.Username &&
		c.Password == other.Password &&
		c.Schema == other.Schema &&
		c.LoadURL == other.LoadURL &&
		c.LogDir == other.LogDir &&
		c.SchemaPrefix == other.SchemaPrefix &&
		c.MaxBadConnRetries == other.MaxBadConnRetries &&
		c.ScanInterval == other.ScanInterval &&
		c.Params == other.Params
}
