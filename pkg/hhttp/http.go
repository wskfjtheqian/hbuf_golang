package hhttp

import (
	"bufio"
	"context"
	"errors"
	"net"
	"net/http"
	"reflect"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wskfjtheqian/hbuf_golang/pkg/herror"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hip"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hlog"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hutl"
)

type Option func(*Http)

func WithNewContext(newContext func() context.Context) Option {
	return func(s *Http) {
		s.newContext = newContext
	}
}

func WithListenConfig(lc net.ListenConfig) Option {
	return func(s *Http) {
		s.lc = lc
	}
}

type Http struct {
	mux         http.ServeMux
	mu          sync.Mutex // 串行切换服务与监听器，读取生效配置无需加锁
	http        *http.Server
	listener    net.Listener
	config      atomic.Pointer[Config]
	lc          net.ListenConfig
	isInit      bool
	closed      bool
	log         *hlog.Logger
	builderPool sync.Pool
	newContext  func() context.Context
}

func NewHttp(options ...Option) *Http {
	hlog.SetLevelName(LogHTTP, "HTTP")

	ret := &Http{
		log: hlog.NewLogger("", hlog.LstdFlags),
		builderPool: sync.Pool{
			New: func() any {
				return &strings.Builder{}
			},
		},
		lc: net.ListenConfig{
			Control: controlSocket,
		},
	}
	for _, option := range options {
		option(ret)
	}

	return ret
}

func (a *Http) IsOpen() bool {
	return a.config.Load() != nil
}

func (a *Http) Init(ctx context.Context) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.isInit || a.closed {
		return
	}
	a.isInit = true
	if a.http != nil {
		go a.serve(ctx, a.http, a.listener, a.config.Load())
	}
}

func (a *Http) HandleFunc(pattern string, handler func(http.ResponseWriter, *http.Request)) {
	a.mux.HandleFunc(pattern, handler)
}

func (a *Http) Handle(pattern string, handler http.Handler) {
	a.mux.Handle(pattern, handler)
}

// SetConfig 设置配置
func (a *Http) SetConfig(ctx context.Context, conf *Config) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return http.ErrServerClosed
	}
	if a.config.Load().Equal(conf) {
		return nil
	}

	var listener net.Listener
	if conf != nil {
		var err error
		listener, err = a.lc.Listen(ctx, "tcp", *conf.Addr)
		if err != nil {
			hlog.Error(ctx, "Listen server failed with '%s'\n", err)
			return err
		}
	}

	if a.http != nil {
		_ = a.http.Close()
		_ = a.listener.Close()
		a.http = nil
		hlog.Info(ctx, "close old http connection")
	}
	a.listener = listener
	if conf != nil {
		a.http = &http.Server{Handler: a}
	}
	a.config.Store(conf)
	if a.isInit && a.http != nil {
		go a.serve(ctx, a.http, listener, conf)
	}
	return nil
}

// serve 使用启动时保存的实例，避免切换配置时关闭新的监听器。
func (a *Http) serve(ctx context.Context, h *http.Server, listener net.Listener, conf *Config) {
	defer listener.Close()
	var err error
	if conf.Crt != nil && conf.Key != nil {
		hlog.Info(ctx, "Open https server, addr: %s", *conf.Addr)
		err = h.ServeTLS(listener, *conf.Crt, *conf.Key)
	} else {
		hlog.Info(ctx, "Open http server, addr: %s", *conf.Addr)
		err = h.Serve(listener)
	}
	if errors.Is(err, http.ErrServerClosed) {
		hlog.Info(ctx, "Server closed %s", *conf.Addr)
	} else {
		hlog.Error(ctx, "Listen server failed with '%s'\n", err)
	}
}

type ResponseWriter struct {
	writer http.ResponseWriter
	status int
}

func (r *ResponseWriter) Header() http.Header {
	return r.writer.Header()
}

func (r *ResponseWriter) Write(bytes []byte) (int, error) {
	return r.writer.Write(bytes)
}

func (r *ResponseWriter) WriteHeader(statusCode int) {
	r.status = statusCode
	r.writer.WriteHeader(statusCode)
}

func (r *ResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	h, ok := r.writer.(http.Hijacker)
	if !ok {
		return nil, nil, herror.NewError("the writer doesn't support the Hijacker interface")
	}
	return h.Hijack()
}

func (r *ResponseWriter) Flush() {
	if f, ok := r.writer.(http.Flusher); ok {
		f.Flush()
	}
}

// WithContext 给上下文添加 HTTP 连接
func WithContext(ctx context.Context, writer http.ResponseWriter, request *http.Request) context.Context {
	return &Context{
		Context: ctx,
		writer:  writer,
		request: request,
	}
}

// Context 定义了 HTTP 的上下文
type Context struct {
	context.Context
	writer  http.ResponseWriter
	request *http.Request
}

var contextType = reflect.TypeOf(&Context{})

// Value 返回Context的value
func (d *Context) Value(key any) any {
	if reflect.TypeOf(d) == key {
		return d
	}
	return d.Context.Value(key)
}

// FromContext 从上下文中获取 HTTP 连接
func FromContext(ctx context.Context) (writer http.ResponseWriter, request *http.Request, ok bool) {
	val := ctx.Value(contextType)
	if val == nil {
		return nil, nil, false
	}
	return val.(*Context).writer, val.(*Context).request, true
}

func (a *Http) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	//允许跨域
	writer.Header().Add("Access-Control-Allow-Origin", "*")
	writer.Header().Add("Access-Control-Allow-Headers", "*")
	writer.Header().Add("Access-Control-Allow-Methods", "*")
	//放行所有OPTIONS方法
	if request.Method == "OPTIONS" {
		writer.WriteHeader(http.StatusOK)
		return
	}

	start := time.Now()
	w := &ResponseWriter{
		writer: writer,
		status: http.StatusOK,
	}
	ctx := request.Context()
	if a.newContext != nil {
		ctx = a.newContext()
	}

	log := a.builderPool.Get().(*strings.Builder)
	log.Reset()
	defer a.builderPool.Put(log)

	defer func() {
		if r := recover(); r != nil {
			hlog.Error(ctx, "panic: %v\n%s", r, debug.Stack())

			w.status = http.StatusInternalServerError
			writer.WriteHeader(http.StatusInternalServerError)
		}
		old := time.Since(start) / time.Millisecond
		t := "[" + strconv.FormatFloat(float64(old), 'f', 3, 64) + "ms]"
		if 200 > old {
			log.WriteString(hutl.Yellow(t))
		} else {
			log.WriteString(hutl.Red(t))
		}

		log.WriteString(" ")
		httpIP, _ := hip.GetHttpIP(request)
		log.WriteString(httpIP)

		log.WriteString(" ")
		log.WriteString(request.Proto)

		log.WriteString(" ")
		log.WriteString(strconv.Itoa(w.status))

		log.WriteString(" ")
		log.WriteString(hutl.Green(request.URL.String()))

		_ = a.log.Output(1, LogHTTP, log.String())
	}()

	ctx = hlog.WithContext(ctx, request.Header.Get("X-Trace-Id"))
	log.WriteString("[")
	log.WriteString(hlog.FromContext(ctx))
	log.WriteString("] ")

	a.mux.ServeHTTP(w, request.WithContext(WithContext(ctx, w, request)))
}

// Shutdown 优雅关闭 HTTP 服务
func (a *Http) Shutdown(ctx context.Context) error {
	a.mu.Lock()
	a.closed = true
	a.config.Store(nil)
	h, listener := a.http, a.listener
	a.mu.Unlock()
	if h == nil {
		return nil
	}
	hlog.Info(ctx, "http server closing")
	defer func() {
		hlog.Info(ctx, "http server closed")
	}()
	// Init 前或 Serve 尚未接管监听器时，Shutdown 自身不会关闭端口。
	defer listener.Close()
	if err := h.Shutdown(ctx); err != nil {
		_ = h.Close()
		return err
	}
	return nil
}
