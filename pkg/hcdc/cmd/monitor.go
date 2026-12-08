package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/wskfjtheqian/hbuf_golang/pkg/hcdc"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hcdc/canal"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hlog"
)

//go:embed monitor.html
var monitorPage []byte

type monitorData interface {
	GetInstances() []hcdc.InstanceInfo
	GetDorisMetrics() canal.Snapshot
	GetMetrics(canal.InstanceId) canal.Snapshot
	GetPosition(context.Context, canal.InstanceId) (hcdc.PositionInfo, error)
	GetSnapshots(context.Context, canal.InstanceId) (hcdc.SnapshotOverview, error)
}

type monitorInstance struct {
	InstanceId canal.InstanceId `json:"instanceId,string"`
	Host       string           `json:"host"`
}

type monitorResponse struct {
	UpdatedAt      time.Time             `json:"updatedAt"`
	InstanceId     canal.InstanceId      `json:"instanceId,string"`
	Instances      []monitorInstance     `json:"instances"`
	Doris          canal.Snapshot        `json:"doris"`
	Source         canal.Snapshot        `json:"source"`
	Position       hcdc.PositionInfo     `json:"position"`
	Snapshots      hcdc.SnapshotOverview `json:"snapshots"`
	PositionError  string                `json:"positionError,omitempty"`
	SnapshotsError string                `json:"snapshotsError,omitempty"`
}

func serveMonitor(ctx context.Context, listener net.Listener, engine *hcdc.Engine) func() {
	server := &http.Server{
		Handler:           monitorHandler(engine),
		ReadHeaderTimeout: 5 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       time.Minute,
	}
	hlog.Info(ctx, "Monitoring server listening on http://%s", listener.Addr())
	go func() {
		if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			hlog.Error(ctx, "Monitoring server stopped: %v", err)
		}
	}()
	return func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			_ = server.Close()
			hlog.Warn(ctx, "Monitoring server shutdown failed: %v", err)
		}
	}
}

func monitorHandler(data monitorData) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Length", strconv.Itoa(len(monitorPage)))
		if r.Method == http.MethodGet {
			_, _ = w.Write(monitorPage)
		}
	})
	mux.HandleFunc("GET /api/monitor", func(w http.ResponseWriter, r *http.Request) {
		instances := data.GetInstances()
		if len(instances) == 0 {
			writeMonitorJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "暂无源实例"})
			return
		}
		instanceID := instances[0].InstanceId
		if query := r.URL.Query().Get("instanceId"); query != "" {
			id, err := strconv.ParseInt(query, 10, 64)
			if err != nil {
				writeMonitorJSON(w, http.StatusBadRequest, map[string]string{"error": "源实例 ID 无效"})
				return
			}
			instanceID = canal.InstanceId(id)
			found := false
			for _, instance := range instances {
				if instance.InstanceId == instanceID {
					found = true
					break
				}
			}
			if !found {
				writeMonitorJSON(w, http.StatusNotFound, map[string]string{"error": "源实例不存在"})
				return
			}
		}

		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		response := monitorResponse{
			InstanceId: instanceID,
			Instances:  make([]monitorInstance, 0, len(instances)),
		}
		for _, instance := range instances {
			response.Instances = append(response.Instances, monitorInstance(instance))
		}
		position, err := data.GetPosition(ctx, instanceID)
		response.Position = position
		if err != nil {
			response.PositionError = "无法读取 Doris 持久化位点"
		}
		snapshots, err := data.GetSnapshots(ctx, instanceID)
		response.Snapshots = snapshots
		if err != nil {
			response.SnapshotsError = "无法读取建表快照"
		}
		response.Doris = data.GetDorisMetrics()
		response.Source = data.GetMetrics(instanceID)
		response.UpdatedAt = time.Now()
		writeMonitorJSON(w, http.StatusOK, response)
	})
	return mux
}

func writeMonitorJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}
