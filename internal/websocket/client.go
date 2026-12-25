package websocket

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"wx_channel/internal/utils"

	"github.com/coder/websocket"
	json "github.com/json-iterator/go"
)

// Client 表示一个 WebSocket 客户端连接
type Client struct {
	ID             string // 客户端 ID
	Conn           *websocket.Conn
	RemoteAddr     string // 远程地址
	send           chan []byte
	hub            *Hub
	mu             sync.Mutex
	ctx            context.Context
	cancel         context.CancelFunc
	closed         bool
	macPageClosed  bool // 原生关页期间收到了 pagehide 的关闭原因，非普通断网
	lastPing       time.Time
	lastSeen       time.Time
	pagePath       string
	href           string
	pageInstanceID string
	workID         string
	apiReady       bool
	visible        bool
	hiddenSince    time.Time
	methods        map[string]bool
	activeRequests int32 // 活跃请求数（原子操作）

	registeredSequence uint64 // 仅在 Hub.mu 下读写
}

// NewClient 创建新的客户端
func NewClient(conn *websocket.Conn, hub *Hub) *Client {
	ctx, cancel := context.WithCancel(context.Background())
	return &Client{
		Conn:       conn,
		RemoteAddr: "unknown",
		send:       make(chan []byte, 256),
		hub:        hub,
		ctx:        ctx,
		cancel:     cancel,
		lastPing:   time.Now(),
		lastSeen:   time.Now(),
		methods:    make(map[string]bool),
	}
}

// NewClientWithAddr 创建新的客户端（带远程地址）
func NewClientWithAddr(conn *websocket.Conn, hub *Hub, remoteAddr string) *Client {
	ctx, cancel := context.WithCancel(context.Background())
	return &Client{
		Conn:       conn,
		RemoteAddr: remoteAddr,
		send:       make(chan []byte, 256),
		hub:        hub,
		ctx:        ctx,
		cancel:     cancel,
		lastPing:   time.Now(),
		lastSeen:   time.Now(),
		methods:    make(map[string]bool),
	}
}

// ReadPump 从 WebSocket 连接读取消息
func (c *Client) ReadPump() {
	defer func() {
		if r := recover(); r != nil {
			utils.LogError("ReadPump panic 恢复: %v", r)
		}
		c.hub.unregister <- c
		c.Close()
	}()

	// 设置最大消息大小为 50MB (大列表数据可能超过10MB)
	c.Conn.SetReadLimit(50 * 1024 * 1024)

	// 启动 ping 循环
	go c.pingLoop()

	// Create a worker pool to limit concurrent API response processing
	const numWorkers = 5
	msgChan := make(chan WSMessage, 50)
	var wg sync.WaitGroup

	// Start workers
	for i := 0; i < numWorkers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for msg := range msgChan {
				func() {
					defer func() {
						if r := recover(); r != nil {
							utils.LogError("API 响应处理 panic: %v", r)
						}
					}()

					var resp APICallResponse
					if err := json.Unmarshal(msg.Data, &resp); err != nil {
						utils.LogError("API 响应解析失败: %v", err)
						return
					}
					c.hub.handleAPIResponse(resp)
				}()
			}
		}()
	}

	// Ensure workers are cleaned up
	defer func() {
		close(msgChan)
		wg.Wait()
	}()

	for {

		// 使用 context 控制读取超时
		ctx, cancel := context.WithTimeout(c.ctx, 300*time.Second)
		messageType, message, err := c.Conn.Read(ctx)
		cancel()

		if err != nil {
			c.recordMacPageClose(err)
			if errors.Is(err, context.DeadlineExceeded) || strings.Contains(err.Error(), "context deadline exceeded") {
				utils.LogWarn("WebSocket 连接空闲超时，关闭连接: %s", c.RemoteAddr)
			} else if errors.Is(err, context.Canceled) || strings.Contains(err.Error(), "context canceled") {
				utils.LogInfo("WebSocket 上下文已取消: %s", c.RemoteAddr)
			} else {
				// 检查是否是正常关闭
				status := websocket.CloseStatus(err)
				if status == websocket.StatusNormalClosure || status == websocket.StatusGoingAway {
					utils.LogInfo("WebSocket 正常关闭")
				} else {
					utils.LogError("WebSocket 异常关闭: %v (状态码: %d)", err, status)
				}
			}
			break
		}

		// 只处理文本消息
		if messageType != websocket.MessageText {
			continue
		}

		// 解析消息
		var msg WSMessage
		if err := json.Unmarshal(message, &msg); err != nil {
			utils.LogError("消息解析失败: %v", err)
			continue
		}
		c.Touch()

		if msg.Type == WSMessageTypePing {
			c.TouchPing()
			pong, _ := json.Marshal(WSMessage{Type: WSMessageTypePong})
			_ = c.Send(pong)
			continue
		}

		if msg.Type == WSMessageTypeClientState {
			var state ClientStateBody
			if err := json.Unmarshal(msg.Data, &state); err != nil {
				utils.LogWarn("客户端状态解析失败: %v", err)
				continue
			}
			c.UpdateState(state)
			continue
		}

		// 处理 API 响应（使用工作池防止 Goroutine 泛滥）
		if msg.Type == WSMessageTypeAPIResponse {
			select {
			case msgChan <- msg:
				// Successfully pushed to worker pool
			default:
				utils.LogWarn("API Response queue is full, processing synchronously")
				// Fallback to synchronous processing if queue is full
				var resp APICallResponse
				if err := json.Unmarshal(msg.Data, &resp); err != nil {
					utils.LogError("API 响应解析失败: %v", err)
					continue
				}
				c.hub.handleAPIResponse(resp)
			}
		}

		// 处理任务消息（从前端上报的任务进度、视频、完成等）
		if msg.Type == WSMessageTypeTaskProgress ||
			msg.Type == WSMessageTypeTaskVideo ||
			msg.Type == WSMessageTypeTaskComplete ||
			msg.Type == WSMessageTypeTaskError ||
			msg.Type == "browser_log" {

			var taskMsg TaskMessage
			if err := json.Unmarshal(message, &taskMsg); err != nil {
				utils.LogError("任务消息解析失败: %v", err)
				continue
			}

			// 处理任务消息并广播给其他客户端
			c.hub.HandleTaskMessage(taskMsg)
		}
	}
}

// 与页面 pagehide 中发送的原因对应，普通断连/隐藏/清空 Hub 不能冒充关页成功。
func (c *Client) recordMacPageClose(err error) {
	var closed websocket.CloseError
	if errors.As(err, &closed) && closed.Code == websocket.StatusNormalClosure && closed.Reason == "Mac page closed" {
		c.mu.Lock()
		c.macPageClosed = true
		c.mu.Unlock()
	}
}

// WritePump 向 WebSocket 连接写入消息
func (c *Client) WritePump() {
	defer func() {
		c.Close()
	}()

	for {
		select {
		case <-c.ctx.Done():
			return
		case message, ok := <-c.send:
			if !ok {
				return
			}

			// 解析消息内容用于日志
			var msgPreview string
			var rawMsg map[string]interface{}
			if json.Unmarshal(message, &rawMsg) == nil {
				if typeStr, ok := rawMsg["type"].(string); ok {
					if dataMap, ok := rawMsg["data"].(map[string]interface{}); ok {
						if action, ok := dataMap["action"].(string); ok {
							msgPreview = fmt.Sprintf("type=%s, action=%s", typeStr, action)
						} else {
							msgPreview = fmt.Sprintf("type=%s", typeStr)
						}
					} else {
						msgPreview = fmt.Sprintf("type=%s", typeStr)
					}
				}
			}
			if msgPreview == "" {
				msgPreview = fmt.Sprintf("len=%d", len(message))
			}

			ctx, cancel := context.WithTimeout(c.ctx, 10*time.Second)
			err := c.Conn.Write(ctx, websocket.MessageText, message)
			cancel()

			if err != nil {
				utils.LogError("写入消息失败: %v", err)
				return
			}
		}
	}
}

// Send 发送消息到客户端
func (c *Client) Send(data []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.closed {
		return errors.New("client is closed")
	}

	// 解析消息内容用于日志
	var msgPreview string
	var rawMsg map[string]interface{}
	if json.Unmarshal(data, &rawMsg) == nil {
		if typeStr, ok := rawMsg["type"].(string); ok {
			if dataMap, ok := rawMsg["data"].(map[string]interface{}); ok {
				if action, ok := dataMap["action"].(string); ok {
					msgPreview = fmt.Sprintf("type=%s, action=%s", typeStr, action)
				} else {
					msgPreview = fmt.Sprintf("type=%s", typeStr)
				}
			} else {
				msgPreview = fmt.Sprintf("type=%s", typeStr)
			}
		}
	}
	if msgPreview == "" {
		msgPreview = fmt.Sprintf("len=%d", len(data))
	}

	select {
	case c.send <- data:
		return nil
	default:
		utils.LogWarn("[Client.Send] 发送缓冲区已满, client_id=%s", c.ID)
		return errors.New("send buffer is full")
	}
}

// Close 关闭客户端连接
func (c *Client) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()

	if !c.closed {
		c.closed = true
		c.cancel()
		c.Conn.Close(websocket.StatusNormalClosure, "")
		close(c.send)
	}
}

func (c *Client) pingLoop() {
	ticker := time.NewTicker(50 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-c.ctx.Done():
			return
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(c.ctx, 10*time.Second)
			err := c.Conn.Ping(ctx)
			cancel()

			if err != nil {
				utils.LogError("Ping 失败: %v", err)
				return
			}
			c.lastPing = time.Now()
		}
	}
}

func (c *Client) Touch() {
	c.mu.Lock()
	c.lastSeen = time.Now()
	c.mu.Unlock()
}

func (c *Client) TouchPing() {
	c.mu.Lock()
	now := time.Now()
	c.lastPing = now
	c.lastSeen = now
	c.mu.Unlock()
}

func (c *Client) UpdateState(state ClientStateBody) {
	c.mu.Lock()

	c.pagePath = state.PagePath
	c.href = state.Href
	c.pageInstanceID = state.PageInstanceID
	c.workID = state.WorkID
	c.apiReady = state.APIReady
	c.visible = state.Visible
	if state.Visible {
		c.hiddenSince = time.Time{}
	} else if c.hiddenSince.IsZero() {
		c.hiddenSince = time.Now()
	}
	c.lastSeen = time.Now()
	if state.Timestamp > 0 {
		c.lastPing = time.UnixMilli(state.Timestamp)
	}

	c.methods = make(map[string]bool)
	for k, v := range state.Methods {
		c.methods[k] = v
	}
	c.mu.Unlock()
	if c.hub != nil {
		c.hub.observeMacShare(c, state)
	}
}

func (c *Client) SupportsKey(key string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()

	if !c.apiReady {
		return false
	}

	if len(c.methods) == 0 {
		return false
	}

	switch key {
	case "key:channels:contact_list":
		return c.methods["finderSearch"]
	case "key:channels:feed_list":
		return c.methods["finderUserPage"]
	case "key:channels:feed_profile":
		return c.methods["finderGetCommentDetail"]
	default:
		return true
	}
}

func (c *Client) Status() ClientStatus {
	c.mu.Lock()
	defer c.mu.Unlock()

	methods := make(map[string]bool, len(c.methods))
	for k, v := range c.methods {
		methods[k] = v
	}

	lastSeenAt := ""
	if !c.lastSeen.IsZero() {
		lastSeenAt = c.lastSeen.Format(time.RFC3339)
	}
	lastPingAt := ""
	if !c.lastPing.IsZero() {
		lastPingAt = c.lastPing.Format(time.RFC3339)
	}

	hiddenForMs := int64(0)
	if !c.visible && !c.hiddenSince.IsZero() {
		hiddenForMs = time.Since(c.hiddenSince).Milliseconds()
	}

	return ClientStatus{
		PageInstanceID:  c.pageInstanceID,
		WorkID:          c.workID,
		RemoteAddr:      c.RemoteAddr,
		PagePath:        c.pagePath,
		Href:            c.href,
		APIReady:        c.apiReady,
		Methods:         methods,
		ActiveRequests:  int(atomic.LoadInt32(&c.activeRequests)),
		LastSeenAt:      lastSeenAt,
		LastPingAt:      lastPingAt,
		SupportsSearch:  c.apiReady && methods["finderSearch"],
		SupportsFeed:    c.apiReady && methods["finderUserPage"],
		SupportsProfile: c.apiReady && methods["finderGetCommentDetail"],
		Visible:         c.visible,
		HiddenForMs:     hiddenForMs,
	}
}

// GetActiveRequests 获取活跃请求数
func (c *Client) GetActiveRequests() int {
	return int(atomic.LoadInt32(&c.activeRequests))
}

// IncrementActiveRequests 增加活跃请求数
func (c *Client) IncrementActiveRequests() {
	atomic.AddInt32(&c.activeRequests, 1)
}

// DecrementActiveRequests 减少活跃请求数
func (c *Client) DecrementActiveRequests() {
	for {
		old := atomic.LoadInt32(&c.activeRequests)
		if old <= 0 {
			return
		}
		if atomic.CompareAndSwapInt32(&c.activeRequests, old, old-1) {
			return
		}
	}
}
