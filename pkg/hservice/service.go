package hservice

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json/v2"
	"errors"
	"math/big"
	rand2 "math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wskfjtheqian/hbuf_golang/pkg/herror"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hetcd"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hlog"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hrpc"
	"github.com/wskfjtheqian/hbuf_golang/pkg/htime"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hutl"
	"go.etcd.io/etcd/api/v3/mvccpb"
	clientv3 "go.etcd.io/etcd/client/v3"
	"go.etcd.io/etcd/client/v3/concurrency"
)

type Router struct {
	hrpc.Init
	isLocal bool
	host    string
}

type Dispatch func(list []Router, index int32) (hrpc.Init, int32)

type startupKey struct{}

// WithStartupContext 标记应用初始化调用。退出信号可中断配置重载，无需提前取消正在处理的请求。
func WithStartupContext(ctx context.Context, stopping <-chan struct{}) context.Context {
	return context.WithValue(ctx, startupKey{}, stopping)
}

type ContextOption func(c *Context)

func WithContextService(service *Service) ContextOption {
	return func(c *Context) {
		c.service = service
	}
}
func WithContextDispatch(dispatch Dispatch) ContextOption {
	return func(c *Context) {
		c.dispatch = dispatch
	}
}

// WithContext 创建一个新的Context
func WithContext(ctx context.Context, options ...ContextOption) context.Context {
	ret := &Context{
		Context: ctx,
	}

	val := ctx.Value(contextType)
	if val != nil {
		ret.service = val.(*Context).service
		ret.dispatch = val.(*Context).dispatch
	}
	for _, option := range options {
		option(ret)
	}
	return ret
}

// Context 是用于处理RPC请求的上下文
type Context struct {
	context.Context
	service  *Service
	dispatch Dispatch
}

var contextType = reflect.TypeOf(&Context{})

// Value 返回Context的value
func (d *Context) Value(key any) any {
	if reflect.TypeOf(d) == key {
		return d
	}
	return d.Context.Value(key)
}

// FromContext 从Context中获取Context
func FromContext(ctx context.Context) *Service {
	val := ctx.Value(contextType)
	if val == nil {
		return nil
	}
	return val.(*Context).service
}

// ProtocolName 协议名称
const ProtocolName = "hbuf-rpc://"

// http2Proto 服务端 TLS ALPN 协议标识
const http2Proto = "h2"

// RegisterInfo 定义了服务注册信息
type RegisterInfo struct {
	Name string `json:"name"`
	Addr string `json:"addr"`
	Path string `json:"path"`
}

type client struct {
	list     []Router
	dispatch Dispatch
	index    atomic.Int32
}

// 同一地址的服务复用 RPC 客户端，最后一条路由移除时释放连接池。
type remoteClient struct {
	rpc  *hrpc.Client
	http *hrpc.HttpClient
}

type Option func(*Service)

func WithServerOption(options ...hrpc.ServerOption) Option {
	return func(s *Service) {
		s.serverOptions = append(s.serverOptions, options...)
	}
}

func WithClientOption(options ...hrpc.ClientOption) Option {
	return func(s *Service) {
		s.clientOption = options
	}
}

// NewService 创建一个新的Service实例
func NewService(etcd *hetcd.Etcd, options ...Option) *Service {
	ret := &Service{
		etcd:       etcd,
		install:    make(map[string]*ServerInfo),
		servers:    make(map[string]*ServerInfo),
		clients:    make(map[string]*client),
		httpClient: make(map[string]remoteClient),
	}
	// 默认 JSON 编解码，可通过 Option 或 Config.Codec 覆盖
	ret.serverOptions = []hrpc.ServerOption{
		hrpc.WithServerEncoder(hrpc.NewJsonEncode()),
		hrpc.WithServerDecode(hrpc.NewJsonDecode()),
	}

	for _, option := range options {
		option(ret)
	}
	ret.rpcServer = hrpc.NewServer(ret.serverOptions...)
	return ret
}

// Service 定义了一个服务接口
type Service struct {
	lifecycle sync.Mutex
	config    atomic.Pointer[Config]
	prepared  atomic.Bool // 初始化或发布失败时，允许用相同配置重试。
	etcd      *hetcd.Etcd
	session   atomic.Pointer[concurrency.Session]
	listen    atomic.Pointer[net.Listener]
	addr      atomic.Pointer[string] // GetServerAddr 解析结果缓存，保证注册与注销使用一致地址
	rpcServer *hrpc.Server
	install   map[string]*ServerInfo

	servers    map[string]*ServerInfo
	clients    map[string]*client
	lock       sync.RWMutex
	httpClient map[string]remoteClient

	onRegisterInfo func(info *RegisterInfo)
	onDeleteInfo   func(info *RegisterInfo)

	routesChanged chan struct{} // 仅启动发现期间广播路由变化，发布完成后停止等待。
	startupDone   <-chan struct{}
	stopping      <-chan struct{}
	clientOption  []hrpc.ClientOption
	serverOptions []hrpc.ServerOption // 重建 rpcServer 时重放的选项（默认 HBuf 编解码 + 用户自定义）
	httpServer    atomic.Pointer[http.Server]
	h2Server      atomic.Pointer[hrpc.H2Server]

	discoveryCancel context.CancelFunc
	discoveryWG     sync.WaitGroup
	keepMu          sync.Mutex
	keepCancel      context.CancelFunc
	keepWG          sync.WaitGroup
}

// SetConfig 设置配置
func (s *Service) SetConfig(ctx context.Context, cfg *Config) error {
	start, err := s.PrepareConfig(ctx, cfg)
	if err != nil || start == nil {
		return err
	}
	return start()
}

// PrepareConfig 先初始化依赖和本地方法，应用初始化成功后再调用返回的函数对外发布。
func (s *Service) PrepareConfig(ctx context.Context, cfg *Config) (start func() error, err error) {
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	old := s.config.Load()
	if old.Equal(cfg) && (cfg == nil || s.prepared.Load()) {
		return nil, nil
	}
	if cfg != nil && cfg.Server == nil {
		return nil, herror.NewError("config is nil or server is nil")
	}

	// 注销、关闭监听和回收路由使用同一条路径，旧发现协程退出后才加载新配置。
	if old != nil {
		if err := s.shutdown(ctx); err != nil {
			return nil, err
		}
	}
	if cfg == nil {
		return func() error { return nil }, nil
	}
	s.config.Store(cfg)
	defer func() {
		if err != nil {
			_ = s.shutdown(ctx)
		}
	}()

	// 按配置重建 rpcServer：切换编解码器需要重建 Server，已安装服务会在下方重新注册。
	// 配置项 Codec 优先于 NewService 的默认 JSON 与 WithServerOption 自定义项。
	options := make([]hrpc.ServerOption, 0, len(s.serverOptions)+2)
	options = append(options, s.serverOptions...)
	options = append(options,
		hrpc.WithServerEncoder(s.newEncoder()),
		hrpc.WithServerDecode(s.newDecoder()),
	)
	s.rpcServer = hrpc.NewServer(options...)

	// Client 配置可选：为 nil 时跳过静态客户端建立，仅作为服务端或纯发现节点运行
	if cfg.Client != nil {
		for key, value := range cfg.Client.Server {
			if install, ok := s.install[key]; ok {
				for _, item := range value {
					if "local" == strings.ToLower(item) {
						s.addLocalClient(ctx, install)
					} else {
						parse, err := url.Parse(item)
						if err != nil {
							return nil, err
						}
						err = s.addHttpClient(ctx, install, parse)
						if err != nil {
							return nil, err
						}
					}
				}
			}
		}
	}

	discover := cfg.Client != nil && cfg.Client.Find && cfg.Server.Register
	providesRequired := false
	for _, item := range cfg.Server.List {
		if install, ok := s.install[item]; ok {
			s.rpcServer.Register(install.id, install.name, install.init, install.methods...)
			// 实例上线前无法从 etcd 发现自身，不能等待自己发布才能初始化。
			if discover && s.isRequired(install) {
				providesRequired = true
				if len(cfg.Client.Server[item]) == 0 {
					s.addLocalClient(ctx, install)
				}
			}
		}
	}

	if discover {
		watchCtx, cancel := context.WithCancel(ctx)
		watch, err := s.discover(watchCtx)
		if err != nil {
			cancel()
			return nil, err
		}
		s.discoveryCancel = cancel
		s.lock.Lock()
		s.routesChanged = make(chan struct{})
		s.startupDone = watchCtx.Done()
		s.stopping, _ = ctx.Value(startupKey{}).(<-chan struct{})
		s.lock.Unlock()
		s.discoveryWG.Go(func() {
			defer cancel()
			_ = s.watchDiscovery(watchCtx, watch)
		})
	}

	// 必需服务的提供者先初始化自身，否则互相等待对方发布会阻塞整个集群。
	// 普通实例仍在 Init 前等待所有必需服务，避免提前执行消息发布等操作。
	if !providesRequired {
		if err := s.waitRequired(ctx); err != nil {
			return nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if ctx.Value(startupKey{}) == nil {
		ctx = WithStartupContext(ctx, nil)
	}
	if err := s.rpcServer.Init(ctx, cfg.Server.List...); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.prepared.Store(true)
	return func() (err error) {
		s.lifecycle.Lock()
		defer s.lifecycle.Unlock()
		if s.config.Load() != cfg {
			return http.ErrServerClosed
		}
		defer func() {
			if err != nil {
				// 等待依赖时可能已经发布了本实例，用独立期限清理被取消的注册。
				cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
				defer cancel()
				_ = s.shutdown(cleanup)
			}
		}()
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := s.startRpcServer(ctx); err != nil {
			return err
		}

		if err := s.Register(ctx); err != nil {
			return err
		}

		if cfg.Server.Register {
			keepCtx, cancel := context.WithCancel(ctx)
			s.keepMu.Lock()
			s.keepCancel = cancel
			s.keepWG.Go(func() { s.keepSession(keepCtx) })
			s.keepMu.Unlock()
		}
		// 只发布已经完成初始化的 RPC。提供者也必须等齐必需路由才能报告就绪。
		if providesRequired {
			if err := s.waitRequired(ctx); err != nil {
				return err
			}
		}
		s.finishStartup()
		return nil
	}, nil
}

// 主动下线前先停止重注册，等待可能已发起的 Put 返回后再删除服务。
func (s *Service) stopKeepSession() {
	s.keepMu.Lock()
	defer s.keepMu.Unlock()
	if s.keepCancel != nil {
		s.keepCancel()
		s.keepWG.Wait()
		s.keepCancel = nil
	}
}

func (s *Service) keepSession(ctx context.Context) {
	for {
		if session := s.session.Load(); session != nil {
			select {
			case <-ctx.Done():
				return
			case <-session.Done():
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
		if err := s.Register(ctx); err != nil && ctx.Err() == nil {
			hlog.Error(ctx, "register service failed: %s", err)
		}
	}
}

// Register 注册服务到注册中心
func (s *Service) Register(ctx context.Context) error {
	s.session.Store(nil)

	// 检查配置是否为空
	cfg := s.config.Load()
	if cfg == nil || cfg.Server == nil {
		return herror.NewError("config is nil or server is nil")
	}
	// 如果配置中未开启注册，则不进行注册
	if !cfg.Server.Register {
		return nil
	}

	// 获取etcd客户端
	client, err := s.etcd.GetClient()
	if err != nil {
		return err
	}

	leaseTime := cfg.Server.LeaseTime
	if leaseTime == 0 {
		leaseTime = 5
	}

	// 申请租约时可被注销打断，续租和释放仍由 session 管理。
	lease, err := client.Grant(ctx, leaseTime)
	if err != nil {
		return herror.Wrap(err)
	}
	session, err := concurrency.NewSession(client, concurrency.WithLease(lease.ID), concurrency.WithTTL(int(leaseTime)))
	if err != nil {
		return herror.Wrap(err)
	}

	config := cfg.Server.Http
	var path string
	if config != nil && config.Path != nil {
		path = *config.Path
	}
	path = "/" + strings.Trim(path, "/") + "/"
	// Path 为 "/" 时构造出 "//"，会导致客户端路由 URL 与路径拼接错误
	if path == "//" {
		path = "/"
	}

	addr := s.GetServerAddr()
	for _, key := range cfg.Server.List {
		if _, ok := s.install[key]; ok {
			// 构造服务注册信息
			info := &RegisterInfo{
				Name: key,
				Addr: addr,
				Path: path,
			}
			name := ProtocolName + info.Addr + "/" + key
			value, err := json.Marshal(info)
			if err != nil {
				session.Orphan()
				return err
			}

			// 注册服务到etcd
			_, err = client.Put(ctx, name, string(value), clientv3.WithLease(session.Lease()))
			if err != nil {
				session.Orphan()
				return err
			}

			hlog.Info(ctx, "register service success: %s", key)
		}
	}

	s.session.Store(session)
	return nil
}

// Deregister 注销服务从注册中心
func (s *Service) Deregister(ctx context.Context) error {
	s.stopKeepSession()
	// 获取etcd客户端
	client, err := s.etcd.GetClient()
	if err != nil {
		return err
	}

	// RPC 服务未启动时服务地址为空，此时以空前缀删除会误删其他服务的注册信息
	addr := s.GetServerAddr()
	if addr == "" {
		return herror.NewError("server addr is empty, deregister aborted")
	}

	// 停止续租，即使 etcd 暂时不可用，旧地址也会在租约到期后消失。
	session := s.session.Swap(nil)
	if session != nil {
		session.Orphan()
	}
	if _, err := client.Delete(ctx, ProtocolName+addr+"/", clientv3.WithPrefix()); err != nil {
		return err
	}
	if session != nil {
		if _, err := client.Revoke(ctx, session.Lease()); err != nil {
			return err
		}
	}
	hlog.Info(ctx, "deregister service success")
	return nil
}

// Discovery 发现服务
func (s *Service) Discovery(ctx context.Context) error {
	cfg := s.config.Load()
	if cfg == nil || cfg.Server == nil {
		return nil
	}
	if !cfg.Server.Register {
		return nil
	}

	watch, err := s.discover(ctx)
	if err != nil {
		return err
	}
	return s.watchDiscovery(ctx, watch)
}

// 先同步加载现有路由，初始化方法可以直接使用已上线的依赖。
func (s *Service) discover(ctx context.Context) (clientv3.WatchChan, error) {
	//获取etcd客户端
	client, err := s.etcd.GetClient()
	if err != nil {
		return nil, err
	}

	// 构造服务查询信息
	name := ProtocolName
	resp, err := client.Get(ctx, name, clientv3.WithPrefix())
	if err != nil {
		return nil, err
	}

	// 解析服务信息
	for _, v := range resp.Kvs {
		err := s.parseRegisterInfo(v)
		if err != nil {
			hlog.Error(ctx, "add client failed: %s", err)
		}
	}

	// 监听服务变化。从全量拉取的下一个 revision 开始监听，
	// 否则 Get 与 Watch 间隙中发生的删除事件会永久丢失。
	return client.Watch(ctx, name, clientv3.WithPrefix(), clientv3.WithRev(resp.Header.Revision+1)), nil
}

// watchDiscovery 处理初始快照之后的路由变更。
func (s *Service) watchDiscovery(ctx context.Context, watchCh clientv3.WatchChan) error {
	for {
		select {
		case <-ctx.Done():
			hlog.Info(ctx, "discovery watch stopped: context canceled")
			return ctx.Err()
		case w, ok := <-watchCh:
			if !ok {
				hlog.Warn(ctx, "discovery watch channel closed")
				return nil
			}
			for _, ev := range w.Events {
				if ev.Type == clientv3.EventTypePut {
					err := s.parseRegisterInfo(ev.Kv)
					if err != nil {
						hlog.Error(ctx, "add client failed: %s", err)
					}
				} else if ev.Type == clientv3.EventTypeDelete {
					err := s.parseDeleteInfo(ev.Kv)
					if err != nil {
						hlog.Error(ctx, "delete client failed: %s", err)
					}
				}
			}
		}
	}
}

// startRpcServer 启动RPC服务
func (s *Service) startRpcServer(ctx context.Context) error {
	cfg := s.config.Load()
	if cfg == nil || cfg.Server == nil || cfg.Server.Http == nil {
		return nil
	}

	config := cfg.Server.Http
	var path = "/"
	if config.Path != nil {
		// Path 为 "/" 时构造出 "//"，会导致 HTTP 路由匹配与路径截取错位
		trimmed := strings.Trim(*config.Path, "/")
		if trimmed != "" {
			path = "/" + trimmed + "/"
		}
	}

	//获得IP地址
	address := ":0"
	if config.Address != nil {
		address = *config.Address
	}
	listen, err := net.Listen("tcp", address)
	if err != nil {
		return err
	}
	s.listen.Store(&listen)
	addr := serverAddr(listen)
	s.addr.Store(&addr)
	hlog.Info(ctx, "start rpc server: %s", listen.Addr())

	// 按配置选择传输层
	if cfg.GetTransport() == TransportH2Framer {
		return s.startH2FramerServer(ctx, path, listen)
	}
	return s.startHttpServer(ctx, path, listen)
}

// startHttpServer 基于标准库 net/http 启动 RPC 服务
func (s *Service) startHttpServer(ctx context.Context, path string, listen net.Listener) error {
	config := s.config.Load().Server.Http

	mux := http.NewServeMux()
	mux.Handle(path, hrpc.NewHttpServer(path, s.rpcServer))

	tlsConfig, err := s.newTlsConfig(config)
	if err != nil {
		return err
	}

	server := &http.Server{
		Handler:   mux,
		TLSConfig: tlsConfig,
	}
	s.httpServer.Store(server)
	go func() {
		err := server.ServeTLS(listen, "", "")
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			hlog.Error(ctx, "start https rpc server failed: %s", err)
			return
		}
	}()
	return nil
}

// startH2FramerServer 基于 hrpc.H2Framer 启动 RPC 服务
func (s *Service) startH2FramerServer(ctx context.Context, path string, listen net.Listener) error {
	config := s.config.Load().Server.Http

	tlsConfig, err := s.newTlsConfig(config)
	if err != nil {
		return err
	}

	// H2Framer 服务端为 prior-knowledge h2，由 TLS 层完成 ALPN h2 协商
	h2Server := hrpc.NewH2Server(path, s.rpcServer)
	s.h2Server.Store(h2Server)
	go func() {
		err := h2Server.Serve(tls.NewListener(listen, tlsConfig))
		if err != nil {
			hlog.Error(ctx, "start h2 framer rpc server failed: %s", err)
			return
		}
	}()
	return nil
}

// newTlsConfig 构造服务端 TLS 配置：优先加载 Crt/Key 证书，否则生成自签名证书。
// 证书与自签名场景下客户端均无法验证，故客户端统一跳过证书校验。
func (s *Service) newTlsConfig(config *Http) (*tls.Config, error) {
	if config.Crt != nil && config.Key != nil && *config.Crt != "" && *config.Key != "" {
		cert, err := tls.LoadX509KeyPair(*config.Crt, *config.Key)
		if err != nil {
			return nil, err
		}
		return &tls.Config{Certificates: []tls.Certificate{cert}, NextProtos: []string{http2Proto}}, nil
	}

	// 生成自签名证书
	privateKey, err := s.generatePrivateKey()
	if err != nil {
		return nil, err
	}
	cert, err := s.generateSelfSignedCert(privateKey)
	if err != nil {
		return nil, err
	}
	return &tls.Config{Certificates: []tls.Certificate{cert}, NextProtos: []string{http2Proto}}, nil
}

// 生成 ECDSA 私钥
func (s *Service) generatePrivateKey() (*ecdsa.PrivateKey, error) {
	return ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
}

// 自签名证书
func (s *Service) generateSelfSignedCert(privateKey *ecdsa.PrivateKey) (tls.Certificate, error) {
	// 填写自签名证书的信息
	template := x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject: pkix.Name{
			Organization: []string{"Fitten Tech"},
		},
		NotBefore:             htime.NowTime(),
		NotAfter:              htime.NowTime().AddDate(1, 0, 0),
		SubjectKeyId:          []byte{1, 2, 3, 4, 6},
		KeyUsage:              x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IsCA:                  false,
		BasicConstraintsValid: true,
		DNSNames:              []string{"localhost"},
	}

	// 自签名证书
	certBytes, err := x509.CreateCertificate(rand.Reader, &template, &template, &privateKey.PublicKey, privateKey)
	if err != nil {
		return tls.Certificate{}, err
	}

	// 创建 TLS 证书
	cert := tls.Certificate{
		Certificate: [][]byte{certBytes},
		PrivateKey:  privateKey,
	}

	return cert, nil
}

// GetServerAddr 返回启动监听时确定的地址，注册和注销使用相同值。
func (s *Service) GetServerAddr() string {
	if addr := s.addr.Load(); addr != nil {
		return *addr
	}
	return ""
}

// serverAddr 在监听成功时选取一次对外地址。
func serverAddr(listen net.Listener) string {
	addr, port, err := net.SplitHostPort(listen.Addr().String())
	if err != nil {
		return ""
	}
	if addr != "::" {
		return addr + ":" + port
	}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return ""
	}
	if len(addrs) == 0 {
		return ""
	}
	for _, item := range addrs {
		ipNet, ok := item.(*net.IPNet)
		if !ok {
			continue
		}

		ip := ipNet.IP.To4()
		if ip == nil || ip.String() == "127.0.0.1" {
			continue
		}

		return ip.String() + ":" + port
	}

	return addrs[0].(*net.IPNet).IP.String() + ":" + port
}

// parseRegisterInfo 解析服务注册信息
func (s *Service) parseRegisterInfo(v *mvccpb.KeyValue) error {
	info := &RegisterInfo{}
	err := json.Unmarshal(v.Value, info)
	if err != nil {
		return herror.Wrap(err)
	}

	install, ok := s.install[info.Name]
	if !ok {
		return nil
	}

	addr, err := url.Parse("https://" + info.Addr + "/" + info.Path) //解析服务地址
	if err != nil {
		return err
	}
	err = s.addHttpClient(context.Background(), install, addr)
	if err != nil {
		return err
	}

	if s.onRegisterInfo != nil {
		s.onRegisterInfo(info)
	}
	return nil
}

// parseDeleteInfo 解析服务删除信息
func (s *Service) parseDeleteInfo(v *mvccpb.KeyValue) error {
	info, err := url.Parse(string(v.Key)) //解析服务地址
	if err != nil {
		return err
	}

	install, ok := s.install[strings.Trim(info.Path, "/")]
	if !ok {
		return nil
	}

	err = s.delHttpClient(install, info.Host)
	if err != nil {
		return err
	}
	//
	//if s.onDeleteInfo != nil {
	//	s.onDeleteInfo(info)
	//}

	return nil
}

// newEncoder 按配置返回编解码器（服务端与客户端共用）
func (s *Service) newEncoder() hrpc.Encoder {
	if s.config.Load().GetCodec() == CodecHBuf {
		return hrpc.NewHBufEncode()
	}
	return hrpc.NewJsonEncode()
}

// newDecoder 按配置返回解码器（服务端与客户端共用）
func (s *Service) newDecoder() hrpc.Decoder {
	if s.config.Load().GetCodec() == CodecHBuf {
		return hrpc.NewHBufDecode()
	}
	return hrpc.NewJsonDecode()
}

// delHttpClient
func (s *Service) delHttpClient(install *ServerInfo, host string) error {
	s.lock.Lock()
	defer s.lock.Unlock()

	if val, ok := s.clients[install.name]; ok {
		// 复制一份新切片，避免直接在旧切片上修改导致 GetClient 并发冲突
		newList := hutl.Filter(val.list, func(router Router) bool {
			return router.isLocal || (!router.isLocal && router.host != host)
		})

		// 替换成新切片指针
		val.list = newList
	}
	for _, c := range s.clients {
		for _, route := range c.list {
			if !route.isLocal && route.host == host {
				return nil
			}
		}
	}
	if conn, ok := s.httpClient[host]; ok {
		delete(s.httpClient, host)
		conn.http.CloseIdleConnections()
	}
	return nil
}

// addHttpClient 增加HTTP客户端
func (s *Service) addHttpClient(ctx context.Context, install *ServerInfo, addr *url.URL) error {
	s.lock.Lock()
	defer s.lock.Unlock()

	connect, ok := s.httpClient[addr.Host]
	if !ok {
		// 按配置选择传输层与客户端编解码器。
		// 服务端证书为自签名或自定义，客户端统一跳过证书校验。
		var httpOptions []hrpc.HttpClientOption
		if s.config.Load().GetTransport() == TransportH2Framer {
			httpOptions = append(httpOptions,
				hrpc.WithInsecureSkipVerify(true),
				hrpc.WithH2FramerTransport(hrpc.NewH2FramerTransport(hrpc.WithFramerInsecureSkipVerify(true))),
			)
		} else {
			httpOptions = append(httpOptions, hrpc.WithInsecureSkipVerify(true))
		}
		connect.http = hrpc.NewHttpClient(addr.String(), httpOptions...)
		connect.rpc = hrpc.NewClient(
			connect.http.Request,
			hrpc.WithClientEncoder(s.newEncoder()),
			hrpc.WithClientDecode(s.newDecoder()),
		)
		for _, option := range s.clientOption {
			option(connect.rpc)
		}
		s.httpClient[addr.Host] = connect
	}

	c, ok := s.clients[install.name]
	if !ok {
		c = &client{
			list:     make([]Router, 0),
			dispatch: NewDispatchPriorityLocal(NewDispatchRandom()),
		}
		s.clients[install.name] = c
	}
	for _, route := range c.list {
		if !route.isLocal && route.host == addr.Host {
			return nil
		}
	}
	c.list = append(c.list, Router{
		Init:    install.client(connect.rpc),
		isLocal: false,
		host:    addr.Host,
	})

	s.notifyRoutes()
	return nil
}

// addLocalClient 增加本地客户端
func (s *Service) addLocalClient(ctx context.Context, install *ServerInfo) {
	s.lock.Lock()
	c, ok := s.clients[install.name]
	if !ok {
		c = &client{
			list:     make([]Router, 0),
			dispatch: NewDispatchPriorityLocal(NewDispatchRandom()),
		}
		s.clients[install.name] = c
	}
	c.list = append(c.list, Router{
		Init:    install.init,
		isLocal: true,
	})
	s.notifyRoutes()
	s.lock.Unlock()
}

func (s *Service) NewMiddleware() hrpc.Middleware {
	return func(next hrpc.Handler) hrpc.Handler {
		return func(ctx context.Context, req any) (any, error) {
			return next(WithContext(ctx, WithContextService(s)), req)
		}
	}
}

// GetClient 获取客户端
func (s *Service) GetClient(name string, dispatch Dispatch) hrpc.Init {
	return s.getClient(nil, name, dispatch)
}

// getClient 仅在服务发现启动期间等实际调用的 RPC，直接查询路由时不阻塞。
func (s *Service) getClient(ctx context.Context, name string, dispatch Dispatch) hrpc.Init {
	s.lock.Lock()
	clients := s.clients[name]
	for clients == nil || len(clients.list) == 0 {
		changed, done, stopping := s.routesChanged, s.startupDone, s.stopping
		info := s.install[name]
		// MQ 回调使用独立上下文，启动阶段也须等必需服务，普通请求不等可选服务。
		if ctx == nil || changed == nil || info == nil || (ctx.Value(startupKey{}) == nil && !s.isRequired(info)) {
			s.lock.Unlock()
			return nil
		}
		s.lock.Unlock()
		hlog.Info(ctx, "Waiting for service to come online: %s", name)
		select {
		case <-ctx.Done():
			return nil
		case <-done:
			return nil
		case <-stopping:
			return nil
		case <-changed:
		}
		s.lock.Lock()
		clients = s.clients[name]
	}
	defer s.lock.Unlock()
	if dispatch == nil {
		dispatch = clients.dispatch
	}

	c, index := dispatch(clients.list, clients.index.Load())
	clients.index.Add(index)
	return c
}

// isRequired 让本地路由补全和服务发现使用同一份启动依赖。
func (s *Service) isRequired(info *ServerInfo) bool {
	if cfg := s.config.Load(); cfg != nil && cfg.Client != nil {
		if required, ok := cfg.Client.Required[info.name]; ok {
			return required
		}
	}
	return info.required
}

// waitRequired 每次收到通知后重新核对路由，已经下线的客户端不能满足依赖。
func (s *Service) waitRequired(ctx context.Context) error {
	stopping, _ := ctx.Value(startupKey{}).(<-chan struct{})
	for {
		s.lock.RLock()
		changed, done := s.routesChanged, s.startupDone
		var missing []string
		for name, info := range s.install {
			if s.isRequired(info) {
				if c := s.clients[name]; c == nil || len(c.list) == 0 {
					missing = append(missing, name)
				}
			}
		}
		s.lock.RUnlock()
		if len(missing) == 0 {
			return ctx.Err()
		}
		hlog.Info(ctx, "Waiting for services to come online: %v", missing)
		select {
		case <-changed:
		case <-ctx.Done():
			return ctx.Err()
		case <-stopping:
			return context.Canceled
		case <-done:
			if err := ctx.Err(); err != nil {
				return err
			}
			return herror.NewError("service discovery stopped during startup")
		}
	}
}

// notifyRoutes 唤醒所有正在等待路由的初始化调用，调用方持有 s.lock。
func (s *Service) notifyRoutes() {
	if s.routesChanged != nil {
		close(s.routesChanged)
		s.routesChanged = make(chan struct{})
	}
}

// finishStartup 启动结束或失败后，缺少路由的普通请求仍然立即返回。
func (s *Service) finishStartup() {
	s.lock.Lock()
	defer s.lock.Unlock()
	if s.routesChanged != nil {
		close(s.routesChanged)
		s.routesChanged = nil
		s.startupDone = nil
		s.stopping = nil
	}
}

func (s *Service) Shutdown(ctx context.Context) error {
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	return s.shutdown(ctx)
}

// shutdown 释放本轮配置的资源，调用方持有 lifecycle。
func (s *Service) shutdown(ctx context.Context) error {
	s.finishStartup()
	s.prepared.Store(false)
	s.stopKeepSession()
	if s.session.Load() != nil {
		if err := s.Deregister(ctx); err != nil {
			hlog.Error(ctx, "deregister service failed: %s", err)
		}
	}
	if s.discoveryCancel != nil {
		s.discoveryCancel()
		s.discoveryWG.Wait()
		s.discoveryCancel = nil
	}

	listen := s.listen.Swap(nil)
	s.addr.Store(nil)
	var err error
	if server := s.httpServer.Swap(nil); server != nil {
		if err = server.Shutdown(ctx); err != nil {
			_ = server.Close()
		}
	}
	// H2 使用独立监听，TLS 初始化失败时也可能只有监听器。
	if listen != nil {
		_ = (*listen).Close()
	}
	if server := s.h2Server.Swap(nil); server != nil {
		err = server.Shutdown(ctx)
	}
	s.config.Store(nil)
	s.lock.Lock()
	pool := s.httpClient
	s.httpClient = make(map[string]remoteClient)
	clear(s.clients)
	s.lock.Unlock()
	for _, conn := range pool {
		conn.http.CloseIdleConnections()
	}
	return err
}

// ServerInfo 服务描述
type ServerInfo struct {
	s        *Service
	methods  []*hrpc.Method
	name     string
	id       int32
	client   func(c *hrpc.Client) hrpc.Init
	init     hrpc.Init
	required bool
}

func (r *ServerInfo) Register(id int32, name string, init hrpc.Init, methods ...*hrpc.Method) {
	r.id = id
	r.name = name
	r.methods = methods
	r.s.install[name] = r

}

type RegisterOption func(s *ServerInfo)

func WithRequired(required bool) RegisterOption {
	return func(s *ServerInfo) {
		s.required = required
	}
}

func Register[T hrpc.Init](s *Service, init T, server func(r hrpc.ServerRegister, s T), client func(c *hrpc.Client) T, options ...RegisterOption) {
	info := &ServerInfo{s: s, init: init, client: func(c *hrpc.Client) hrpc.Init {
		return client(c)
	}}
	for _, option := range options {
		option(info)
	}
	server(info, init)
}

func GetClient(ctx context.Context, name string) hrpc.Init {
	val := ctx.Value(contextType)
	if val == nil {
		return nil
	}

	c := val.(*Context)
	return c.service.getClient(ctx, name, c.dispatch)
}

// NewDispatchRandom 随机调度
func NewDispatchRandom() Dispatch {
	return func(list []Router, index int32) (hrpc.Init, int32) {
		index = rand2.Int32N(int32(len(list)))
		return list[index].Init, index
	}
}

// NewDispatchRoundRobin 轮询调度
func NewDispatchRoundRobin() Dispatch {
	return func(list []Router, index int32) (hrpc.Init, int32) {
		index++
		if index >= int32(len(list)) {
			index = 0
		}
		return list[index].Init, index
	}
}

// NewDispatchHash 哈希调度
func NewDispatchHash(hash uint64) Dispatch {
	return func(list []Router, index int32) (hrpc.Init, int32) {
		index = int32(hash % uint64(len(list)))
		return list[index].Init, index
	}
}

// NewDispatchPriorityLocal 优先本地路由
func NewDispatchPriorityLocal(dispatch Dispatch) Dispatch {
	return func(list []Router, index int32) (hrpc.Init, int32) {
		for _, router := range list {
			if router.isLocal {
				return router.Init, index
			}
		}
		return dispatch(list, index)
	}
}
