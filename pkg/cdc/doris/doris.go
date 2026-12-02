package doris

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	_ "github.com/go-sql-driver/mysql"
	"github.com/pingcap/tidb/pkg/parser"
	"github.com/wskfjtheqian/hbuf_golang/pkg/cdc/ddl"
	"github.com/wskfjtheqian/hbuf_golang/pkg/herror"
)

// DorisResponse Doris 响应。
type DorisResponse struct {
	TxnId                  int    `json:"TxnId"`
	Label                  string `json:"Label"`
	Comment                string `json:"Comment"`
	TwoPhaseCommit         string `json:"TwoPhaseCommit"`
	Status                 string `json:"Status"`
	Message                string `json:"Message"`
	NumberTotalRows        int    `json:"NumberTotalRows"`
	NumberLoadedRows       int    `json:"NumberLoadedRows"`
	NumberFilteredRows     int    `json:"NumberFilteredRows"`
	NumberUnselectedRows   int    `json:"NumberUnselectedRows"`
	LoadBytes              int    `json:"LoadBytes"`
	LoadTimeMs             int    `json:"LoadTimeMs"`
	BeginTxnTimeMs         int    `json:"BeginTxnTimeMs"`
	StreamLoadPutTimeMs    int    `json:"StreamLoadPutTimeMs"`
	ReadDataTimeMs         int    `json:"ReadDataTimeMs"`
	WriteDataTimeMs        int    `json:"WriteDataTimeMs"`
	ReceiveDataTimeMs      int    `json:"ReceiveDataTimeMs"`
	CommitAndPublishTimeMs int    `json:"CommitAndPublishTimeMs"`
}

func NewDoris(ctx context.Context) *Doris {
	return &Doris{
		ctx:    ctx,
		parser: parser.New(),
		client: &http.Client{Timeout: 60 * time.Second},
	}
}

type Doris struct {
	ctx      context.Context
	parser   *parser.Parser
	cfg      atomic.Pointer[Config]
	connLock sync.Mutex
	db       atomic.Pointer[sql.DB]
	client   *http.Client
}

func (d *Doris) SetConfig(ctx context.Context, cfg *Config) error {
	d.cfg.Store(cfg)

	db, err := sql.Open("mysql", fmt.Sprintf("%s:%s@tcp(%s)/%s", cfg.Username, cfg.Password, cfg.Host, cfg.Schema))
	if err != nil {
		return herror.Wrap(err)
	}
	d.db.Store(db)
	return nil
}

// retry 否则跳过调用。fun 返回 driver.ErrBadConn 或包装该错误时等待 1 秒。
func (d *Doris) retry[T any](ctx context.Context, fun func(ctx context.Context) (T, error)) (ret T, err error) {
	cfg := d.cfg.Load()
	if cfg == nil {
		var t T
		return t, herror.NewError("not find database config")
	}
	for i := 0; i < min(cfg.MaxBadConnRetries, 1); i++ {
		ret, err = fun(ctx)
		if err == nil {
			return
		} else if errors.Is(err, driver.ErrBadConn) {
			time.Sleep(time.Second * time.Duration(i+1))
			continue
		}
	}
	return
}

// GetReplicationNum 动态探测并计算最安全的副本数
func (d *Doris) GetReplicationNum(ctx context.Context) (int, error) {
	return d.retry(ctx, func(ctx context.Context) (int, error) {
		db := d.db.Load()
		if db == nil {
			return 0, herror.NewError("not find database config")
		}
		query, err := db.QueryContext(ctx, "SELECT COUNT(*) AS available_be_count FROM BACKENDS() WHERE `Alive` = true;")
		if err != nil {
			return 0, herror.Wrap(err)
		}
		defer query.Close()

		var count int
		if query.Next() {
			if err := query.Scan(&count); err != nil {
				return 0, herror.Wrap(err)
			}
		}
		if err := query.Err(); err != nil {
			return 0, herror.Wrap(err)
		}

		if count > 3 {
			return 3, nil
		}
		if count <= 0 {
			return 1, nil
		}
		return count, nil
	})
}

func (d *Doris) StreamLoad(ctx context.Context, schema ddl.SchemaName, table ddl.TableName, columns []string, reader io.Reader) error {
	cfg := d.cfg.Load()
	if cfg == nil {
		return herror.NewError(`not find database config`)
	}
	parse, err := url.Parse(cfg.LoadURL)
	if err != nil {
		return err
	}
	parse.Path = fmt.Sprintf("/api/%s/%s/_stream_load", schema, table)
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, parse.String(), reader)
	if err != nil {
		return herror.Wrap(err)
	}
	req.SetBasicAuth(cfg.Username, cfg.Password)
	req.Header.Set("Expect", "100-continue")
	req.Header.Set("column_separator", ",")

	// ✨ 核心映射：动态把从文件首行解析出来的 columns 传给 Doris
	req.Header.Set("columns", strings.Join(columns, ","))
	req.Header.Set("merge_type", "MERGE")
	req.Header.Set("delete", "__op=2")
	//关闭严格类型转换检查。某些无法转换的值可以变为 NULL，但 NOT NULL 等约束仍然生效。
	req.Header.Set("strict_mode", "false")

	resp, err := d.client.Do(req)
	if err != nil {
		return herror.Wrap(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return herror.NewError("doris stream load failed: " + resp.Status)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return herror.Wrap(err)
	}

	var dorisResp DorisResponse
	if err = json.Unmarshal(body, &dorisResp); err != nil {
		return herror.Wrap(err)
	}
	if dorisResp.Status != "Success" {
		return herror.NewError("doris stream load failed: " + string(body))
	}
	return nil
}
