package happ

import (
	"context"
	"fmt"
	"net/http"
	"os/signal"
	"runtime"
	"runtime/debug"
	"sync"
	"syscall"
	"time"

	"github.com/wskfjtheqian/hbuf_golang/pkg/herror"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hetcd"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hgo"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hlog"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hmq"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hredis"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hrpc"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hservice"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hsql"
)

// Option 应用选项
type Option func(*App)

func WithServiceOption(options ...hservice.Option) Option {
	return func(s *App) {
		for _, option := range options {
			option(s.service)
		}
	}
}

func WithMqOption(options ...hmq.Option) Option {
	return func(s *App) {
		for _, option := range options {
			option(s.nats)
		}
	}
}

func WithMiddleware(middlewares ...hrpc.Middleware) Option {
	return func(s *App) {
		s.middleware = func(next hrpc.Handler) hrpc.Handler {
			for i := len(middlewares) - 1; i >= 0; i-- {
				next = middlewares[i](next)
			}
			return next
		}
	}
}

func WithCloseDuration(duration time.Duration) Option {
	return func(s *App) {
		s.closeDuration = duration
	}
}

// NewApp 新建一个App
func NewApp(options ...Option) *App {
	ret := &App{
		middleware: func(next hrpc.Handler) hrpc.Handler {
			return next
		},
		ctx:           hlog.NewContext(),
		closeDuration: 20 * time.Second,
		health:        NewHealth(),
	}
	ret.nats = hmq.NewNats()
	ret.etcd = hetcd.NewEtcd()
	ret.redis = hredis.NewRedis()
	ret.sqlDb = hsql.NewDB(hsql.WithCache(hredis.NewCache("db")))
	ret.service = hservice.NewService(ret.etcd, hservice.WithServerOption(hrpc.WithServerMiddleware(ret.Middlewares()...)))

	for _, option := range options {
		option(ret)
	}
	return ret
}

// App 应用
type App struct {
	nats          *hmq.Nats
	etcd          *hetcd.Etcd
	redis         *hredis.Redis
	sqlDb         *hsql.DB
	service       *hservice.Service
	middleware    func(next hrpc.Handler) hrpc.Handler
	ctx           context.Context
	closeDuration time.Duration
	onShutdown    []func(ctx context.Context) error
	health        *Health

	serviceMu sync.Mutex
	startRPC  func() error // Run 启动阶段暂存发布操作，防止配置更新与发布交错。
}

func (a *App) SetOnShutdown(onShutdown ...func(ctx context.Context) error) {
	a.onShutdown = onShutdown
}

// SetConfig 设置配置
func (a *App) SetConfig(ctx context.Context, conf *Config) error {
	a.serviceMu.Lock()
	defer a.serviceMu.Unlock()
	if a.health.IsShuttingDown() {
		return http.ErrServerClosed
	}
	err := a.nats.SetConfig(ctx, conf.Nats)
	if err != nil {
		return err
	}

	err = a.etcd.SetConfig(ctx, conf.Etcd)
	if err != nil {
		return err
	}

	err = a.redis.SetConfig(ctx, conf.Redis)
	if err != nil {
		return err
	}

	err = a.sqlDb.SetConfig(ctx, conf.Sql)
	if err != nil {
		return err
	}

	if a.startRPC == nil {
		return a.service.SetConfig(ctx, conf.Service)
	}
	start, err := a.service.PrepareConfig(ctx, conf.Service)
	if start != nil && err == nil {
		a.startRPC = start
	}
	return err
}

// publish 在初始化完成时发布一次暂存的 RPC 服务。
func (a *App) publish(ctx context.Context) error {
	a.serviceMu.Lock()
	defer a.serviceMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if a.health.IsShuttingDown() {
		return http.ErrServerClosed
	}
	if a.startRPC != nil {
		if err := a.startRPC(); err != nil {
			return err
		}
		a.startRPC = nil
	}
	return ctx.Err()
}

func (a *App) Init(ctx context.Context, fn func(ctx context.Context) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// 1. 标记为"启动中"状态
	a.health.SetLive(true)
	a.health.SetReady(false)
	a.health.SetStarted(false)
	hlog.Info(ctx, "application initializing...")

	// 2. 检查是否正在关闭
	if a.health.IsShuttingDown() {
		return fmt.Errorf("application is shutting down, cannot initialize")
	}

	// 3. 执行初始化函数
	if err := fn(ctx); err != nil {
		a.health.SetLive(false) // 初始化失败，标记为不健康
		return fmt.Errorf("init function failed: %w", err)
	}

	// 4. 所有应用入口初始化成功后才开始接收 RPC。
	if err := a.publish(ctx); err != nil {
		a.health.SetLive(false)
		return err
	}

	// 5. 标记为"已启动"和"就绪"
	a.health.SetStarted(true)
	a.health.SetReady(true)
	hlog.Info(ctx, "application initialized and ready")
	return nil
}

func (a *App) Service() *hservice.Service {
	return a.service
}

func (a *App) Middlewares() []hrpc.Middleware {
	return []hrpc.Middleware{
		a.nats.NewMiddleware(),
		a.etcd.NewMiddleware(),
		a.redis.NewMiddleware(),
		a.sqlDb.NewMiddleware(),
		a.service.NewMiddleware(),
	}
}

func (a *App) Go(ctx context.Context, fn func(ctx context.Context) error) {
	hgo.Go(ctx, func(ctx context.Context) error {
		var cancel context.CancelFunc
		ctx, cancel = context.WithCancel(ctx)
		defer cancel()

		_, err := a.middleware(func(ctx context.Context, req any) (any, error) {
			return nil, fn(ctx)
		})(ctx, nil)
		return err
	})
}

func (a *App) Exec(ctx context.Context, fn func(ctx context.Context) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	_, err := a.middleware(func(ctx context.Context, req any) (any, error) {
		return nil, fn(ctx)
	})(ctx, nil)
	if err != nil {
		return err
	}
	return nil
}

func (a *App) Run(fn func(ctx context.Context) error) {
	ctx, stop := signal.NotifyContext(a.ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	a.run(ctx, fn)
}

// run 从启动阶段开始响应退出信号，并限制总退出时间。
func (a *App) run(signalCtx context.Context, fn func(context.Context) error) {
	mainCtx, mainCancel := context.WithCancel(a.ctx)
	defer mainCancel()

	// 初始化也可能阻塞在配置加载或服务发现。启动期间允许信号取消，
	// 正常运行后则必须等流量摘除再取消业务上下文。
	a.serviceMu.Lock()
	a.startRPC = func() error { return nil }
	a.serviceMu.Unlock()
	started := make(chan struct{})
	var startErr error
	// 保持 Run 调用方原有的 panic 捕获行为。
	var phasePanic any
	finish := func(done chan struct{}) {
		if v := recover(); v != nil {
			hlog.Error(a.ctx, "application panic: %v\n%s", v, debug.Stack())
			phasePanic = v
		}
		close(done)
	}
	go func() {
		defer finish(started)
		if startErr = fn(hservice.WithStartupContext(mainCtx, signalCtx.Done())); startErr == nil {
			// 兼容未显式调用 Init 的应用。
			startErr = a.publish(mainCtx)
		}
	}()

	running := false
	select {
	case <-started:
		if phasePanic != nil {
			panic(phasePanic)
		}
		if startErr != nil {
			herror.PrintStack(a.ctx, startErr)
		} else {
			running = true
			<-signalCtx.Done()
		}
	case <-signalCtx.Done():
	}

	a.health.SetShuttingDown()
	defer a.health.Shutdown()
	ctx, cancel := context.WithTimeout(a.ctx, a.closeDuration)
	defer cancel()
	if !running {
		mainCancel()
		select {
		case <-started:
		case <-ctx.Done():
			hlog.Warn(a.ctx, "timeout waiting for initialization to stop")
			return
		}
	}

	// 关闭钩子和部分驱动可能不响应取消，整个退出过程共享一个截止时间。
	done := make(chan struct{})
	go func() {
		defer finish(done)
		a.shutdown(ctx, mainCancel, running)
	}()
	select {
	case <-done:
		if phasePanic != nil {
			panic(phasePanic)
		}
		hlog.Info(a.ctx, "shutdown completed")
	case <-ctx.Done():
		hlog.Warn(a.ctx, "shutdown timeout after %s, forcing exit", a.closeDuration.String())
		a.printRunningGoroutines()
	}
}

// shutdown 先摘除流量，再依次关闭入口、RPC 和依赖。
func (a *App) shutdown(ctx context.Context, mainCancel context.CancelFunc, running bool) {
	hlog.Info(ctx, "shutdown server ...")
	// 等待已经开始的配置更新完成，防止下线后又被发布。
	a.serviceMu.Lock()
	a.startRPC = nil
	a.serviceMu.Unlock()
	if a.service.GetServerAddr() != "" {
		if err := a.service.Deregister(ctx); err != nil {
			hlog.Error(ctx, "Deregister failed: %v", err)
		}
	}
	if running {
		hlog.Info(ctx, "waiting %s for traffic to drain...", a.closeDuration/2)
		select {
		case <-time.After(a.closeDuration / 2):
		case <-ctx.Done():
			return
		}
	}
	mainCancel()

	hlog.Info(ctx, "waiting app to shutdown")
	if len(a.onShutdown) > 0 && a.onShutdown[0] != nil {
		if err := a.onShutdown[0](ctx); err != nil {
			hlog.Error(ctx, "onShutdown 1 error: %v", err)
		}
	}

	if err := a.service.Shutdown(ctx); err != nil {
		hlog.Error(ctx, "service close error: %v", err)
	}

	hgo.Wait()

	// 再关闭第二批（如数据库）
	for i := 1; i < len(a.onShutdown); i++ {
		if a.onShutdown[i] != nil {
			if err := a.onShutdown[i](ctx); err != nil {
				hlog.Error(ctx, "onShutdown %d error: %v", i, err)
			}
		}
	}

	err := a.sqlDb.Shutdown(ctx)
	if err != nil {
		hlog.Error(ctx, "sqlDb close error: %v", err)
	}

	err = a.redis.Shutdown(ctx)
	if err != nil {
		hlog.Error(ctx, "redis close error: %v", err)
	}

	err = a.nats.Shutdown(ctx)
	if err != nil {
		hlog.Error(ctx, "nats close error: %v", err)
	}

	err = a.etcd.Shutdown(ctx)
	if err != nil {
		hlog.Error(ctx, "etcd close error: %v", err)
	}
}

// printRunningGoroutines 打印还在运行的 goroutine（调试用）
func (a *App) printRunningGoroutines() {
	buf := make([]byte, 1<<20)
	n := runtime.Stack(buf, true)
	hlog.Warn(a.ctx, "running goroutines:\n%s", buf[:n])
}

// Health 健康检查接口
func (a *App) Health(w http.ResponseWriter, r *http.Request) {
	a.health.ServeHTTP(w, r)
}
