package hrpc

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"math"
	"net"
	"net/http"
	"reflect"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/gobwas/ws"
	"github.com/gobwas/ws/wsutil"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hbuf"
	"github.com/wskfjtheqian/hbuf_golang/pkg/herror"
	"github.com/wskfjtheqian/hbuf_golang/pkg/hlog"
	"github.com/wskfjtheqian/hbuf_golang/pkg/htime"
)

type rawMessage []byte

func (d rawMessage) Read(p []byte) (n int, err error) {
	n = copy(p, d)
	if n < len(p) {
		err = io.EOF
	}
	return
}

func (d *rawMessage) Write(p []byte) (n int, err error) {
	*d = append(*d, p...)
	return len(p), nil
}

func (d rawMessage) MarshalJSON() ([]byte, error) {
	if d == nil {
		return []byte("null"), nil
	}
	return d, nil
}

func (d *rawMessage) UnmarshalJSON(b []byte) error {
	*d = b
	return nil
}

type WebSocketData struct {
	Header http.Header `json:"header,omitempty"`
	Path   string      `json:"path,omitempty"`
	Data   rawMessage  `json:"data,omitempty"`
	Id     uint64      `json:"id,omitempty"`
	Status int32       `json:"status,omitempty"`
	Type   Type        `json:"type,omitempty"`
}

func (w *WebSocketData) Read(p []byte) (n int, err error) {
	return w.Data.Read(p)
}

func (w *WebSocketData) Write(p []byte) (n int, err error) {
	return w.Data.Write(p)
}

var webSocketData WebSocketData
var webSocketDataDescriptor = hbuf.NewDataDescriptor(0, false, reflect.TypeOf(webSocketData), nil, map[uint16]hbuf.Descriptor{
	1: hbuf.NewInt8Descriptor(unsafe.Offsetof(webSocketData.Type), false),
	2: hbuf.NewMapDescriptor[string, []string](unsafe.Offsetof(webSocketData.Header), hbuf.NewStringDescriptor(0, false), hbuf.NewListDescriptor[string](0, hbuf.NewStringDescriptor(0, false), false), false),
	3: hbuf.NewBytesDescriptor(unsafe.Offsetof(webSocketData.Data), false),
	4: hbuf.NewUint64Descriptor(unsafe.Offsetof(webSocketData.Id), false),
	5: hbuf.NewStringDescriptor(unsafe.Offsetof(webSocketData.Path), false),
	6: hbuf.NewInt32Descriptor(unsafe.Offsetof(webSocketData.Status), false),
})

func (w *WebSocketData) Descriptors() hbuf.Descriptor {
	return webSocketDataDescriptor
}

type writeType int

// ////////////////////////////////////////////////////////////////////////////////////////////////////////////////////

func newWebSocket(ctx context.Context, conn net.Conn, response Response, key string) *webSocket {
	ret := &webSocket{
		key:         key,
		conn:        conn,
		encoder:     NewJsonEncode(),
		decoder:     NewJsonDecode(),
		responseMap: make(map[uint64]chan *WebSocketData),
		write:       make(chan *WebSocketData),
		done:        make(chan struct{}),
		response:    response,
		responseMiddleware: func(next Response) Response {
			return response
		},
		requestMiddleware: func(next Request) Request {
			return next
		},
		pingInterval: 5 * time.Second,
		pongWait:     10 * time.Second,
		ctx:          ctx,
	}
	ret.requestTimeout = 30 * time.Second
	return ret
}

type webSocket struct {
	id          atomic.Uint64
	conn        net.Conn
	lock        sync.RWMutex
	encoder     Encoder
	decoder     Decoder
	responseMap map[uint64]chan *WebSocketData
	write       chan *WebSocketData
	done        chan struct{}

	requestMiddleware  RequestMiddleware
	response           Response
	responseMiddleware ResponseMiddleware
	ctx                context.Context

	pingInterval   time.Duration
	pongWait       time.Duration
	requestTimeout time.Duration
	isSendPing     bool
	onClose        func()
	state          ws.State
	key            string
}

func (s *webSocket) Context() context.Context {
	if s.ctx != nil {
		return s.ctx
	}
	return context.Background()
}

// send 安全发送数据,连接关闭时返回错误。
// 写通道永不 close,配合 done channel 避免 send on closed channel panic。
func (s *webSocket) send(data *WebSocketData) error {
	select {
	case s.write <- data:
		return nil
	case <-s.done:
		return errors.New("connection is closed")
	}
}

func (s *webSocket) run() {
	var ticker *time.Ticker
	if s.isSendPing {
		ticker = time.NewTicker(s.pingInterval)
	}

	go func() {
		ctx := hlog.NewContext()
		for {
			err := s.conn.SetReadDeadline(htime.NowTime().Add(s.pongWait))
			if err != nil {
				hlog.Warn(ctx, "set read deadline :%v", err)
				break
			}

			payload, opCode, err := wsutil.ReadData(s.conn, s.state)
			if err != nil {
				hlog.Warn(ctx, "read data :%v", err)
				break
			}
			switch opCode {
			case ws.OpText:
			case ws.OpBinary:
				var data WebSocketData
				err = s.decoder(bytes.NewBuffer(payload))(&data)
				if err != nil {
					herror.PrintStack(ctx, err)
				}
				if data.Type == TypePing {
					if err := s.send(&WebSocketData{Type: TypePong}); err != nil {
						break
					}
					continue
				}
				if data.Type == TypeRequest || data.Type == TypeNotification {
					go s.onResponse(&data, data.Type == TypeNotification)
				} else if data.Type == TypeResponse {
					s.lock.RLock()
					response, ok := s.responseMap[data.Id]
					s.lock.RUnlock()
					if ok {
						response <- &data
					}
				}

			}
		}

		close(s.done)
		_ = s.conn.Close()
		if ticker != nil {
			ticker.Stop()
		}
		if s.onClose != nil {
			s.onClose()
		}
	}()

	go func() {
		ctx := hlog.NewContext()
		for {
			writeData := func(data *WebSocketData) {

				buf := bytes.NewBuffer(nil)
				err := s.encoder(buf)(data)
				if err != nil {
					herror.PrintStack(ctx, err)
				}

				frame := ws.NewBinaryFrame(buf.Bytes())
				if s.state == ws.StateClientSide {
					frame = ws.MaskFrameInPlace(frame)
				}
				err = ws.WriteFrame(s.conn, frame)
				if err != nil {
					hlog.Warn(ctx, "write frame :%v", err)
					return
				}
			}
			if ticker != nil {
				select {
				case <-s.done:
					return
				case <-ticker.C:
					writeData(&WebSocketData{Type: TypePing})
				case data := <-s.write:
					writeData(data)
				}
			} else {
				select {
				case <-s.done:
					return
				case data := <-s.write:
					writeData(data)
				}
			}
		}
	}()
}

// Request 发送请求
func (s *webSocket) Request(ctx context.Context, path string, notification bool, callback func(writer io.Writer) error) (io.ReadCloser, error) {
	return s.requestMiddleware(func(ctx context.Context, path string, notification bool, callback func(writer io.Writer) error) (io.ReadCloser, error) {
		data := &WebSocketData{
			Path:   path,
			Header: http.Header{},
		}

		err := callback(data)
		if err != nil {
			return nil, err
		}

		for key, values := range GetHeaders(ctx) {
			for _, value := range values {
				data.Header.Add(key, value)
			}
		}
		if notification {
			data.Type = TypeNotification
			if err := s.send(data); err != nil {
				return nil, err
			}
			return nil, nil
		}

		data.Type = TypeRequest
		data.Id = s.id.Add(1)

		response := make(chan *WebSocketData, 1)
		s.lock.Lock()
		s.responseMap[data.Id] = response
		s.lock.Unlock()

		defer func() {
			s.lock.Lock()
			delete(s.responseMap, data.Id)
			s.lock.Unlock()
			close(response)
		}()

		if err := s.send(data); err != nil {
			return nil, err
		}

		timer := time.NewTimer(s.requestTimeout)
		defer timer.Stop()
		select {
		case <-timer.C:
			return nil, errors.New("time out")
		case val := <-response:
			if val.Status != http.StatusOK {
				return nil, errors.New(http.StatusText(int(val.Status)))
			}
			return io.NopCloser(val), nil
		}
	})(ctx, path, notification, callback)
}

// onResponse  当从客户端接收到请求时调用
func (s *webSocket) onResponse(data *WebSocketData, notification bool) {
	ctx := s.Context()
	defer func() {
		if r := recover(); r != nil {
			hlog.Error(ctx, "panic: %v\n%s", r, debug.Stack())
		}
	}()

	response := &WebSocketData{
		Id:     data.Id,
		Type:   TypeResponse,
		Status: http.StatusOK,
	}
	if nil == s.response {
		response.Status = http.StatusNotFound
		_ = s.send(response)
		return
	}

	if notification {
		err := s.responseMiddleware(func(ctx context.Context, path string, writer io.Writer, reader io.Reader, header http.Header) error {
			return s.response(ctx, path, writer, reader, header)
		})(ctx, data.Path, response, data, data.Header)
		if err != nil {
			herror.PrintStack(ctx, err)
		}
		return
	}

	err := s.responseMiddleware(func(ctx context.Context, path string, writer io.Writer, reader io.Reader, header http.Header) error {
		return s.response(ctx, path, writer, reader, header)
	})(ctx, strings.TrimLeft(data.Path, "/"), response, data, data.Header)
	if err != nil {
		var e *Result[hbuf.Data]
		if errors.As(err, &e) {
			// 必须用 NewResult 构造,字面量缺少 descriptor,HBuf 编码会 panic
			if e.Code == CodeNotFound {
				err = s.encoder(response)(NewResult[hbuf.Data](http.StatusNotFound, "Not Found", nil))
				if err != nil {
					herror.PrintStack(ctx, err)
					return
				}
			} else {
				err = s.encoder(response)(e)
				if err != nil {
					herror.PrintStack(ctx, err)
					return
				}
			}
		} else {
			if err.Error() == "context canceled" {
				hlog.Warn(ctx, "%s", err.Error())
			} else {
				herror.PrintStack(ctx, err)
			}
		}
	} else {
		response.Status = http.StatusOK
	}
	_ = s.send(response)
	return
}

func (s *webSocket) Close(ctx context.Context) {
	err := s.conn.Close()
	if err != nil {
		hlog.Error(ctx, "close websocket error:%v", err)
		return
	}
}

////////////////////////////////////////////////////////////////////////////////////////////////////////////////////////

// WebSocketClientOptions WebSocket客户端选项
type WebSocketClientOptions func(c *WebSocketClient)

// WithWebSocketClientResponseMiddleware  设置WebSocket客户端响应中间件
func WithWebSocketClientResponseMiddleware(middleware ...ResponseMiddleware) WebSocketClientOptions {
	return func(c *WebSocketClient) {
		c.responseMiddleware = func(next Response) Response {
			for _, m := range middleware {
				next = m(next)
			}
			return next
		}
	}
}

// WithWebSocketClientRequestMiddleware 设置WebSocket客户端请求中间件
func WithWebSocketClientRequestMiddleware(middleware RequestMiddleware) WebSocketClientOptions {
	return func(c *WebSocketClient) {
		c.requestMiddleware = middleware
	}
}

func WithWebSocketClientDecode(decoder Decoder) WebSocketClientOptions {
	return func(c *WebSocketClient) {
		c.decode = decoder
	}
}

func WithWebSocketClientEncode(encoder Encoder) WebSocketClientOptions {
	return func(c *WebSocketClient) {
		c.encode = encoder
	}
}

func WithWebSocketClientPingInterval(interval time.Duration) WebSocketClientOptions {
	return func(c *WebSocketClient) {
		c.pingInterval = interval
	}
}

func WithWebSocketClientPongWait(wait time.Duration) WebSocketClientOptions {
	return func(c *WebSocketClient) {
		c.pongWait = wait
	}
}

func WithWebSocketClientIsSendPing(isSendPing bool) WebSocketClientOptions {
	return func(c *WebSocketClient) {
		c.isSendPing = isSendPing
	}
}

// WithWebSocketClientRequestTimeout 设置WebSocket客户端请求超时时间
func WithWebSocketClientRequestTimeout(timeout time.Duration) WebSocketClientOptions {
	return func(c *WebSocketClient) {
		c.requestTimeout = timeout
	}
}

// WithWebSocketClientTLSConfig 设置WebSocket客户端的TLS配置
func WithWebSocketClientTLSConfig(tlsConfig *tls.Config) WebSocketClientOptions {
	return func(c *WebSocketClient) {
		c.dialer.TLSConfig = tlsConfig
	}
}

// WithWebSocketClientInsecureSkipVerify 跳过TLS证书校验(仅建议测试环境使用)
func WithWebSocketClientInsecureSkipVerify(insecureSkipVerify bool) WebSocketClientOptions {
	return func(c *WebSocketClient) {
		if c.dialer.TLSConfig == nil {
			c.dialer.TLSConfig = &tls.Config{}
		}
		c.dialer.TLSConfig.InsecureSkipVerify = insecureSkipVerify
	}
}

// NewWebSocketClient 创建一个WebSocket客户端
func NewWebSocketClient(base string, response Response, options ...WebSocketClientOptions) *WebSocketClient {
	ret := &WebSocketClient{
		base:     base,
		response: response,
		requestMiddleware: func(next Request) Request {
			return next
		},
		responseMiddleware: func(next Response) Response {
			return next
		},
		isSendPing:     true,
		pongWait:       60 * time.Second,
		pingInterval:   30 * time.Second,
		requestTimeout: 30 * time.Second,
		dialer: &ws.Dialer{
			TLSConfig: &tls.Config{},
		},
	}

	for _, option := range options {
		option(ret)
	}
	return ret
}

// WebSocketClient WebSocket客户端
type WebSocketClient struct {
	requestMiddleware  RequestMiddleware
	responseMiddleware ResponseMiddleware
	base               string
	socket             *webSocket
	response           Response
	decode             Decoder
	encode             Encoder
	isSendPing         bool
	pongWait           time.Duration
	pingInterval       time.Duration
	requestTimeout     time.Duration
	dialer             *ws.Dialer
}

// Connect 连接客户端
func (c *WebSocketClient) Connect(ctx context.Context) error {
	conn, _, _, err := c.dialer.Dial(ctx, c.base)
	if err != nil {
		return err
	}

	c.socket = newWebSocket(ctx, conn, c.response, "")
	if c.responseMiddleware != nil {
		c.socket.responseMiddleware = c.responseMiddleware
	}
	if c.requestMiddleware != nil {
		c.socket.requestMiddleware = c.requestMiddleware
	}
	if c.decode != nil {
		c.socket.decoder = c.decode
	}
	if c.encode != nil {
		c.socket.encoder = c.encode
	}
	c.socket.isSendPing = c.isSendPing
	c.socket.pongWait = c.pongWait
	c.socket.pingInterval = c.pingInterval
	c.socket.requestTimeout = c.requestTimeout
	c.socket.run()
	return nil
}

func (c *WebSocketClient) Request(ctx context.Context, path string, notification bool, callback func(writer io.Writer) error) (io.ReadCloser, error) {
	path = "/" + path
	return c.socket.Request(ctx, path, notification, callback)
}

// //////////////////////////////////////////////////////////////////////////////////////////////////////////////////////

// WebSocketServerOptions WebSocket服务器选项
type WebSocketServerOptions func(s *WebSocketServer)

// WithWebSocketServerResponseMiddleware 设置WebSocket服务器响应中间件
func WithWebSocketServerResponseMiddleware(middleware ...ResponseMiddleware) WebSocketServerOptions {
	return func(s *WebSocketServer) {
		s.responseMiddleware = func(next Response) Response {
			for i := len(middleware) - 1; i >= 0; i-- {
				next = middleware[i](next)
			}
			return next
		}
	}
}

// WithWebSocketServerRequestMiddleware 设置WebSocket服务器请求中间件
func WithWebSocketServerRequestMiddleware(middleware ...RequestMiddleware) WebSocketServerOptions {
	return func(s *WebSocketServer) {
		s.requestMiddleware = func(next Request) Request {
			for i := len(middleware) - 1; i >= 0; i-- {
				next = middleware[i](next)
			}
			return next
		}
	}
}

func WithWebSocketServerDecode(decoder Decoder) WebSocketServerOptions {
	return func(s *WebSocketServer) {
		s.decode = decoder
	}
}

func WithWebSocketServerEncode(encoder Encoder) WebSocketServerOptions {
	return func(s *WebSocketServer) {
		s.encode = encoder
	}
}

func WithWebSocketServerPingInterval(interval time.Duration) WebSocketServerOptions {
	return func(s *WebSocketServer) {
		s.pingInterval = interval
	}
}

func WithWebSocketServerPongWait(wait time.Duration) WebSocketServerOptions {
	return func(s *WebSocketServer) {
		s.pongWait = wait
	}
}

func WithWebSocketServerIsSendPing(isSendPing bool) WebSocketServerOptions {
	return func(s *WebSocketServer) {
		s.isSendPing = isSendPing
	}
}

func WithWebSocketServerProtocol(check func(s string) bool) WebSocketServerOptions {
	return func(s *WebSocketServer) {
		s.upgrader.Protocol = check
	}
}

// NewWebSocketServer 创建一个WebSocket服务器
func NewWebSocketServer(response Response, options ...WebSocketServerOptions) *WebSocketServer {
	ret := &WebSocketServer{
		response: response,
		requestMiddleware: func(next Request) Request {
			return next
		},
		responseMiddleware: func(next Response) Response {
			return next
		},
		isSendPing:   false,
		pongWait:     60 * time.Second,
		pingInterval: 30 * time.Second,
		upgrader:     &ws.HTTPUpgrader{},
		manager:      NewClientManager(0),
		conns:        make(map[*webSocket]struct{}),
	}

	for _, option := range options {
		option(ret)
	}
	return ret
}

////////////////////////////////////////////////////////////////////////////////////////////////////////////////////////

// WebSocketServer WebSocket服务器
type WebSocketServer struct {
	requestMiddleware  RequestMiddleware
	responseMiddleware ResponseMiddleware
	manager            *ClientManager
	response           Response
	decode             Decoder
	encode             Encoder
	pingInterval       time.Duration
	pongWait           time.Duration
	isSendPing         bool
	upgrader           *ws.HTTPUpgrader
	lock               sync.Mutex
	listener           net.Listener
	handshake          net.Conn                // 独立监听模式下正在握手的连接
	conns              map[*webSocket]struct{} // 包括无标识和登记中的连接，nil 表示已关停
}

// closed 判断是否已停止接入连接。
func (w *WebSocketServer) closed() bool {
	w.lock.Lock()
	defer w.lock.Unlock()
	return w.conns == nil
}

// Serve 启动WebSocket服务器
func (w *WebSocketServer) ServeHTTP(writer http.ResponseWriter, request *http.Request, id string, onConnect func(), onClose func()) {
	if w.closed() {
		writer.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	conn, _, _, err := w.upgrader.Upgrade(request, writer)
	if err != nil {
		http.Error(writer, http.StatusText(http.StatusUpgradeRequired), http.StatusUpgradeRequired)
		return
	}

	w.handleConnection(request.Context(), conn, id, onConnect, onClose)
}

// ListenAndServe 监听WebSocket服务器
func (w *WebSocketServer) ListenAndServe(ctx context.Context, addr string) error {
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	w.lock.Lock()
	if w.conns == nil {
		w.lock.Unlock()
		_ = listener.Close()
		return http.ErrServerClosed
	}
	w.listener = listener
	w.lock.Unlock()
	defer func() {
		w.lock.Lock()
		w.listener = nil
		w.lock.Unlock()
		_ = listener.Close()
	}()
	stop := context.AfterFunc(ctx, func() { _ = listener.Close() })
	defer stop()

	upgrade := ws.Upgrader{
		ReadBufferSize:  1024,
		WriteBufferSize: 1024,
	}
	for {
		conn, err := listener.Accept()
		if err != nil {
			return err
		}
		w.lock.Lock()
		if w.conns == nil {
			w.lock.Unlock()
			_ = conn.Close()
			return http.ErrServerClosed
		}
		w.handshake = conn
		w.lock.Unlock()
		_, err = upgrade.Upgrade(conn)
		w.lock.Lock()
		w.handshake = nil
		w.lock.Unlock()
		if err != nil {
			_ = conn.Close()
			return err
		}
		w.handleConnection(ctx, conn, "", nil, nil)
	}
}

// handleConnection 处理WebSocket连接
func (w *WebSocketServer) handleConnection(ctx context.Context, conn net.Conn, id string, onConnect func(), onClose func()) {
	socket := newWebSocket(ctx, conn, w.response, id)
	if w.responseMiddleware != nil {
		socket.responseMiddleware = w.responseMiddleware
	}
	if w.requestMiddleware != nil {
		socket.requestMiddleware = w.requestMiddleware
	}
	if w.decode != nil {
		socket.decoder = w.decode
	}
	if w.encode != nil {
		socket.encoder = w.encode
	}
	socket.isSendPing = w.isSendPing
	socket.pongWait = w.pongWait
	socket.pingInterval = w.pingInterval

	// 升级期间可能已关停。先登记连接再执行回调，关停时也能关闭正在登记的连接。
	w.lock.Lock()
	if w.conns == nil {
		w.lock.Unlock()
		socket.Close(ctx)
		return
	}
	w.conns[socket] = struct{}{}
	w.lock.Unlock()

	if onConnect != nil {
		onConnect()
	}
	// onClose 必须在 run 之前设置,保证读 goroutine 退出时读取无竞态
	socket.onClose = func() {
		w.lock.Lock()
		delete(w.conns, socket)
		w.lock.Unlock()
		if len(id) > 0 {
			w.manager.CompareAndDelete(id, socket)
		}
		if onClose != nil {
			onClose()
		}
	}
	if w.closed() {
		socket.onClose()
		return
	}
	if len(id) > 0 {
		old, ok := w.manager.Swap(id, socket)
		if ok {
			old.Close(ctx)
		}
	}
	socket.run()
}

// CloseClient 关闭客户端
func (w *WebSocketServer) CloseClient(ctx context.Context, id string) {
	client := w.manager.Del(id)
	if client != nil {
		client.Close(ctx)
	}
}

// Shutdown 关闭监听器与所有活跃连接
func (w *WebSocketServer) Shutdown(ctx context.Context) error {
	w.lock.Lock()
	listener := w.listener
	w.listener = nil
	handshake := w.handshake
	w.handshake = nil
	conns := w.conns
	w.conns = nil
	w.lock.Unlock()
	if listener != nil {
		_ = listener.Close()
	}
	if handshake != nil {
		_ = handshake.Close()
	}
	for client := range conns {
		client.Close(ctx)
	}
	return nil
}

var clientContextType = reflect.TypeOf(&ClientContext{})

func WithClientContextKeys(ctx context.Context, keys ...string) *ClientContext {
	return &ClientContext{
		Context: ctx,
		Range: func(manage *ClientManager, fun func(key string, socket *webSocket) bool) {
			for _, key := range keys {
				if socket, ok := manage.Get(key); ok {
					if !fun(key, socket) {
						break
					}
				}
			}
		},
	}
}

func WithClientContextAll(ctx context.Context) *ClientContext {
	return &ClientContext{
		Context: ctx,
		Range: func(manage *ClientManager, fun func(key string, socket *webSocket) bool) {
			manage.Range(fun)
		},
	}
}

// FromClientContext 从Context中获取Context
func FromClientContext(ctx context.Context) *ClientContext {
	val := ctx.Value(clientContextType)
	if val == nil {
		return nil
	}
	return val.(*ClientContext)
}

type ClientContext struct {
	context.Context
	Range func(manage *ClientManager, fun func(key string, ws *webSocket) bool)
}

func (d *ClientContext) Value(key any) any {
	if reflect.TypeOf(d) == key {
		return d
	}
	return d.Context.Value(key)
}

func (w *WebSocketServer) Request(ctx context.Context, path string, notification bool, callback func(writer io.Writer) error) (io.ReadCloser, error) {
	a := FromClientContext(ctx)
	if a == nil {
		return nil, herror.NewError("client context is nil")
	}
	var read io.ReadCloser
	var err error

	path = "/" + path
	a.Range(w.manager, func(key string, ws *webSocket) bool {
		read, err = ws.Request(ctx, path, notification, callback)
		return err == nil
	})
	return read, err
}

type ClientShard struct {
	sync.RWMutex
	clients map[string]*webSocket
}

func NewClientManager(shardCount int) *ClientManager {
	if shardCount <= 0 {
		shardCount = runtime.NumCPU() * 8
	}

	// 使用 2 的幂次，便于位运算
	if shardCount&(shardCount-1) != 0 {
		// 找到下一个2的幂次
		shardCount = 1 << uint(math.Ceil(math.Log2(float64(shardCount))))
	}

	shards := make([]*ClientShard, shardCount)
	for i := 0; i < shardCount; i++ {
		shards[i] = &ClientShard{
			clients: make(map[string]*webSocket, 1024), // 预分配容量
		}
	}

	return &ClientManager{
		shards: shards,
		num:    shardCount,
		hasher: func(key string) uint32 {
			// 使用更快的哈希算法
			h := uint32(2166136261)
			for i := 0; i < len(key); i++ {
				h = (h ^ uint32(key[i])) * 16777619
			}
			return h
		},
	}
}

type ClientManager struct {
	shards []*ClientShard
	num    int
	hasher func(string) uint32
}

func (m *ClientManager) getShardIndex(key string) int {
	// 因为是2的幂次，可以用位运算替代取模
	return int(m.hasher(key) & uint32(m.num-1))
}

func (m *ClientManager) Get(key string) (*webSocket, bool) {
	index := m.getShardIndex(key)
	shard := m.shards[index]

	shard.RLock()
	defer shard.RUnlock()

	client, ok := shard.clients[key]
	return client, ok
}

func (m *ClientManager) Swap(key string, socket *webSocket) (*webSocket, bool) {
	index := m.getShardIndex(key)
	shard := m.shards[index]

	shard.Lock()
	defer shard.Unlock()
	old, ok := shard.clients[key]
	shard.clients[key] = socket
	return old, ok
}

func (m *ClientManager) Del(key string) *webSocket {
	index := m.getShardIndex(key)
	shard := m.shards[index]

	shard.Lock()
	defer shard.Unlock()
	client := shard.clients[key]
	delete(shard.clients, key)

	return client
}

func (m *ClientManager) CompareAndDelete(key string, socket *webSocket) bool {
	index := m.getShardIndex(key)
	shard := m.shards[index]

	shard.Lock()
	defer shard.Unlock()

	if val, ok := shard.clients[key]; ok && val == socket {
		delete(shard.clients, key)
		return true
	}
	return false
}

func (m *ClientManager) Range(f func(key string, client *webSocket) bool) {
	for i := 0; i < m.num; i++ {
		shard := m.shards[i]

		shard.RLock()
		shouldContinue := true
		for key, client := range shard.clients {
			if !f(key, client) {
				shouldContinue = false
				break
			}
		}
		shard.RUnlock()

		if !shouldContinue {
			return
		}
	}
}
