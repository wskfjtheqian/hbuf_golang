package canal

import (
	"crypto/tls"
	"time"

	"github.com/go-mysql-org/go-mysql/client"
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
	TLSConfig               *tls.Config
	Dialer                  client.Dialer
	HeartbeatPeriod         time.Duration
	ReadTimeout             time.Duration
	UseDecimal              bool
	ParseTime               bool
	SemiSyncEnabled         bool
	MaxReconnectAttempts    int
	DisableRetrySync        bool
	TimestampStringLocation *time.Location
	Localhost               string
	EventCacheCount         int
	FillZeroLogPos          bool
}
