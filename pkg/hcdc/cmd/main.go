// 命令 hcdc 是 CDC 全量 + 增量同步入口：从 MySQL/MariaDB 源库全量拉取匹配的库表
// 到 Doris（快照事务 + binlog 增量续传），并持续订阅增量 DDL/DML 直到收到退出信号。
// 默认配置面向 game_dev MariaDB 的 game / game_in / game_usa 三个库，同名映射到 Doris。
package main

import (
	"context"
	"flag"
	"fmt"
	"net"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	gomysql "github.com/go-mysql-org/go-mysql/mysql"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hcdc"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hcdc/canal"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hcdc/doris"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hlog"
	"gopkg.in/yaml.v3"
)

var (
	mysqlHost    = flag.String("mysql", envOr("CDC_MYSQL_HOST", "127.0.0.1:3316"), "MySQL/MariaDB 源地址 host:port")
	mysqlUser    = flag.String("mysql-user", envOr("CDC_MYSQL_USER", "root"), "源库用户名")
	mysqlPass    = flag.String("mysql-pass", envOr("CDC_MYSQL_PASS", "123456"), "源库密码")
	dorisHost    = flag.String("doris", envOr("CDC_DORIS_HOST", "127.0.0.1:9130"), "Doris FE 地址 host:port")
	dorisUser    = flag.String("doris-user", envOr("CDC_DORIS_USER", "root"), "Doris 用户名")
	dorisPass    = flag.String("doris-pass", envOr("CDC_DORIS_PASS", ""), "Doris 密码")
	dorisLoad    = flag.String("doris-load", envOr("CDC_DORIS_LOAD_URL", "http://127.0.0.1:8140/"), "Doris Stream Load 地址")
	logDir       = flag.String("log-dir", envOr("CDC_LOG_DIR", "./logs"), "本地日志缓冲目录（canal 写入 / Doris 消费共用）")
	schemas      = flag.String("schemas", envOr("CDC_SCHEMAS", "^game$,^game_in$,^game_usa$"), "源库名正则列表（逗号分隔）")
	instanceID   = flag.Int64("instance-id", 1, "源实例 ID（日志文件名与位点归属）")
	serverID     = flag.Uint("server-id", 61100, "binlog 订阅 server-id（同源实例内唯一）")
	flavor       = flag.String("flavor", gomysql.MariaDBFlavor, "源库 flavor：mariadb / mysql")
	duration     = flag.Duration("duration", 5*time.Second, "日志切隔时间间隔（最小值 2s）")
	scanInterval = flag.Duration("scan-interval", time.Second, "日志目录扫描间隔（最小值 1s）")
	reportEvery  = flag.Duration("report", 10*time.Second, "指标打印间隔")
	monitorAddr  = flag.String("monitor-addr", envOr("CDC_MONITOR_ADDR", "127.0.0.1:8080"), "监控 HTTP 监听地址，空字符串关闭")
	configPath   = flag.String("config", defaultConfigPath(), "YAML 配置文件路径（默认 ./config.yaml，存在则自动加载；显式指定或 CDC_CONFIG 环境变量指定时文件必须存在）")
)

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func main() {
	hlog.SetFlags(hlog.Llongfile)
	flag.Parse()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Ctrl+C / SIGTERM 优雅退出：canal 关闭时强制 flush 未落盘事务。
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sig
		hlog.Warn(ctx, "收到退出信号，停止同步")
		cancel()
	}()

	cfg := buildFlagConfig()
	// 加载 YAML 配置：-config '' 显式禁用；默认路径存在则自动加载；
	// -config / CDC_CONFIG 显式指定路径时文件必须存在；否则回退纯命令行参数。
	configSource := "命令行参数"
	explicit := configFlagSet() || os.Getenv("CDC_CONFIG") != ""
	if *configPath != "" {
		if _, err := os.Stat(*configPath); err == nil || explicit {
			fileCfg, err := loadConfigFile(*configPath)
			if err != nil {
				hlog.Error(ctx, "加载配置文件失败: %v", err)
				os.Exit(1)
			}
			cfg = fileCfg
			if err := applyFlagDefaults(cfg); err != nil {
				hlog.Error(ctx, "配置校验失败: %v", err)
				os.Exit(1)
			}
			configSource = "yaml:" + *configPath
			hlog.Info(ctx, "已加载 YAML 配置: %s", *configPath)
		}
	}
	if !cfg.Validate(ctx) {
		hlog.Error(ctx, "配置校验失败")
		os.Exit(1)
	}
	if len(cfg.Canals) == 0 {
		hlog.Error(ctx, "配置校验失败: 至少需要配置一个 canal 源实例")
		os.Exit(1)
	}

	id := cfg.Canals[0].InstanceId
	hlog.Info(ctx, "=== hcdc 同步启动 === config=%s canals=%d doris=%s", configSource, len(cfg.Canals), cfg.Doris.Host)

	var monitorListener net.Listener
	if *monitorAddr != "" {
		var err error
		monitorListener, err = net.Listen("tcp", *monitorAddr)
		if err != nil {
			hlog.Error(ctx, "监控服务监听失败: %v", err)
			os.Exit(1)
		}
	}

	e := hcdc.NewEngine(ctx)
	if err := e.SetConfig(ctx, cfg); err != nil {
		hlog.Error(ctx, "Engine 启动失败: %v", err)
		os.Exit(1)
	}
	if monitorListener != nil {
		stopMonitor := serveMonitor(ctx, monitorListener, e)
		defer stopMonitor()
	}

	ticker := time.NewTicker(*reportEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			hlog.Info(ctx, "同步结束（收到退出信号）")
			printReport(ctx, e.GetMetrics(id))
			time.Sleep(3 * time.Second) // 等 canal Run 退出，避免与消费循环竞争日志目录
			return
		case <-ticker.C:
			printReport(ctx, e.GetMetrics(id))
		}
	}

}

// defaultConfigPath 返回 -config 参数的默认值：优先 CDC_CONFIG 环境变量，
// 否则当前目录下的 config.yaml。
func defaultConfigPath() string {
	if v := os.Getenv("CDC_CONFIG"); v != "" {
		return v
	}
	return "config.yaml"
}

// configFlagSet 返回 -config 是否被显式指定（区别于默认值）。
func configFlagSet() bool {
	set := false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "config" {
			set = true
		}
	})
	return set
}

// buildFlagConfig 用命令行参数组装配置（未指定 -config 时的完整配置）。
func buildFlagConfig() *hcdc.Config {
	return &hcdc.Config{
		LogDir: *logDir,
		Canals: []canal.Config{
			{
				Host:           *mysqlHost,
				User:           *mysqlUser,
				Password:       *mysqlPass,
				ServerID:       uint32(*serverID),
				Flavor:         *flavor,
				IncludeSchemas: splitSchemas(*schemas),
				InstanceId:     canal.InstanceId(*instanceID),
				Duration:       *duration,
			},
		},
		Doris: &doris.Config{
			Host:         *dorisHost,
			Username:     *dorisUser,
			Password:     *dorisPass,
			LoadURL:      *dorisLoad,
			Params:       "interpolateParams=true",
			ScanInterval: *scanInterval,
		},
	}
}

// loadConfigFile 从 YAML 文件加载同步配置。
func loadConfigFile(path string) (*hcdc.Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config file %s: %w", path, err)
	}
	var cfg hcdc.Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parse config file %s: %w", path, err)
	}
	return &cfg, nil
}

// applyFlagDefaults 用命令行参数补齐 YAML 配置中的零值字段。
// 注意：Duration / ScanInterval 等 time.Duration 字段在 YAML 中只能写整数纳秒（yaml 库无法
// 解析 "5s" 字符串），通常省略改由 -duration / -scan-interval 参数控制。
func applyFlagDefaults(cfg *hcdc.Config) error {
	dir, err := cfg.ResolveLogDir(*logDir)
	if err != nil {
		return err
	}
	cfg.LogDir = dir
	if cfg.Doris == nil {
		cfg.Doris = &doris.Config{}
	}
	d := cfg.Doris
	if d.Host == "" {
		d.Host = *dorisHost
	}
	if d.Username == "" {
		d.Username = *dorisUser
	}
	if d.Password == "" {
		d.Password = *dorisPass
	}
	if d.LoadURL == "" {
		d.LoadURL = *dorisLoad
	}
	if d.ScanInterval == 0 {
		d.ScanInterval = *scanInterval
	}
	for i := range cfg.Canals {
		c := &cfg.Canals[i]
		if c.Host == "" {
			c.Host = *mysqlHost
		}
		if c.User == "" {
			c.User = *mysqlUser
		}
		if c.Password == "" {
			c.Password = *mysqlPass
		}
		if c.ServerID == 0 {
			c.ServerID = uint32(*serverID)
		}
		if c.Flavor == "" {
			c.Flavor = *flavor
		}
		if c.InstanceId == 0 {
			c.InstanceId = canal.InstanceId(*instanceID)
		}
		if c.Duration == 0 {
			c.Duration = *duration
		}
		if len(c.IncludeSchemas) == 0 {
			c.IncludeSchemas = splitSchemas(*schemas)
		}
	}
	return nil
}

func splitSchemas(s string) []string {
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func printReport(ctx context.Context, m canal.Snapshot) {
	hlog.Info(ctx, "采集: rows=%d bytes=%d errors=%d | 上传: files=%d rows=%d bytes=%d errors=%d avgMs=%d maxMs=%d",
		m.CaptureRows, m.CaptureBytes, m.CaptureErrors,
		m.UploadFiles, m.UploadRows, m.UploadBytes, m.UploadErrors, m.UploadAvgMs, m.UploadMaxMs)
	hlog.Info(ctx, "DDL: count=%d errors=%d create=%d alter=%d drop=%d | 扫描错误=%d | 积压: files=%d bytes=%d | 延迟=%ds",
		m.DDLCount, m.DDLErrors, m.CreateTable, m.AlterTable, m.DropTable, m.ScanErrors, m.PendingFiles, m.PendingBytes, m.ReplicationDelaySeconds)
}
