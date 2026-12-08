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
	mysqlHost   = flag.String("mysql", envOr("CDC_MYSQL_HOST", "127.0.0.1:3316"), "MySQL/MariaDB source address (host:port)")
	mysqlUser   = flag.String("mysql-user", envOr("CDC_MYSQL_USER", "root"), "Source database username")
	mysqlPass   = flag.String("mysql-pass", envOr("CDC_MYSQL_PASS", "123456"), "Source database password")
	dorisHost   = flag.String("doris", envOr("CDC_DORIS_HOST", "127.0.0.1:9130"), "Doris FE address (host:port)")
	dorisUser   = flag.String("doris-user", envOr("CDC_DORIS_USER", "root"), "Doris username")
	dorisPass   = flag.String("doris-pass", envOr("CDC_DORIS_PASS", ""), "Doris password")
	dorisLoad   = flag.String("doris-load", envOr("CDC_DORIS_LOAD_URL", "http://127.0.0.1:8140/"), "Doris Stream Load URL")
	logDir      = flag.String("log-dir", envOr("CDC_LOG_DIR", "./logs"), "Local log directory shared by Canal and Doris")
	schemas     = flag.String("schemas", envOr("CDC_SCHEMAS", "^game$,^game_in$,^game_usa$"), "Comma-separated regular expressions for source schemas")
	instanceID  = flag.Int64("instance-id", 1, "Source instance ID used in log filenames and checkpoints")
	serverID    = flag.Uint("server-id", 61100, "Binlog server ID, unique among subscribers to the same source")
	flavor      = flag.String("flavor", gomysql.MariaDBFlavor, "Source database flavor (mariadb or mysql)")
	logInterval = flag.Duration("log-interval", hcdc.DefaultLogInterval, "Shared interval for Canal log rotation and Doris scans (minimum 1s)")
	reportEvery = flag.Duration("report", 10*time.Second, "Metrics reporting interval")
	monitorAddr = flag.String("monitor-addr", envOr("CDC_MONITOR_ADDR", "127.0.0.1:8080"), "Monitoring HTTP listen address (empty to disable)")
	configPath  = flag.String("config", defaultConfigPath(), "YAML configuration path (loads ./config.yaml if present; paths specified by -config or CDC_CONFIG must exist)")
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
		hlog.Warn(ctx, "Shutdown signal received. Stopping replication")
		cancel()
	}()

	cfg := buildFlagConfig()
	// 加载 YAML 配置：-config '' 显式禁用；默认路径存在则自动加载；
	// -config / CDC_CONFIG 显式指定路径时文件必须存在；否则回退纯命令行参数。
	configSource := "command-line arguments"
	explicit := configFlagSet() || os.Getenv("CDC_CONFIG") != ""
	if *configPath != "" {
		if _, err := os.Stat(*configPath); err == nil || explicit {
			fileCfg, err := loadConfigFile(*configPath)
			if err != nil {
				hlog.Error(ctx, "Failed to load configuration: %v", err)
				os.Exit(1)
			}
			cfg = fileCfg
			if err := applyFlagDefaults(cfg); err != nil {
				hlog.Error(ctx, "Configuration validation failed: %v", err)
				os.Exit(1)
			}
			configSource = "yaml:" + *configPath
			hlog.Info(ctx, "Loaded YAML configuration: %s", *configPath)
		}
	}
	if !cfg.Validate(ctx) {
		hlog.Error(ctx, "Configuration validation failed")
		os.Exit(1)
	}
	if len(cfg.Canals) == 0 {
		hlog.Error(ctx, "Configuration requires at least one Canal source")
		os.Exit(1)
	}

	id := cfg.Canals[0].InstanceId
	hlog.Info(ctx, "=== hcdc starting replication === config=%s canals=%d doris=%s", configSource, len(cfg.Canals), cfg.Doris.Host)

	var monitorListener net.Listener
	if *monitorAddr != "" {
		var err error
		monitorListener, err = net.Listen("tcp", *monitorAddr)
		if err != nil {
			hlog.Error(ctx, "Failed to bind the monitoring server: %v", err)
			os.Exit(1)
		}
	}

	e := hcdc.NewEngine(ctx)
	if err := e.SetConfig(ctx, cfg); err != nil {
		hlog.Error(ctx, "Failed to start the replication engine: %v", err)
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
			hlog.Info(ctx, "Stopping replication after shutdown signal")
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
		LogDir:      *logDir,
		LogInterval: *logInterval,
		Canals: []canal.Config{
			{
				Host:           *mysqlHost,
				User:           *mysqlUser,
				Password:       *mysqlPass,
				ServerID:       uint32(*serverID),
				Flavor:         *flavor,
				IncludeSchemas: splitSchemas(*schemas),
				InstanceId:     canal.InstanceId(*instanceID),
			},
		},
		Doris: &doris.Config{
			Host:     *dorisHost,
			Username: *dorisUser,
			Password: *dorisPass,
			LoadURL:  *dorisLoad,
			Params:   "interpolateParams=true",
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
func applyFlagDefaults(cfg *hcdc.Config) error {
	dir, err := cfg.ResolveLogDir(*logDir)
	if err != nil {
		return err
	}
	cfg.LogDir = dir
	interval, err := cfg.ResolveLogInterval(*logInterval)
	if err != nil {
		return err
	}
	cfg.LogInterval = interval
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
	hlog.Info(ctx, "Capture: rows=%d bytes=%d errors=%d | Upload: files=%d rows=%d bytes=%d errors=%d avgMs=%d maxMs=%d",
		m.CaptureRows, m.CaptureBytes, m.CaptureErrors,
		m.UploadFiles, m.UploadRows, m.UploadBytes, m.UploadErrors, m.UploadAvgMs, m.UploadMaxMs)
	hlog.Info(ctx, "DDL: count=%d errors=%d create=%d alter=%d drop=%d | Scan errors=%d | Backlog: files=%d bytes=%d | Replication lag=%ds",
		m.DDLCount, m.DDLErrors, m.CreateTable, m.AlterTable, m.DropTable, m.ScanErrors, m.PendingFiles, m.PendingBytes, m.ReplicationDelaySeconds)
}
