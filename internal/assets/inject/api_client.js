/**
 * @file API 客户端 - 通过 WebSocket 与后端通信
 */

// 日志辅助函数 - 使用 fetch 发送到服务端日志
var __api_log = (function() {
  var levels = { 'INF': 0, 'WRN': 1, 'ERR': 2, 'DBG': 3 };
  var currentLevel = 0; // 0=INF, 1=WRN, 2=ERR, 3=DBG

  return function(level, ...args) {
    if (levels[level] < currentLevel) return;
    var prefix = level === 'DBG' ? 'DBG' : level;
    var message = args.map(function(arg) {
      if (typeof arg === 'object' && arg !== null) {
        try { return JSON.stringify(arg); } catch(e) { return String(arg); }
      }
      return String(arg);
    }).join(' ');

    // 输出到控制台（会被日志面板捕获）
    if (level === 'ERR') {
      console.error('[API客户端] ' + message);
    } else if (level === 'WRN') {
      console.warn('[API客户端] ' + message);
    } else {
      console.log('[API客户端] ' + message);
    }

    // 发送到服务端日志 (使用 fetch 而不是依赖全局 __wx_log)
    fetch("/__wx_channels_api/tip", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ msg: prefix + ' ' + message }),
    }).catch(function(err) {
      console.error('[API客户端] 日志发送失败:', err);
    });
  };
})();

console.log('[api_client.js] 加载 API 客户端模块');

// ============================================================
// 评论操作 DOM 选择器配置（V2 版本）
// ============================================================
window.__wx_comment_selectors__ = {
  // 评论行选择器
  commentItemSelectors: [
    'div.comment-item',
    '.comment-list .comment-item',
    '[class*="comment-list"] > [class*="comment"]',
    '.comment-panel .comment-item'
  ],

  // 评论人昵称选择器
  commentUserNameSelector: 'span.comment-user-name',

  // 评论内容选择器
  commentContentSelector: 'div.comment-content',

  // 点赞按钮选择器
  likeButtonSelector: 'div.like-num',

  // 回复按钮容器选择器（需匹配 span 内容为"回复"）
  replyButtonSelectors: ['div.action-item', 'div.click-box'],

  // 回复按钮文本
  replyButtonText: '回复',

  // 回复输入框选择器（placeholder 以"回复 "开头）
  replyInputSelector: 'textarea.weui-textarea',

  // 回复输入框 placeholder 前缀
  replyInputPlaceholderPrefix: '回复 ',

  // 回复发送按钮选择器
  replySendButtonSelector: 'div.weui-btn'
};

window.__wx_api_client = {
  ws: null,
  connected: false,
  connecting: false,
  initialized: false,
  connectToken: 0,
  reconnectTimer: null,
  reconnectDelay: 3000,
  requests: {},
  heartbeatTimer: null,
  lastHeartbeatTime: 0,
  missedHeartbeats: 0,
  apiMethods: {},

  // 初始化
  init: function () {
    if (this.initialized) {
      console.log('[API客户端] 已初始化，跳过重复启动');
      return;
    }
    this.initialized = true;
    this.connect();
    this.setupVisibilityHandler();
    this.setupBeforeUnloadHandler();
  },

  // 设置页面可见性监听
  setupVisibilityHandler: function () {
    var self = this;

    document.addEventListener('visibilitychange', function () {
      if (!document.hidden) {
        // 页面变为可见
        console.log('[API客户端] 📱 页面激活，检查连接状态...');

        if (!self.connected) {
          console.log('[API客户端] 连接已断开，立即重连...');
          // 清除现有的重连定时器
          if (self.reconnectTimer) {
            clearTimeout(self.reconnectTimer);
            self.reconnectTimer = null;
          }
          // 立即重连
          self.connect();
        } else {
          // 连接还在，发送一个心跳测试并同步最新可见性状态
          self.sendHeartbeat();
          self.sendClientState();
        }
      } else {
        // 页面变为隐藏，立即同步隐藏状态
        console.log('[API客户端] 📴 页面进入后台');
        self.sendClientState();
      }
    });

    console.log('[API客户端] ✅ 页面可见性监听已启动');
  },

  // 设置页面关闭前的处理
  setupBeforeUnloadHandler: function () {
    var self = this;

    window.addEventListener('beforeunload', function () {
      // 原生关页期间等 pagehide 再确认；beforeunload 可被取消，不能提前断连或停掉心跳。
      if (self.macClosePending) return;
      // 页面即将关闭，清理资源
      if (self.ws && self.connected) {
        self.ws.close(1000, 'Page unloading');
      }

      if (self.heartbeatTimer) {
        clearInterval(self.heartbeatTimer);
      }

      if (self.reconnectTimer) {
        clearTimeout(self.reconnectTimer);
      }
    });
    window.addEventListener('pageshow', function (event) {
      if (!event.persisted || (!self.macRetired && !self.macClosePending)) return;
      if (self.macClosePending) clearTimeout(self.macClosePending.timer);
      self.macClosePending = null;
      self.macRetired = false;
      window.__sph_page_instance = 'page_' + Date.now() + '_' + Math.random().toString(36).slice(2);
      self.sendClientState();
    });
  },

  // 连接 WebSocket
  connect: function () {
    if (this.connected) {
      return;
    }
    if (this.ws && this.ws.readyState === WebSocket.CONNECTING) {
      console.log('[API客户端] 连接已在进行中，跳过重复 connect');
      return;
    }
    this.connecting = true;
    this.connectToken += 1;
    var token = this.connectToken;

    // Mac 常驻首页在服务重启后可能一直停在旧端口探测中。只回连创建该页的本机服务端口。
    var homePort = window.__sph_mac_home_port;
    if (Number.isInteger(homePort) && homePort > 0 && homePort <= 65535) {
      this.homeAttempts = (this.homeAttempts || 0) + 1;
      if (!this.homeSince) this.homeSince = Date.now();
      this.tryConnect([homePort], 0, token);
      return;
    }

    // 检测代理端口
    // 方法1: 尝试从 /__wx_channels_api 端点获取端口信息
    // 方法2: 使用默认端口 2026
    var wsPort = 2026; // 默认端口

    // 尝试多个可能的端口
    var possiblePorts = [2026, 9527, 8081, 3001];

    // 从 localStorage 获取上次成功的端口
    try {
      var lastPort = localStorage.getItem('__wx_api_ws_port');
      if (lastPort) {
        possiblePorts.unshift(parseInt(lastPort));
      }
    } catch (e) {
      // ignore
    }

    // 尝试连接
    this.tryConnect(possiblePorts, 0, token);
  },

  // 尝试连接到指定端口
  tryConnect: function (ports, index, token) {
    var self = this;

    if (token !== this.connectToken) {
      return;
    }

    if (index >= ports.length) {
      this.connecting = false;
      console.error('[API客户端] 所有端口都连接失败，3秒后重试...');
      this.reconnectTimer = setTimeout(function () {
        self.connect();
      }, this.reconnectDelay);
      return;
    }

    var wsPort = ports[index];
    var wsUrl = 'ws://127.0.0.1:' + wsPort + '/ws/api';
    if (window.__WX_LOCAL_TOKEN__) {
      wsUrl += '?token=' + encodeURIComponent(window.__WX_LOCAL_TOKEN__);
    }

    console.log('[API客户端] 尝试连接:', wsUrl);

    // 标记当前尝试的端口索引
    this.currentPortIndex = index;
    this.currentPorts = ports;

    try {
      var ws = new WebSocket(wsUrl);
      this.ws = ws;

      // 设置连接超时（5秒）
      var connectTimeout = setTimeout(function () {
        if (token !== self.connectToken) return;
        if (!self.connected && self.ws === ws && ws.readyState !== WebSocket.OPEN) {
          console.log('[API客户端] 连接超时，尝试下一个端口...');
          ws.close();
          self.tryConnect(ports, index + 1, token);
        }
      }, 5000);

      ws.onopen = function () {
        if (token !== self.connectToken || self.ws !== ws) {
          try { ws.close(); } catch (e) {}
          return;
        }
        clearTimeout(connectTimeout);
        self.connected = true;
        self.connecting = false;
        console.log('[API客户端] ✅ 已连接到后端: ws://127.0.0.1:' + wsPort + '/ws/api');

        // 保存成功的端口
        try {
          localStorage.setItem('__wx_api_ws_port', wsPort);
        } catch (e) {
          // ignore
        }

        // 清除重连定时器
        if (self.reconnectTimer) {
          clearTimeout(self.reconnectTimer);
          self.reconnectTimer = null;
        }

        // 启动心跳
        self.startHeartbeat();
        self.sendClientState();
        if (self.homeAttempts) {
          // if (window.__sph_perf_log) window.__sph_perf_log('home_ws_ready', {
          //   attempts: self.homeAttempts, elapsed_ms: Date.now() - self.homeSince, port: wsPort
          // });
          self.homeAttempts = 0;
          self.homeSince = 0;
        }
      };

      ws.onmessage = function (event) {
        // 最先打印，确保能看到所有消息（放在 return 检查之前）
        try {
          var preview = typeof event.data === 'string' ? event.data.substring(0, 300) : '[非字符串]';
          console.log('[API客户端] ★★★ 收到原始数据:', preview);
          console.log('[API客户端] token check: connectToken=%s, self.ws=%s, ws=%s, match=%s',
            self.connectToken, self.ws ? 'exists' : 'null', ws ? 'exists' : 'null',
            (token === self.connectToken && self.ws === ws) ? 'PASS' : 'FAIL');
        } catch(e) {
          console.log('[API客户端] ★★★ 收到原始数据: [解析失败]');
        }
        if (token !== self.connectToken || self.ws !== ws) {
          console.warn('[API客户端] token 检查失败，跳过处理');
          return;
        }
        try {
          var msg = JSON.parse(event.data);
          self.handleMessage(msg);
        } catch (err) {
          console.error('[API客户端] 解析消息失败:', err);
        }
      };

      ws.onerror = function (error) {
        if (token !== self.connectToken || self.ws !== ws) return;
        clearTimeout(connectTimeout);
        console.error('[API客户端] ❌ WebSocket 错误:', error);
        // 如果还没有连接成功，尝试下一个端口
        if (!self.connected) {
          self.tryConnect(ports, index + 1, token);
        }
      };

      ws.onclose = function (event) {
        if (token !== self.connectToken || self.ws !== ws) return;
        clearTimeout(connectTimeout);
        console.log('[API客户端] 🔌 连接关闭:', event.code, event.reason);

        // 停止心跳
        self.stopHeartbeat();
        self.connecting = false;

        if (self.connected) {
          // 之前连接成功过，现在断开了，需要重连
          self.connected = false;
          console.log('[API客户端] 连接已关闭，3秒后重连...');

          // 自动重连（使用之前成功的端口）
          self.reconnectTimer = setTimeout(function () {
            self.connect();
          }, self.reconnectDelay);
        } else {
          // 连接从未成功，尝试下一个端口
          self.tryConnect(ports, index + 1, token);
        }
      };
    } catch (err) {
      this.connecting = false;
      console.error('[API客户端] ❌ 连接失败:', err);
      // 尝试下一个端口
      this.tryConnect(ports, index + 1, token);
    }
  },

  // 处理消息
  handleMessage: function (msg) {
    console.log('[API客户端] 收到 WebSocket 消息:', JSON.stringify(msg));

    if (msg.type === 'api_call') {
      this.handleAPICall(msg.data);
    } else if (msg.type === 'cmd') {
      console.log('[API客户端] 收到 cmd 指令, data:', JSON.stringify(msg.data));
      this.handleCommand(msg.data);
    } else if (msg.type === 'pong') {
      this.lastHeartbeatTime = Date.now();
    } else if (msg.type === 'ping') {
      // 收到 Hub 的主动探测，回复 pong
      this.ws.send(JSON.stringify({ type: 'pong' }));
      this.lastHeartbeatTime = Date.now();
      console.log('[API客户端] 💓 收到 Hub ping，已回复 pong');
    } else if (msg.type === 'task_progress' || msg.type === 'task_complete') {
      if (window.__wx_channels_search_task_collector) {
        window.__wx_channels_search_task_collector._onBackendMessage(msg);
      }
    } else {
      console.warn('[API客户端] 未知消息类型:', msg.type);
    }
  },

  commentPageInstance: function () {
    if (!window.__sph_page_instance) window.__sph_page_instance = 'page_' + Date.now() + '_' + Math.random().toString(36).slice(2);
    return window.__sph_page_instance;
  },

  sameTargetUrl: function (expected, actual) {
    if (!expected || !actual) return true;
    try {
      var a = new URL(expected, window.location.origin);
      var b = new URL(actual, window.location.origin);
      if (a.host === 'channels.weixin.qq.com' && b.host === 'channels.weixin.qq.com' && a.pathname && b.pathname && a.pathname !== b.pathname) {
        if (!(a.pathname === '/web/pages/s' && b.pathname === '/pages/s') && !(a.pathname === '/pages/s' && b.pathname === '/web/pages/s')) return false;
      }
      var keys = ['objectId', 'feedId', 'oid', 'encryptedId', 'finderfeedid', 'id', 'username', 'finderUsername', 'q'];
      var known = false, matched = false;
      for (var i = 0; i < keys.length; i++) {
        var k = keys[i];
        var v1 = a.searchParams.get(k);
        if (v1) {
          known = true;
          var v2 = b.searchParams.get(k);
          if (v2) {
            if (v1 !== v2) return false;
            matched = true;
          }
        }
      }
      if (known) return matched;
      return a.host !== 'channels.weixin.qq.com' || a.href === b.href;
    } catch (_) {
      return expected === actual;
    }
  },

  collectClientState: function () {
    var methods = {};
    if (window.WXU) {
      methods.finderGetCommentDetail = !!(window.WXU.API && typeof window.WXU.API.finderGetCommentDetail === 'function');
      methods.finderUserPage = !!(window.WXU.API && typeof window.WXU.API.finderUserPage === 'function');
      methods.finderSearch = !!(window.WXU.API2 && typeof window.WXU.API2.finderSearch === 'function');
      methods.finderGetInteractionedFeedList = !!(window.WXU.API4 && typeof window.WXU.API4.finderGetInteractionedFeedList === 'function');
    }
    this.apiMethods = methods;
    return {
      page_instance_id: this.commentPageInstance(),
      work_id: this.currentWorkId(),
      pagePath: window.location.pathname,
      href: window.location.href,
      apiReady: !this.macRetired && !this.macClosePending && !!(methods.finderGetCommentDetail || methods.finderUserPage || methods.finderSearch || methods.finderGetInteractionedFeedList),
      methods: methods,
      timestamp: Date.now(),
      userAgent: navigator.userAgent,
      visible: !document.hidden
    };
  },

  sendClientState: function () {
    if (!this.connected || !this.ws || this.ws.readyState !== WebSocket.OPEN) {
      return;
    }
    try {
      this.ws.send(JSON.stringify({
        type: 'client_state',
        data: this.collectClientState()
      }));
    } catch (err) {
      console.error('[API客户端] 发送客户端状态失败:', err);
    }
  },

  // 处理指令
  handleCommand: async function (data) {
    console.log('[API客户端] ========== 处理指令 ==========');
    console.log('[API客户端] 收到指令:', JSON.stringify(data));
    console.log('[API客户端] window.__wx_channels_search_task_collector:', !!window.__wx_channels_search_task_collector);

    try {
      if (data.action === 'start_comment_collection') {
        this.startCommentSnapshot(data.payload || data);
      }

      // 【open_comment_panel】打开评论区面板
      if (data.action === 'open_comment_panel') {
        console.log('[API客户端] 执行打开评论区面板指令...');
        if (typeof window.__try_open_feed_comment_panel === 'function') {
          window.__try_open_feed_comment_panel();
        }
      }

      // 【dump_pinia_store】触发 Pinia Store 快照采集
      if (data.action === 'dump_pinia_store') {
        var taskData = data.payload || data;
        var snapshotTaskId = taskData.task_id || '';
        console.log('[API客户端] 执行 dump_pinia_store 指令, task_id=' + snapshotTaskId + '...');
        // 设置全局任务ID，dumpAllPiniaStores 会读取并上报
        window.__snapshotTaskId = snapshotTaskId;
        if (typeof window.dumpAllPiniaStores === 'function') {
          window.dumpAllPiniaStores().then(function(path) {
            console.log('[API客户端] dump_pinia_store 完成, task_id=' + snapshotTaskId + ', path=' + path);
          }).catch(function(err) {
            console.error('[API客户端] dump_pinia_store 异常:', err);
          });
        }
      }

      // 精准作品匹配：评论采集 + 边滚动边过滤
      if (data.action === 'finderGetVideoComments') {
        var taskData = data.payload || data;
        console.log('[API客户端] ★★★ 收到 finderGetVideoComments 指令:', JSON.stringify(taskData).substring(0, 200));

        if (typeof window.__sph_get_video_comments !== 'function') {
          console.error('[API客户端] __sph_get_video_comments 函数未就绪');
          if (window.__wx_api_client && window.__wx_api_client.connected) {
            window.__wx_api_client.ws.send(JSON.stringify({
              type: 'task_complete',
              data: {
                task_id: taskData.task_id,
                success: false,
                errMsg: '__sph_get_video_comments 函数未就绪',
                users: [],
                total: 0
              }
            }));
          }
          return;
        }

        window.__sph_get_video_comments({
          target_num: taskData.target_num || 0,
          trigger_words: taskData.trigger_words || [],
          ip_filter: taskData.ip_filter || '',
          time_filter: taskData.time_filter || {},
          block_words: taskData.block_words || [],
          dedup_usernames: taskData.dedup_usernames || [],
          timeout: taskData.timeout || 120,
          task_id: taskData.task_id || '',

          on_progress: function(progress) {
            console.log('[API客户端] ★★★ 采集进度:', progress);
            if (window.__wx_api_client && window.__wx_api_client.connected) {
              window.__wx_api_client.ws.send(JSON.stringify({
                type: 'task_progress',
                data: {
                  task_id: taskData.task_id,
                  comment_count: progress.comment_count,
                  user_count: progress.user_count,
                  target_num: progress.target_num,
                  percent: progress.percent
                }
              }));
            }
            // 同时通过 HTTP 回调通知 Go Hub（供 Node.js hubClient 轮询）
            window.__wx_api_client.sendMatchingProgress(taskData.task_id, progress);
          },

          on_complete: function(result) {
            console.log('[API客户端] ★★★ 采集完成:', result);
            if (window.__wx_api_client && window.__wx_api_client.connected) {
              window.__wx_api_client.ws.send(JSON.stringify({
                type: 'task_complete',
                data: {
                  task_id: taskData.task_id,
                  success: true,
                  reason: result.reason,
                  users: result.users,
                  total: result.total,
                  target_num: result.target_num,
                  comment_count: result.comment_count || 0
                }
              }));
            }
          }
        });
        return;
      }

      // 无状态获取评论：每次调用读取当前评论+触发一次滚动
      if (data.action === 'fetch_video_comments') {
        console.log('[API客户端] ★★★ 收到 fetch_video_comments 指令');

        if (typeof window.__sph_fetch_video_comments !== 'function') {
          console.error('[API客户端] __sph_fetch_video_comments 函数未就绪');
          // 通过 HTTP 回调通知失败
          window.__wx_api_client.sendFetchCommentsCallback(data.task_id || '', {
            success: false,
            message: '__sph_fetch_video_comments 函数未就绪',
            result: null
          });
          return;
        }

        try {
          var result = await window.__sph_fetch_video_comments({ task_id: data.task_id || '' });

          // 通过 HTTP 回调把结果写入 Go 缓存（Node.js 轮询获取）
          window.__wx_api_client.sendFetchCommentsCallback(data.task_id || '', {
            success: !result._error,
            message: result._error || 'ok',
            result: result
          });
        } catch (err) {
          console.error('[API客户端] fetch_video_comments 执行异常:', err);
          window.__wx_api_client.sendFetchCommentsCallback(data.task_id || '', {
            success: false,
            message: err.message,
            result: null
          });
        }
        return;
      }

      if (data.action === 'watch_video') {
        // 监听视频（不滚动），等待开始滚动指令
        var taskData = data.payload || data;
        console.log('[API客户端] ★★★ 收到 watch_video 指令:', taskData);

        if (typeof window.__wx_channels_search_task_collector === 'object') {
          console.log('[API客户端] ★★★ 调用 watchVideo, taskId:', taskData.task_id);
          window.__wx_channels_search_task_collector.watchVideo(taskData);
          console.log('[API客户端] ★★★ watchVideo 调用完成');
        } else {
          console.error('[API客户端] 搜索任务采集器未就绪, __wx_channels_search_task_collector:', typeof window.__wx_channels_search_task_collector);
        }
      }

      if (data.action === 'start_scroll') {
        // 开始滚动
        var taskData = data.payload || data;
        console.log('[API客户端] ★★★ 收到 start_scroll 指令:', taskData);

        if (typeof window.__wx_channels_search_task_collector === 'object') {
          console.log('[API客户端] ★★★ 调用 startScroll, taskId:', taskData.task_id);
          window.__wx_channels_search_task_collector.startScroll(taskData.task_id);
          console.log('[API客户端] ★★★ startScroll 调用完成');
        } else {
          console.error('[API客户端] 搜索任务采集器未就绪, __wx_channels_search_task_collector:', typeof window.__wx_channels_search_task_collector);
        }
      }

      if (data.action === 'pause_scroll') {
        // 暂停滚动
        var taskData = data.payload || data;
        console.log('[API客户端] 暂停滚动:', taskData);

        if (typeof window.__wx_channels_search_task_collector === 'object') {
          window.__wx_channels_search_task_collector.pauseScroll(taskData.task_id);
        } else {
          console.warn('[API客户端] 搜索任务采集器未就绪');
        }
      }

      if (data.action === 'resume_scroll') {
        // 恢复滚动
        var taskData = data.payload || data;
        console.log('[API客户端] 恢复滚动:', taskData);

        if (typeof window.__wx_channels_search_task_collector === 'object') {
          window.__wx_channels_search_task_collector.resumeScroll(taskData.task_id);
        } else {
          console.warn('[API客户端] 搜索任务采集器未就绪');
        }
      }

      if (data.action === 'stop_search_task') {
        // 停止搜索关键词视频采集任务
        var taskData = data.payload || data;
        console.log('[API客户端] 停止搜索任务:', taskData);

        if (typeof window.__wx_channels_search_task_collector === 'object') {
          window.__wx_channels_search_task_collector.stopTask(taskData.task_id);
        } else {
          console.warn('[API客户端] 搜索任务采集器未就绪');
        }
      }

      // 【cancel_comment_collection】取消评论采集任务
      if (data.action === 'cancel_comment_collection') {
        var cancelData = data.payload || data;
        var active = window.__sph_snapshot;
        if (active && (active.taskId === cancelData.task_id || active.taskId.indexOf(cancelData.task_id) === 0)) this.stopCommentSnapshot(active.taskId);
      }

      // DOM 操作指令
      if (data.action === 'dom_action') {
        console.log('[API客户端] 收到 DOM 操作指令:', data);
        this.handleDomAction(data).then(function(result) {
          console.log('[API客户端] DOM 操作结果:', result);
        }).catch(function(err) {
          console.error('[API客户端] DOM 操作失败:', err);
        });
      }
    } catch (err) {
      console.error('[API客户端] 处理指令异常:', err);
    }
  },

  // 处理 DOM 操作
  handleDomAction: async function(data) {
    var self = this;
    var action = data.action;
    var selector = data.selector;
    var content = data.content;
    var index = data.index || 0;

    // 内部函数：去除所有空白字符（空格、换行、制表符等）
    function _normalizeText(text) {
      if (!text) return '';
      return text.replace(/[\s\n\r\t]+/g, '').trim();
    }

    console.log('[API客户端] 执行 DOM 操作:', action, '选择器:', selector);

    try {
      var result = { success: false, action: action };

      // 等待页面稳定
      await new Promise(function(resolve) { setTimeout(resolve, 1000); });

      // 通过 preload 脚本的 DOM 操作方法执行
      if (window.__wx_dom_operator__ && typeof window.__wx_dom_operator__.execute === 'function') {
        var opResult = await window.__wx_dom_operator__.execute(action, selector, content, index);
        result = { ...result, ...opResult };
      } else {
        console.warn('[API客户端] __wx_dom_operator__ 未就绪，尝试直接执行');

        // 备用方案：直接通过 window.api 执行
        if (window.api && window.api.dom) {
          var apiResult = await window.api.dom.execute(action, selector, content, index);
          result = { ...result, ...apiResult };
        } else {
          result.message = 'DOM 操作接口未就绪';
          console.error('[API客户端] DOM 操作接口不可用');
        }
      }

      console.log('[API客户端] DOM 操作完成:', result);
      return result;
    } catch (err) {
      console.error('[API客户端] DOM 操作异常:', err);
      return { success: false, action: action, error: err.message };
    }
  },

  // 手动打开链接独立于任务导航，只确认接收指令，不表示目标页已加载完成。
  openManualLink: function (id, body) {
    this.sendResponse(id, { success: true, message: '正在打开链接' });
    setTimeout(function () {
      window.__wx_cached_cards = null;
      window.__wx_current_feed = null;
      window.location.href = body.url;
    }, 100);
  },

  // Mac 专用打开链接方法：通过 WeixinJSBridge.invoke('openUrlWithExtraWebview') 由微信原生带登录态打开目标 URL。
  openMacLink: function (id, body) {
    var self = this;
    function canOpen() {
      if (!document.hidden) return true;
      // LiteApp 首页可作为后台原生桥，但不能复用隐藏作品或个人页。
      try {
        var entry = new URL(window.location.href);
        return !self.currentWorkId() &&
          ((entry.hostname === 'channels.weixin.qq.com' && entry.pathname === '/web/pages/home') ||
           (entry.hostname === 'liteapp.weixin.qq.com' && /^\/a\/finder\/[^/]+\/pages\/lite\/home$/.test(entry.pathname)));
      } catch (_) { return false; }
    }
    if (this.macRetired || this.macClosePending || !canOpen()) {
      this.sendResponse(id, { success: false, message: '开窗入口不可用或已进入后台' }); return;
    }
    if (body && body.page_instance_id && body.page_instance_id !== this.commentPageInstance()) {
      this.sendResponse(id, { success: false, message: '开窗入口实例已变化' }); return;
    }
    var targetUrl = (body && typeof body.url === 'string') ? body.url.trim() : '';
    if (!targetUrl) {
      this.sendResponse(id, { success: false, message: '缺少目标链接参数 url' });
      return;
    }
    this.sendResponse(id, { success: true, message: '正在打开链接' });
    var sourceInstance = this.commentPageInstance();
    var sourceUrl = window.location.href;
    var sourceWork = this.currentWorkId();
    function isCurrent() {
      return canOpen() && !self.macRetired && !self.macClosePending && self.commentPageInstance() === sourceInstance &&
        window.location.href === sourceUrl && self.currentWorkId() === sourceWork;
    }
    setTimeout(function () {
      if (!isCurrent()) return;
      window.__wx_cached_cards = null;
      window.__wx_current_feed = null;
      function log(stage, detail) {
        // try { if (window.__sph_perf_log) window.__sph_perf_log(stage, { request_id: id, detail: detail || '' }); } catch (_) {}
      }
      var fellBack = false;
      function fallback(reason) {
        if (fellBack || !isCurrent()) return;
        fellBack = true;
        if (document.hidden) { log('mac_open_failed', reason); return; }
        log('mac_open_fallback', reason);
        window.location.href = targetUrl;
      }
      try {
        if (window.WeixinJSBridge && typeof window.WeixinJSBridge.invoke === 'function') {
          log('mac_open_requested');
          window.WeixinJSBridge.invoke('openUrlWithExtraWebview', { url: targetUrl }, function (result) {
            var status = result && (result.err_msg || result.errMsg) || '';
            log('mac_open_result', status);
            if (/fail|cancel|denied|not support/i.test(status)) fallback(status);
          });
          return;
        }
      } catch (e) {
        // log('mac_open_exception', String(e));
      }
      fallback('原生开窗接口不可用');
    }, 100);
  },

  // 回执只表示接收。真正离页才退休；调用未生效时恢复原页，不能永久停用仍存活的页面。
  closeMacCurrent: function (id) {
    var self = this;
    if (this.macClosePending || this.macRetired) {
      this.sendResponse(id, { success: false, message: '当前页面正在关闭或已经退出' });
      return;
    }
    var attempt = { instance: this.commentPageInstance(), href: window.location.href, work: this.currentWorkId(), timer: null };
    this.macClosePending = attempt;
    function log(stage, detail) {
      // try { if (window.__sph_perf_log) window.__sph_perf_log(stage, { request_id: id, detail: detail || '' }); } catch (_) {}
    }
    function current() {
      return self.macClosePending === attempt && self.commentPageInstance() === attempt.instance &&
        window.location.href === attempt.href && self.currentWorkId() === attempt.work;
    }
    function restore(reason) {
      if (self.macClosePending !== attempt) return;
      clearTimeout(attempt.timer);
      window.removeEventListener('pagehide', onPageHide);
      self.macClosePending = null;
      self.macRetired = false;
      log('mac_close_not_confirmed', reason);
      self.sendClientState();
    }
    function onPageHide() {
      if (self.macClosePending !== attempt) return;
      clearTimeout(attempt.timer);
      window.removeEventListener('pagehide', onPageHide);
      self.macClosePending = null;
      self.macRetired = true;
      log('mac_close_page_left');
      // pagehide 才是实际离页；不把可能被取消的 beforeunload 当作确认。
      if (self.ws && self.connected) self.ws.close(1000, 'Mac page closed');
    }
    window.addEventListener('pagehide', onPageHide);
    this.sendClientState();
    // 微信错误页可能拒绝 closeWindow 且忽略 window.close。只替换该错误文档，
    // 不用后退或新开窗口。入口若重新接入，由现有逐页清理流程继续处理。
    var isErrorPage = !attempt.work && /^https:\/\/channels\.weixin\.qq\.com\/web\/pages\/error\/?(?:[?#]|$)/.test(attempt.href);
    this.sendResponse(id, { success: true, accepted: true, errorFallback: isErrorPage, message: '正在关闭当前页面，等待退出确认' });
    function notConfirmed() { restore('原生关页未确认，恢复当前页面'); }
    function leaveErrorPage() {
      if (!current()) { restore('关页期间页面身份已变化'); return; }
      clearTimeout(attempt.timer);
      attempt.replacing = true;
      // 只认 pagehide，替换被取消时仍须恢复原页。留出服务端 3.2 秒的重连观察期。
      attempt.timer = setTimeout(notConfirmed, 1000);
      try {
        log('mac_close_error_replace');
        window.location.replace('https://channels.weixin.qq.com/web/pages/feed?skipLiteApp=1');
      } catch (_) {
        restore('错误页无法退出');
      }
    }
    attempt.timer = isErrorPage ? setTimeout(leaveErrorPage, 500) : setTimeout(notConfirmed, 1500);
    var paths = [
      function (reply) {
        if (!window.lite || !window.lite.jsapi || typeof window.lite.jsapi.invoke !== 'function') return false;
        return window.lite.jsapi.invoke('closeWindow', { animated: false }, reply);
      },
      function (reply) {
        if (!window.WeixinJSBridge || typeof window.WeixinJSBridge.invoke !== 'function') return false;
        return window.WeixinJSBridge.invoke('closeWindow', {}, reply);
      },
      function () { window.close(); }
    ];
    function invoke(index) {
      if (!current()) { restore('关页期间页面身份已变化'); return; }
      if (index >= paths.length) {
        if (isErrorPage) leaveErrorPage();
        else restore('所有正常关页接口均不可用');
        return;
      }
      var advanced = false;
      function next(reason) {
        if (advanced || attempt.replacing || !current()) return;
        advanced = true;
        log('mac_close_path_failed', reason);
        invoke(index + 1);
      }
      function reply(result) {
        if (!current()) return;
        var status = result && (result.err_msg || result.errMsg) || '';
        var code = result && (result.errCode !== undefined ? result.errCode : result.err_code);
        if (/fail|cancel|denied|not support/i.test(status) || (code !== undefined && code !== 0 && code !== '0')) {
          next(status || String(code));
        }
      }
      try {
        var result = paths[index](reply);
        if (result === false) next('原生接口不可用');
        else if (result && typeof result.then === 'function') result.then(reply, function (error) { next(String(error)); });
      } catch (error) { next(String(error)); }
      // 没有回调或回调成功时不连关下一个视图，等待 pagehide；超时恢复，不猜测关闭成功。
    }
    setTimeout(function () { invoke(0); }, 50);
  },

  // Snapshot state is captured by task, never inferred from mutable global IDs or log text.
  startCommentSnapshot: function (body) {
    var taskId = body.task_id || '';
    var history = window.__sph_snapshot_tasks || (window.__sph_snapshot_tasks = new Map());
    var current = history.get(taskId) || window.__sph_snapshot;
    if (current && current.taskId === taskId) {
      if (current.collectionId !== (body.collection_id || '') || current.pageInstanceId !== this.commentPageInstance()) return { success:false, message:'快照归属不一致' };
      if (current.result) this.sendSnapshotStatus(current, current.result);
      return { success:true, stopped:current.stopped };
    }
    if (current && !current.stopped) return { success:false, message:'上一快照尚未停止' };
    var task = { taskId:taskId, collectionId:body.collection_id || '', pageInstanceId:this.commentPageInstance(), url:window.location.href, workId:String((window.__wx_channels_store__ && window.__wx_channels_store__.profile && window.__wx_channels_store__.profile.id) || ''), stopped:false, finished:false, timers:[] };
    // 同一作品的初始化重试共用十分钟预算，不因更换快照编号重新计时。
    task.deadline = current && current.collectionId === task.collectionId &&
      current.pageInstanceId === task.pageInstanceId && current.url === task.url &&
      typeof current.deadline === 'number' ? current.deadline : Date.now() + 600000;
    window.__sph_snapshot = task;
    history.set(taskId, task);
    if (history.size > 16) history.delete(history.keys().next().value);
    window.__snapshotTaskId = taskId;
    var self = this;
    task.finish = function (reason, complete) {
      if (task.finished) return;
      task.finished = true; task.stopped = true;
      if (typeof window.__stop_feed_comment_collection === 'function') window.__stop_feed_comment_collection();
      task.timers.forEach(function(timer) { clearInterval(timer); clearTimeout(timer); }); task.timers = [];
      if (reason === 'cancelled' || reason === 'initialization_failed' || reason === 'page_changed') {
        task.result = { done:true, success:false, stopped:true, complete:false, stop_reason:reason, message:reason };
        self.sendSnapshotStatus(task, task.result); return;
      }
      if (typeof window.dumpAllPiniaStores !== 'function') {
        task.result = { done:true, success:false, stopped:true, complete:false, stop_reason:'save_failed', message:'快照函数未就绪' };
        self.sendSnapshotStatus(task, task.result); return;
      }
      try {
        Promise.resolve(window.dumpAllPiniaStores({ task:task, reason:reason, complete:!!complete })).catch(function(error) {
          self.sendSnapshotStatus(task, { done:true, success:false, stopped:true, complete:false, stop_reason:'save_failed', message:error.message });
        });
      } catch (error) {
        self.sendSnapshotStatus(task, { done:true, success:false, stopped:true, complete:false, stop_reason:'save_failed', message:error.message });
      }
    };
    try {
    if (typeof window.__start_feed_comment_collection_with_open_panel === 'function') {
      window.__start_feed_comment_collection_with_open_panel(task);
    } else if (typeof window.__wx_channels_start_comment_collection === 'function') {
      window.__wx_channels_start_comment_collection(task);
    } else { task.finish('initialization_failed', false); }
    } catch (error) { task.finish('initialization_failed', false); }
    return { success:true };
  },

  // 只读取现有采集循环已加载的 Store，不触发滚动、加载更多或切换页面。
  readCommentSnapshot: function (body) {
    var task = window.__sph_snapshot;
    if (!task || !body.task_id || !body.collection_id || task.collectionId !== body.collection_id) {
      return { success:false, message:'评论增量读取的任务归属不匹配或请求编号缺失' };
    }
    if (task.pageInstanceId !== this.commentPageInstance() || task.url !== window.location.href ||
        (body.page_instance_id && body.page_instance_id !== task.pageInstanceId) ||
        (body.url && body.url !== task.url)) {
      return { success:false, message:'评论增量读取的页面实例已变化' };
    }
    var profile = window.__wx_channels_store__ && window.__wx_channels_store__.profile;
    if (task.workId && String((profile && profile.id) || '') !== task.workId) {
      return { success:false, message:'评论增量读取的作品身份已变化' };
    }
    try {
      if (typeof window.__sph_findFlowCommentListInStores !== 'function') {
        return { success:false, message:'评论 Store 读取函数尚未就绪' };
      }
      var found = window.__sph_findFlowCommentListInStores();
      var flow = found && found.flowCommentList;
      var feed = (flow && flow.feed) || {};
      if (task.workId && flow && String(feed.id || '') !== task.workId) {
        return { success:false, message:'评论 Store 不属于当前作品' };
      }
      // 校验归属后才能重放；缓存与去重状态均随快照任务隔离。
      if (task.readRequests && task.readRequests.has(body.task_id)) return task.readRequests.get(body.task_id);
      var items = flow && ((flow.dataList && flow.dataList.items) || flow.items);
      if (flow && !Array.isArray(items)) return { success:false, message:'评论 Store 数据格式不兼容' };
      var seen = task.readSeen || new Set();
      var batchKeys = new Set();
      var rawItems = [];
      function append(raw, level, parentId) {
        if (!raw) return;
        var author = raw.authorContact || {};
        var identity = raw.commentId || [raw.username || author.username || '', raw.createtime || '', raw.content || ''];
        var key = JSON.stringify([level, parentId, identity]);
        if (seen.has(key) || batchKeys.has(key)) return;
        var copy = Object.assign({}, raw, { level:level, parentCommentId:parentId });
        delete copy.levelTwoComment;
        rawItems.push(copy);
        batchKeys.add(key);
      }
      (items || []).forEach(function(item) {
        if (!item) return;
        append(item, 'level1', '');
        if (Array.isArray(item.levelTwoComment)) item.levelTwoComment.forEach(function(reply) {
          append(reply, 'level2', String(item.commentId || ''));
        });
      });
      var desc = feed.objectDesc || {};
      // 深拷贝冻结本批数据；丢失响应后重放同一编号，不被后续 Store 更新污染。
      var result = JSON.parse(JSON.stringify({ success:true, raw_items:rawItems, video_info:{
        title:desc.description || '', author_name:(feed.contact && feed.contact.nickname) || '',
        topics:Array.isArray(desc.topicList) ? desc.topicList.map(function(topic) { return topic.topicName; }).join(' ') : ''
      } }));
      if (!task.readRequests) task.readRequests = new Map();
      task.readRequests.set(body.task_id, result);
      batchKeys.forEach(function(key) { seen.add(key); });
      task.readSeen = seen;
      return result;
    } catch (error) {
      return { success:false, message:'评论增量读取失败：' + (error.message || String(error)) };
    }
  },

  stopCommentSnapshot: function (taskId) {
    var task = (window.__sph_snapshot_tasks && window.__sph_snapshot_tasks.get(taskId)) || window.__sph_snapshot;
    if (!task || task.taskId !== taskId) return { success:false, stopped:false, message:'快照编号不匹配' };
    if (!task.finished) task.finish('cancelled', false);
    else if (!task.result) this.sendSnapshotStatus(task, { done:true, success:false, stopped:true, complete:false, stop_reason:'cancelled', message:'采集已停止' });
    // Saving may still be in flight, but its callback retains this task's immutable identity.
    return { success:true, stopped:task.stopped };
  },

  sendSnapshotStatus: function (task, result) {
    if (task.result && task.result.done) result = task.result;
    task.result = result;
    return fetch('/__wx_channels_api/comment_snapshot_callback', {
      method:'POST', headers:{ 'Content-Type':'application/json' },
      body:JSON.stringify(Object.assign({}, result, { task_id:task.taskId, collection_id:task.collectionId, page_instance_id:task.pageInstanceId, url:task.url }))
    }).catch(function() {});
  },

  // 作品 Store 可能晚于页面注册；只从当前播放区域取 DOM ID，绝不从主页列表推断。
  currentWorkId: function() {
    var path = window.location.pathname;
    var isLiteFeed = window.location.hostname === 'liteapp.weixin.qq.com' &&
      /^\/a\/finder\/[^/]+\/pages\/lite\/feed\/?$/.test(path);
    if (!isLiteFeed && !/^\/web\/pages\/(feed|home)\/?$/.test(path)) return '';
    var scope = this.getPlaybackScope();
    var feed = scope && scope.querySelector('[id^="flow-feed-"]');
    if (feed) return feed.id.replace(/^flow-feed-/, '');
    // LiteApp 的 Store 可能预取其他作品；只接受当前播放区域的 DOM 身份。
    if (isLiteFeed) return '';
    return String((window.__wx_channels_store__ && window.__wx_channels_store__.profile && window.__wx_channels_store__.profile.id) || '');
  },

  // 可在异步等待后重复调用，避免 SPA 在同一文档内切换到其他作者/作品。
  domIdentityFailure: function(body) {
    if (!body || body.collection_id || body.action === 'open_profile') return null;
    var reason = '', message = '';
    if (body.page_instance_id && body.page_instance_id !== this.commentPageInstance()) {
      reason = 'page_changed'; message = '页面实例已变化';
    } else if (body.url && !this.sameTargetUrl(body.url, window.location.href)) {
      reason = 'url_changed'; message = '目标页面已变化';
    } else if (body.work_id) {
      var work = this.currentWorkId();
      if (body.work_id !== work) {
        reason = 'work_mismatch'; message = '作品身份已变化或尚未就绪';
      }
    }
    return reason ? { success: false, retryable: false, reason: reason, message: message } : null;
  },

  // 处理 API 调用请求
  handleAPICall: async function (data) {
    var id = data.id;
    var key = data.key;
    var body = data.body;

    // 内部函数：去除所有空白字符（空格、换行、制表符等）
    function _normalizeText(text) {
      if (!text) return '';
      return text.replace(/[\s\n\r\t]+/g, '').trim();
    }

    // 响应函数
    var self = this;
    var receivedAt = Date.now();
    var perfAction = key === 'key:channels:dom_action' && body ? body.action : '';
    function perfLog(kind, extra) {
      try {
        if (perfAction && window.__sph_perf_log) window.__sph_perf_log(kind, Object.assign({ request_id: id, action: perfAction, task_id: body.task_id || '', collection_id: body.collection_id || '' }, extra));
      } catch (_) {}
    }
    perfLog('api_received', {});
    function resp(responseData) {
      perfLog('api_response', { elapsed_ms: Date.now() - receivedAt });
      // 作品 DOM 通常晚于连接出现。状态与回执走同一 WS，Go 会先更新身份再交付结果。
      if (perfAction) self.sendClientState();
      self.sendResponse(id, responseData);
    }

    try {
      // 关闭中的 Mac 页面即使重新连接，也不能再次参与任务或开窗。
      if ((this.macRetired || this.macClosePending) && (!body || body.action !== 'close_mac_current')) {
        resp({ success: false, message: '旧作品页正在关闭或已退出，请稍后重试' }); return;
      }
      if (key === 'key:channels:dom_action' && body.collection_id) {
        if (body.page_instance_id && body.page_instance_id !== this.commentPageInstance()) {
          resp({ success:false, message:'页面实例已变化' }); return;
        }
        if (body.action.indexOf('stop_comment_') !== 0 && body.url && body.url !== window.location.href) {
          resp({ success:false, message:'作品页面已变化' }); return;
        }
        if (body.action.indexOf('stop_comment_') !== 0) {
          var runtimeWork = String((window.__wx_channels_store__ && window.__wx_channels_store__.profile && window.__wx_channels_store__.profile.id) || '');
          var collections = window.__sph_comment_collections || (window.__sph_comment_collections = new Map());
          var knownWork = collections.get(body.collection_id) || '';
          if ((body.work_id && body.work_id !== runtimeWork) || (knownWork && runtimeWork !== knownWork)) {
            resp({ success:false, message:'作品身份已变化' }); return;
          }
          if (runtimeWork) collections.set(body.collection_id, runtimeWork);
        }
        if (body.action === 'start_comment_snapshot') {
          resp(this.startCommentSnapshot(body)); return;
        }
        if (body.action === 'read_comment_snapshot') {
          resp(this.readCommentSnapshot(body)); return;
        }
        if (body.action === 'stop_comment_snapshot') {
          resp(this.stopCommentSnapshot(body.task_id)); return;
        }
        if (body.action === 'stop_comment_fetch') {
          if (!window.__sph_cancelled_collections) window.__sph_cancelled_collections = new Set();
          window.__sph_cancelled_collections.add(body.collection_id);
          if (typeof window.__stop_feed_comment_collection === 'function') window.__stop_feed_comment_collection();
          resp({ success:true, stopped:true }); return;
        }
      }
      if (key === 'key:channels:dom_action' && body.action === 'open_link') {
        this.openManualLink(id, body);
        return;
      }
      if (key === 'key:channels:dom_action' && body.action === 'open_mac_link') {
        this.openMacLink(id, body);
        return;
      }
      if (key === 'key:channels:dom_action' && body.action === 'close_mac_current') {
        var closeIdentityFailure = this.domIdentityFailure(body);
        if (closeIdentityFailure) { resp(closeIdentityFailure); return; }
        this.closeMacCurrent(id);
        return;
      }
      // 通用 DOM 动作页面实例与作者/作品身份校验（不仅限于评论采集，覆盖点赞、关注、评论、列表等所有绑定操作）
      if (key === 'key:channels:dom_action' && !body.collection_id && body.action !== 'open_profile') {
        var identityFailure = this.domIdentityFailure(body);
        if (identityFailure) { resp(identityFailure); return; }
      }
      // 等待 WXU.API 和 WXU.API2 初始化
      var maxWait = 10000; // 最多等待10秒
      var startTime = Date.now();

      while ((!window.WXU || !window.WXU.API || !window.WXU.API2) && (Date.now() - startTime < maxWait)) {
        var wxReady = !!(window.WXU && window.WXU.API && window.WXU.API2);
        console.log('[API客户端] ★★★ [诊断] 等待 WXU.API 初始化... WXU=' + (typeof window.WXU) + ', API=' + (window.WXU ? typeof window.WXU.API : 'n/a') + ', API2=' + (window.WXU ? typeof window.WXU.API2 : 'n/a') + ', elapsed=' + (Date.now() - startTime) + 'ms');
        await new Promise(function (resolve) { setTimeout(resolve, 500); });
      }

      if (Date.now() - startTime >= 500) perfLog('api_init_wait', { elapsed_ms: Date.now() - startTime, ready: !!(window.WXU && window.WXU.API && window.WXU.API2) });
      if (!window.WXU || !window.WXU.API || !window.WXU.API2) {
        console.error('[API客户端] ★★★ [诊断] WXU.API 初始化超时，未就绪');
        resp({
          errCode: 1,
          errMsg: 'WXU.API 未初始化，请刷新页面重试'
        });
        return;
      }

      if (key === 'key:channels:contact_list') {
        // Correct Scene Mapping:
        // Type 1 (User): Scene 13 → infoList (supports pagination)
        // Type 2 (Live): Scene 13 → objectList (NO pagination support)
        // Type 3 (Video): Scene 19 → objectList (supports pagination)
        var scene = 13; // Default to Scene 13 for Type 1 and Type 2
        if (body.type == 3) {
          scene = 19; // Only Type 3 (Video) uses Scene 19
        }

        var payload = {
          query: body.keyword,
          scene: scene,
          requestId: String(new Date().valueOf()), // Unique request ID for every page
          lastBuffer: body.next_marker ? decodeURIComponent(body.next_marker) : '',
          lastBuff: body.next_marker ? decodeURIComponent(body.next_marker) : '', // Try alias
        };
        var r = await window.WXU.API2.finderSearch(payload);
        console.log('[API客户端] finderSearch 结果:', r);
        resp({
          ...r,
          payload: payload
        });
        return;
      }

      // 获取账号视频列表
      if (key === 'key:channels:feed_list') {
        var payload = {
          username: body.username,
          finderUsername: window.__wx_username || '',
          lastBuffer: body.next_marker ? decodeURIComponent(body.next_marker) : '',
          needFansCount: 0,
          objectId: '0'
        };
        var r = await window.WXU.API.finderUserPage(payload);
        console.log('[API客户端] finderUserPage 结果:', r);
        resp({
          ...r,
          payload: payload
        });
        return;
      }

      // 获取视频详情
      if (key === 'key:channels:feed_profile') {
        console.log('[API客户端] 获取视频详情:', body);

        try {
          var oid = body.objectId || body.object_id || body.oid || '';
          var nid = body.nonceId || body.nonce_id || body.nid || '';

          // 如果提供了 URL，从 URL 中解析 oid 和 nid
          if (body.url) {
            var u = new URL(decodeURIComponent(body.url));
            oid = window.WXU.API.decodeBase64ToUint64String(u.searchParams.get('oid'));
            nid = window.WXU.API.decodeBase64ToUint64String(u.searchParams.get('nid'));
          }

          if (!oid || !nid) {
            throw new Error('缺失 object_id 或 nonce_id');
          }

          var payload = {
            needObject: 1,
            lastBuffer: '',
            scene: 146,
            direction: 2,
            identityScene: 2,
            pullScene: 6,
            objectid: String(oid).includes('_') ? String(oid).split('_')[0] : String(oid),
            objectNonceId: nid,
            encrypted_objectid: ''
          };

          var r = await window.WXU.API.finderGetCommentDetail(payload);
          console.log('[API客户端] finderGetCommentDetail 结果:', r);
          resp({
            ...r,
            payload: payload
          });
          return;
        } catch (err) {
          console.error('[API客户端] 获取视频详情失败:', err);
          resp({
            errCode: 1011,
            errMsg: err.message,
            payload: body
          });
          return;
        }
      }

      // DOM Action API
      if (key === 'key:channels:dom_action') {
        console.log('[API客户端] 执行 DOM Action:', body);
        // 处理需要特殊处理的 action（会触发页面导航的操作）
        if (body.action === 'open_profile') {
          console.log('[API客户端] 检测到 open_profile，通过 HTTP 回调发送响应后执行导航');
          // 【优化】对于 open_profile，直接使用 HTTP 回调确保响应快速到达服务端
          // 因为页面导航会导致 WebSocket 断开，WebSocket 响应可能丢失
          this.sendResponse(id, { success: true, accepted: true, message: '正在打开目标主页' });
          // 延迟执行导航
          setTimeout(function() {
            // 导航前清理关键全局状态（应对 WeChatAppEx 不触发 beforeunload 的情况）
            // 确保下一个用户不会受到前一个用户残留状态的影响
            window.__wx_cached_cards = null;
            window.__wx_current_feed = null;
            // __wx_api_client 本身的连接会在 beforeunload 中关闭，connectToken 自增自动隔离旧消息
            // __wx_channels_profile_collector 会在新页面重新初始化，不需要手动清理

            console.log('[API客户端] 执行页面导航到:', body.url);
            if (body.url && body.url.trim()) {
              var targetUrl = body.url.trim();
              if (window.location.origin === 'https://liteapp.weixin.qq.com' &&
                  window.WeixinJSBridge && typeof window.WeixinJSBridge.invoke === 'function') {
                // LiteApp 环境下打开 channels.weixin.qq.com/web/pages/* 时补齐 skipLiteApp=1，
                // 让微信通过 GetA8Key 打开标准 Web 视图，确保 virtual_svg-icons-register 全量 API 拦截生效
                try {
                  var parsedTarget = new URL(targetUrl);
                  if (parsedTarget.hostname === 'channels.weixin.qq.com' &&
                      parsedTarget.pathname.indexOf('/web/pages/') === 0 &&
                      !parsedTarget.searchParams.has('skipLiteApp')) {
                    parsedTarget.searchParams.set('skipLiteApp', '1');
                    targetUrl = parsedTarget.toString();
                  }
                } catch (e) {}
                window.WeixinJSBridge.invoke('openUrlWithExtraWebview', { url: targetUrl });
              } else {
                window.location.href = targetUrl;
              }
            } else {
              window.location.reload();
            }
          }, 100);
          return;
        }
        if (body.action === 'enter_video') {
          var navigationClient = this;
          function logNavigation(stage, card, error) {
            try {
              var rect = card && card.getBoundingClientRect();
              navigationClient.logSphDiagnostic('SphNav', stage, {
                request_id: id, task_id: body.task_id || '', index: body.index || 0, elapsed_ms: Date.now() - receivedAt,
                expected_page_instance_id: body.page_instance_id || '',
                card: card ? { connected: card.isConnected, tag: card.tagName,
                  ml_key: card.getAttribute('ml-key'),
                  rect: { left: Math.round(rect.left), top: Math.round(rect.top), width: Math.round(rect.width), height: Math.round(rect.height) },
                  visible_area: navigationClient.playbackVisibleArea(card),
                  pointer_events: window.getComputedStyle(card).pointerEvents,
                } : null,
                error: error ? String(error.message || error).replace(/https?:\/\/[^\s"'<>]+/g, '[url]').slice(0, 240) : '',
              });
            } catch (_) { /* 诊断不可阻止点击或改变导航回执。 */ }
          }
          // enter_video 也会导致页面跳转，通过 HTTP 回调确保响应快速到达
          // 优先使用作者页缓存（target=author），否则使用搜索页缓存
          var isAuthorTarget = body.target === 'author';
          var cachedCard = isAuthorTarget
            ? (window.__wx_author_cached_cards && window.__wx_author_cached_cards[body.index])
            : (window.__wx_cached_cards && window.__wx_cached_cards[body.index]);
          var videoTitle = cachedCard ? _normalizeText(cachedCard.videoTitle || cachedCard.title) : '';
          var cardIndex = body.index || 0;
          var isProfilePage = window.location.pathname.includes('/pages/profile') || window.location.pathname.includes('/pages/lite/profile');
          var profileCards = null;
          if (isProfilePage) {
            // 与 get_video_cards 共用过滤规则，索引始终对应非直播视频。
            profileCards = window.__wx_parsers__.getCardElements();
            var profileCard = profileCards[cardIndex];
            if (!profileCard) {
              logNavigation('card_missing', null);
              this.sendResponse(id, { success: false, message: '未找到可点击的非直播视频' });
              return;
            }
            videoTitle = _normalizeText(window.__wx_parsers__.parseTitle(profileCard.outerHTML));
          }
          this.sendResponse(id, { success: true, accepted: true, message: '正在进入视频页面', videoTitle: videoTitle });
          logNavigation('accepted', isProfilePage ? profileCard : null);

          // 延迟执行点击
          var self = this;
          setTimeout(function() {
            console.log('[API客户端] enter_video 开始, index:', cardIndex, ', target:', body.target);

            var validCards = profileCards || [];

            // ========== 作者页目标（target=author）：从 .card-grid 中获取卡片 ==========
            if (!isProfilePage && isAuthorTarget) {
              var cardWrps = document.querySelectorAll('.card-grid .card-wrp');
              console.log('[API客户端] 作者页找到 ' + cardWrps.length + ' 个卡片');

              for (var ai = 0; ai < cardWrps.length; ai++) {
                var cardWrp = cardWrps[ai];
                var clickBox = cardWrp.querySelector('.click-box');
                if (clickBox) {
                  validCards.push(clickBox);
                }
              }
              console.log('[API客户端] 作者页有效卡片: ' + validCards.length);
            }

            // ========== 搜索页目标：使用现有逻辑 ==========
            if (!isProfilePage && (!isAuthorTarget || validCards.length === 0)) {
              // 策略：在"动态"区块内获取卡片
              var dongtaiBlock = null;
              var resBlocks = document.querySelectorAll('.res-block');

              for (var rbi = 0; rbi < resBlocks.length; rbi++) {
                var block = resBlocks[rbi];
                var titleEl = block.querySelector('.block-title .title');
                var titleText = titleEl ? (titleEl.innerText || '').trim() : '';

                if (titleText === '动态') {
                  dongtaiBlock = block;
                  console.log('[API客户端] 找到"动态"区块');
                  break;
                }
              }

              if (dongtaiBlock) {
                var cardGrid = dongtaiBlock.querySelector('.card-grid');
                if (cardGrid) {
                  var cardWrps = cardGrid.querySelectorAll(':scope > .card-wrp');
                  console.log('[API客户端] 动态区块找到 ' + cardWrps.length + ' 个卡片');

                  for (var ci = 0; ci < cardWrps.length; ci++) {
                    var cardWrp = cardWrps[ci];
                    // 排除账号卡片和直播卡片
                    if (cardWrp.querySelector('.account-card, [ml-key="search-account-card"], [ml-key="search-live-card"]')) {
                      continue;
                    }
                    // 找内层的 click-box
                    var clickBox = cardWrp.querySelector('.click-box');
                    if (clickBox) {
                      validCards.push(clickBox);
                    }
                  }
                  console.log('[API客户端] 有效卡片: ' + validCards.length);
                }
              }

              // 备用：直接获取所有 object-card 的 click-box
              if (validCards.length === 0) {
                var objectCards = document.querySelectorAll('.object-card');
                console.log('[API客户端] 备用 object-card 找到 ' + objectCards.length + ' 个');
                for (var oi = 0; oi < objectCards.length; oi++) {
                  var card = objectCards[oi];
                  var clickBox = card.closest('.click-box');
                  if (clickBox) {
                    validCards.push(clickBox);
                  }
                }
              }
            }

            if (cardIndex < validCards.length) {
              var el = validCards[cardIndex];
              console.log('[API客户端] 点击卡片 #' + cardIndex);

              // 提取标题用于调试
              var titleEl = el.querySelector('.info-box .title, [class*="title"]');
              var title = titleEl ? (titleEl.innerText || '').trim() : '无标题';
              console.log('[API客户端] 卡片标题: ' + title.substring(0, 50));

              try {
                el.scrollIntoView({ behavior: 'smooth', block: 'center' });
              } catch (error) {
                logNavigation('scroll_failed', el, error);
                throw error;
              }
              setTimeout(function() {
                logNavigation('before_click', el);
                try {
                  el.click();
                } catch (error) {
                  logNavigation('click_failed', el, error);
                  throw error;
                }
                logNavigation('click_returned', el);
                console.log('[API客户端] 卡片已点击');
              }, 500);
            } else {
              logNavigation('card_missing', null);
              console.error('[API客户端] 未找到索引 ' + cardIndex + ' 的卡片 (总共 ' + validCards.length + ')');
            }
          }, 100);
          return;
        }
        // 无状态获取评论：读取当前评论 + 触发滚动
        if (body.action === 'fetch_video_comments') {
          var fvcTaskId = body.task_id || '';
          var fvcResult = null;
          // Scoped retries replay the same incremental batch, including an in-flight read.
          var fvcResolve = null;
          if (body.collection_id && fvcTaskId) {
            var fvcRequests = window.__sph_fetch_requests;
            if (!fvcRequests) fvcRequests = window.__sph_fetch_requests = new Map();
            if (fvcRequests.has(fvcTaskId)) {
              var replayResult = await fvcRequests.get(fvcTaskId);
              resp(replayResult);
              self.sendFetchCommentsCallback(fvcTaskId, replayResult);
              return;
            }
            fvcRequests.set(fvcTaskId, new Promise(function(resolve) { fvcResolve = resolve; }));
            // Requests are sequential; keep recent batches for delayed delivery retries.
            if (fvcRequests.size > 16) fvcRequests.delete(fvcRequests.keys().next().value);
          }

          try {
            var closedNotices = document.querySelectorAll('.comment-panel .text-center.text-fg-3');
            for (var closedNotice of closedNotices) {
              if ((closedNotice.textContent || '').trim() !== '作者已关闭评论' || !closedNotice.getClientRects().length) continue;
              var noticeVisible = true;
              for (var noticeParent = closedNotice; noticeParent; noticeParent = noticeParent.parentElement) {
                var noticeStyle = window.getComputedStyle(noticeParent);
                if (noticeParent.hidden || noticeStyle.display === 'none' || noticeStyle.visibility === 'hidden' || noticeStyle.visibility === 'collapse') {
                  noticeVisible = false;
                  break;
                }
              }
              if (noticeVisible) {
                fvcResult = { reason: 'comments_disabled', _error: '作者已关闭评论', panel_ready: true, comment_count: 0, has_more: false, raw_items: [] };
                break;
              }
            }
            // 等待 Pinia Store 就绪（最多 3 次，每次等 500ms）
            var maxRetries = 3;
            var retryDelay = 500;
            for (var attempt = 1; fvcResult === null && attempt <= maxRetries; attempt++) {
              if (window.__sph_cancelled_collections && window.__sph_cancelled_collections.has(body.collection_id)) {
                fvcResult = { _error:'采集已停止', reason:'cancelled', raw_items:[] }; break;
              }
              if (typeof window.__sph_fetch_video_comments === 'function') {
                fvcResult = await window.__sph_fetch_video_comments({ collection_id:body.collection_id, task_id:fvcTaskId, request_id:id });
                // 函数执行成功，退出重试循环
                break;
              }
              if (attempt < maxRetries) {
                await new Promise(function(r) { setTimeout(r, retryDelay); });
              }
            }

            if (fvcResult === null) {
              // 多次重试后函数仍不存在，说明评论区还未初始化。
              // has_more=true 告诉 Node.js 继续轮询，而不是误判退出
              fvcResult = { panel_ready: false, items: [], total: 0, comment_count: 0, has_more: true, buffer: '', raw_items: [] };
              console.warn('[API客户端] __sph_fetch_video_comments 未就绪，has_more=true 等待初始化');
            }
          } catch (err) {
            console.error('[API客户端] __sph_fetch_video_comments 执行异常:', err.message);
            fvcResult = { panel_ready: false, items: [], total: 0, comment_count: 0, has_more: true, buffer: '', raw_items: [], _error: err.message };
          } finally {
            // 无论成功/失败/异常，都必须发回调，保证 Hub 缓存有数据
            clearTimeout(fvcTimeout);
            var fvcResponse = {
              success: !fvcResult._error,
              message: fvcResult._error || 'ok',
              result: fvcResult
            };
            if (fvcResolve) fvcResolve(fvcResponse);
            resp(fvcResponse);
            self.sendFetchCommentsCallback(fvcTaskId, fvcResponse);
          }
          return;
        }

        var fvcTimeout;

        try {
          var dispatchIdentityFailure = this.domIdentityFailure(body);
          if (dispatchIdentityFailure) { resp(dispatchIdentityFailure); return; }
          var result = await this.executeDomAction(body, id);
          if (result) {
            resp(result);
          }
        } catch (err) {
          resp({
            errCode: 1,
            errMsg: err.message || 'DOM Action 失败'
          });
        }
        return;
      }

      // 未匹配的 key
      resp({
        errCode: 1000,
        errMsg: '未匹配的key: ' + key,
        payload: data
      });

    } catch (err) {
      console.error('[API客户端] API 调用失败:', err);
      resp({
        errCode: 1,
        errMsg: err.message || 'API 调用失败',
        payload: data
      });
    }
  },

  playbackVisibleArea: function(element) {
    if (!element || !element.isConnected || element.closest('[hidden], [aria-hidden="true"]')) return 0;
    var style = window.getComputedStyle(element);
    if (style.display === 'none' || style.visibility === 'hidden') return 0;
    var rect = element.getBoundingClientRect();
    return Math.max(0, Math.min(rect.right, window.innerWidth) - Math.max(rect.left, 0)) *
      Math.max(0, Math.min(rect.bottom, window.innerHeight) - Math.max(rect.top, 0));
  },

  // 使用已有 tip 通道持久化结构化诊断；不记录链接查询参数、标题、昵称或 DOM 正文。
  logSphDiagnostic: function(kind, stage, details) {
    try {
      var record = Object.assign({
        event: kind, stage: stage, at_ms: Date.now(), page_instance_id: this.commentPageInstance(),
        page_path: window.location.pathname, visibility: document.visibilityState,
      }, details);
      // Perf 前缀走已有落盘分支；普通 tip 只输出控制台，不能作为现场证据。
      fetch('/__wx_channels_api/tip', {
        method: 'POST', keepalive: true, headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ msg: '[Perf] ' + JSON.stringify(record) }),
      }).catch(function() {});
    } catch (_) { /* 日志通道失败不影响业务动作。 */ }
  },

  // 只读快照，不调用有去重状态副作用的 readPlaybackState，也不改变播放区域选择。
  playbackRegionDiagnostics: function() {
    var self = this;
    var selected = this.getPlaybackScope();
    var slides = Array.from(document.querySelectorAll('.slides-item'));
    var regions = slides.length ? slides : [document];
    var candidates = regions.slice(0, 12);
    if (selected && candidates.indexOf(selected) < 0) candidates[candidates.length - 1] = selected;
    return {
      selection_rule: 'largest_visible_area_first_on_tie', selected_slide_index: slides.indexOf(selected), total_regions: regions.length,
      truncated: regions.length > candidates.length,
      candidates: candidates.map(function(scope) {
        var feed = scope.querySelector('[id^="flow-feed-"]');
        var media = Array.from(scope.querySelectorAll('video, audio'));
        var rect = scope === document ? null : scope.getBoundingClientRect();
        var style = scope === document ? null : window.getComputedStyle(scope);
        var controls = function(selector) {
          return Array.from(scope.querySelectorAll(selector)).filter(function(element) {
            var control = element.closest('button, [role="button"]') || element;
            return self.playbackVisibleArea(control) > 0 && !control.disabled && control.getAttribute('aria-disabled') !== 'true';
          }).length;
        };
        return {
          slide_index: slides.indexOf(scope), selected: scope === selected,
          feed_id: feed ? feed.id.slice(0, 128) : '',
          visible_area: scope === document ? null : self.playbackVisibleArea(scope),
          rect: rect ? { left: Math.round(rect.left), top: Math.round(rect.top), width: Math.round(rect.width), height: Math.round(rect.height) } : null,
          display: style && style.display, visibility: style && style.visibility, opacity: style && style.opacity,
          active_hint: scope !== document && scope.matches('.active, .current, .swiper-slide-active, [aria-current="true"]'),
          media_count: media.length,
          media: media.slice(0, 4).map(function(element) {
            var visual = element.tagName === 'AUDIO' ? element.closest('[ml-key="flow-image"], .slides-item') : element;
            return { tag: element.tagName, paused: element.paused, ready_state: element.readyState,
              ended: element.ended, current_time: element.currentTime, visible_area: self.playbackVisibleArea(visual) };
          }),
          media_truncated: media.length > 4,
          pause_controls: controls('[aria-label*="暂停"], [data-action="pause"], [ml-key="flow-video-pause"], [class*="pause"][class*="btn"]'),
          play_controls: controls('[aria-label="播放"], [data-action="play"], [ml-key="flow-video-play"]'),
        };
      }),
    };
  },

  getPlaybackScope: function() {
    var visibleArea = this.playbackVisibleArea;
    var slides = document.querySelectorAll('.slides-item');
    var scope = null;
    var largestArea = 0;
    for (var si = 0; si < slides.length; si++) {
      var area = visibleArea(slides[si]);
      if (area > largestArea) {
        largestArea = area;
        scope = slides[si];
      }
    }
    return slides.length ? scope : document;
  },

  getPlaybackTarget: function(scope) {
    if (scope === undefined) scope = this.getPlaybackScope();
    var feed = scope && scope.querySelector('[id^="flow-feed-"]');
    return {
      scope: scope,
      pagePath: window.location.pathname,
      pageHref: window.location.href,
      feedId: feed ? feed.id : '',
      workId: this.currentWorkId(),
      media: scope ? Array.from(scope.querySelectorAll('video, audio')).map(function(element) {
        return { element: element, source: [element.getAttribute('src') || '', element.currentSrc || '',
          Array.from(element.querySelectorAll('source')).map(function(source) { return source.src; }).join('|')].join('|') };
      }) : []
    };
  },

  samePlaybackTarget: function(left, right) {
    if (!left || !right || left.scope !== right.scope || left.pagePath !== right.pagePath ||
        left.pageHref !== right.pageHref || left.feedId !== right.feedId || left.workId !== right.workId) return false;
    // 同一播放区域允许首次挂载媒体；绑定后仍严格校验节点和 source，不能跨作品等待。
    if (!left.media.length && right.media.length) left.media = right.media;
    return left.media.length === right.media.length && left.media.every(function(media, index) {
      if (media.element !== right.media[index].element) return false;
      if (media.source === right.media[index].source) return true;
      // 同作品起播时允许空 source 初次灌流，已加载源切换为其他源仍判为切换作品。
      if (!media.source.replace(/\|/g, '') && right.media[index].source.replace(/\|/g, '')) {
        media.source = right.media[index].source;
        return true;
      }
      return false;
    });
  },

  readPlaybackState: function(scope) {
    var visibleArea = this.playbackVisibleArea;
    var findControl = function(selector) {
      var controls = scope ? scope.querySelectorAll(selector) : [];
      for (var i = 0; i < controls.length; i++) {
        var control = controls[i].closest('button, [role="button"]') || controls[i];
        if (visibleArea(control) > 0 && !control.disabled && control.getAttribute('aria-disabled') !== 'true') return control;
      }
      return null;
    };
    var media = scope ? Array.from(scope.querySelectorAll('video, audio')).filter(function(element) {
      var visual = element.tagName === 'AUDIO' ? element.closest('[ml-key="flow-image"], .slides-item') : element;
      return visibleArea(visual) > 0;
    }) : [];
    var pauseButton = findControl('[aria-label*="暂停"], [data-action="pause"], [ml-key="flow-video-pause"], [class*="pause"][class*="btn"]');
    var playButton = findControl('[aria-label="播放"], [data-action="play"], [ml-key="flow-video-play"]');
    var nativeVideo = media.some(function(element) { return element.tagName === 'VIDEO'; });
    if (this.pauseButtonClicks && playButton && !pauseButton) this.pauseButtonClicks.delete(scope);
    return {
      media: media, pauseButton: pauseButton, playButton: playButton, nativeVideo: nativeVideo,
      paused: (nativeVideo || !pauseButton) && (media.length ? media.every(function(element) { return element.paused; }) : !!playButton)
    };
  },

  // 不等待按钮渲染或异步确认；播放事件可直接指定切换动画中的媒体。
  pausePlaybackNow: function(scope, eventMedia, onPaused, options) {
    var state = this.readPlaybackState(scope);
    var method = 'already_paused';
    var hasPlayingMedia = state.media.some(function(media) { return !media.paused; });
    var allowVideoButton = !!(options && options.allowButtonFallback && hasPlayingMedia && !state.playButton);
    // 普通视频优先直接暂停媒体，避免 UI 标签滞后时误触；仅在多次拉回播放时允许受控按钮兜底。
    // 图文需停止轮播：若首次点击未生效且媒体仍在播放，800ms 冷却后允许补点（单作品最多 3 次）。
    if (state.pauseButton && (!state.nativeVideo || allowVideoButton)) {
      if (!this.pauseButtonClicks) this.pauseButtonClicks = new WeakMap();
      var lastRecord = this.pauseButtonClicks.get(scope);
      var target = this.getPlaybackTarget(scope);
      var lastTarget = lastRecord && lastRecord.target;
      var sameContent = lastTarget && lastTarget.pagePath === target.pagePath &&
        (target.feedId ? lastTarget.feedId === target.feedId : this.samePlaybackTarget(lastTarget, target));
      var now = Date.now();
      var canRetryClick = sameContent && hasPlayingMedia && !state.playButton &&
        (lastRecord.count || 1) < 3 && (now - (lastRecord.clickedAt || 0)) >= 800;
      if (!sameContent || canRetryClick) {
        this.pauseButtonClicks.set(scope, {
          target: target,
          clickedAt: now,
          count: sameContent ? (lastRecord.count || 1) + 1 : 1
        });
        try { state.pauseButton.click(); method = 'button_click'; } catch(e) {}
      }
    }
    state = this.readPlaybackState(scope);
    if (eventMedia && eventMedia.isConnected && !state.media.includes(eventMedia)) state.media.push(eventMedia);
    for (var i = 0; i < state.media.length; i++) {
      // 未加载时 paused=true 只是默认状态，仍需显式 pause() 取消待启动的播放。
      if (state.media[i].paused && (state.media[i].readyState >= 2 || state.media[i].ended)) continue;
      try {
        state.media[i].pause();
        if (onPaused) onPaused(state.media[i]);
        method = state.media[i].tagName === 'AUDIO' ? 'audio_element' : 'video_element';
      } catch(e) { console.log('[API客户端] 媒体暂停失败:', e); }
    }
    return method;
  },

  // 只合并同一内容的确认任务，新内容立即开始；旧任务不能清除新任务的状态。
  pauseVideo: function() {
    var target = this.getPlaybackTarget();
    if (this.pausePromise && this.samePlaybackTarget(this.pauseTarget, target) && this.pauseTargetEpoch === (this.pauseEpoch || 0)) {
      this.pausePlaybackNow(target.scope);
      return this.pausePromise;
    }
    var self = this;
    this.pauseEpoch = (this.pauseEpoch || 0) + 1;
    this.pauseTarget = target;
    this.pauseTargetEpoch = this.pauseEpoch;
    var promise = this.pauseCurrentMedia(target, this.pauseEpoch).catch(function(error) {
      return { success: false, isPaused: false, message: error.message };
    }).finally(function() {
      if (self.pausePromise === promise) self.pausePromise = null;
    });
    this.pausePromise = promise;
    return promise;
  },

  pauseCurrentMedia: async function(target, pauseEpoch) {
    var self = this;
    var maxRetries = 5;
    var retryDelay = 300;
    var explicitlyPaused = new WeakSet();
    var mediaWaitTimeoutMs = 8000;
    var mediaWaitStarted = Date.now();
    var mediaWaitElapsedMs = 0;
    var getPauseScope = this.getPlaybackScope.bind(this);
    var isTargetCurrent = function(scope) {
      return pauseEpoch === (self.pauseEpoch || 0) && scope === getPauseScope() && self.samePlaybackTarget(target, self.getPlaybackTarget(scope));
    };
    var readPauseState = this.readPlaybackState.bind(this);
    // paused 在媒体初始化时也为 true，必须跨多个采样确认，不能读一次就结束。
    var confirmPaused = async function(scope) {
      var firstState = readPauseState(scope);
      if (!firstState.paused) return false;
      var mediaSources = firstState.media.map(function(element) { return element.currentSrc || element.src; });
      for (var sample = 0; sample < 3; sample++) {
        await new Promise(function(resolve) { setTimeout(resolve, 200); });
        if (!isTargetCurrent(scope)) return false;
        var current = readPauseState(scope);
        if (!current.paused || current.media.length !== firstState.media.length) return false;
        for (var pi = 0; pi < current.media.length; pi++) {
          var mediaElement = current.media[pi];
          var currentSource = mediaElement.currentSrc || mediaElement.src;
          if (mediaElement !== firstState.media[pi]) return false;
          if (currentSource !== mediaSources[pi]) {
            if (!mediaSources[pi] && currentSource) mediaSources[pi] = currentSource;
            else return false;
          }
          if (mediaElement.readyState < 2 && !mediaElement.ended && !explicitlyPaused.has(mediaElement)) return false;
        }
      }
      return true;
    };
    var pauseDiagnostics = function(scope) {
      var state = readPauseState(scope);
      var feed = scope && scope.querySelector('[id^="flow-feed-"]');
      return {
        version: 'pause-v7-media-wait',
        mediaWaitTimeoutMs: mediaWaitTimeoutMs,
        mediaWaitElapsedMs: mediaWaitElapsedMs,
        visibility: document.visibilityState,
        pagePath: window.location.pathname,
        feedId: feed ? feed.id : '',
        slideIndex: Array.from(document.querySelectorAll('.slides-item')).indexOf(scope),
        pauseButton: !!state.pauseButton,
        playButton: !!state.playButton,
        media: state.media.map(function(element) {
          return { tag: element.tagName, paused: element.paused, readyState: element.readyState, currentTime: element.currentTime };
        })
      };
    };
    var pauseResult = function(method) {
      var state = readPauseState(getPauseScope());
      var loading = state.media.some(function(media) { return media.readyState < 2 && !media.ended; });
      return { success: true, isPaused: true, message: loading ? '媒体尚未加载，已执行暂停并确认停止' : '视频已暂停', byMethod: method, diagnostics: pauseDiagnostics(getPauseScope()) };
    };

    // 媒体与控件尚未挂载时单独等待，不消耗暂停尝试次数，也不重置截止时间。
    while (true) {
      var waitingScope = getPauseScope();
      if (!isTargetCurrent(waitingScope)) return { success: false, isPaused: false, message: '当前内容已切换', cancelled: true };
      var waitingState = readPauseState(waitingScope);
      var hasPlayer = waitingState.media.length || waitingState.pauseButton || waitingState.playButton;
      if (mediaWaitElapsedMs > mediaWaitTimeoutMs || (!hasPlayer && mediaWaitElapsedMs >= mediaWaitTimeoutMs)) {
        console.log('[API客户端] 等待媒体或播放控件出现超时（8秒）');
        return { success: false, isPaused: false, reason: 'media_missing_timeout',
          message: '等待媒体或播放控件出现超时（8秒），无法确认暂停', diagnostics: pauseDiagnostics(waitingScope) };
      }
      if (hasPlayer) break;
      if (!mediaWaitElapsedMs) console.log('[API客户端] 媒体或播放控件尚未出现，最多等待8秒');
      await new Promise(function(resolve) { setTimeout(resolve, Math.min(retryDelay, mediaWaitTimeoutMs - mediaWaitElapsedMs)); });
      mediaWaitElapsedMs = Date.now() - mediaWaitStarted;
    }

    for (var retry = 0; retry < maxRetries; retry++) {
      console.log('[API客户端] 暂停重试 ' + (retry + 1) + '/' + maxRetries);

      var scope = getPauseScope();
      if (!isTargetCurrent(scope)) return { success: false, isPaused: false, message: '当前内容已切换', cancelled: true };
      var state = readPauseState(scope);
      if (state.paused) {
        if (await confirmPaused(scope)) return pauseResult('already_paused');
        if (!isTargetCurrent(scope)) continue;
        state = readPauseState(scope);
      }

      var method = this.pausePlaybackNow(scope, null, function(media) { explicitlyPaused.add(media); }, { allowButtonFallback: retry >= 2 });
      if (!isTargetCurrent(scope)) continue;
      state = readPauseState(scope);
      if (state.paused && await confirmPaused(scope)) return pauseResult(method);
      if (!isTargetCurrent(scope)) continue;

      if (retry < maxRetries - 1) {
        await new Promise(function(resolve) { setTimeout(resolve, retryDelay); });
      }
    }

    console.log('[API客户端] 暂停失败: 所有策略均未生效');
    return {
      success: false,
      isPaused: false,
      reason: readPauseState(getPauseScope()).media.some(function(media) { return media.readyState < 2 && !media.ended; }) ? 'media_not_ready' : 'pause_failed',
      message: '暂停未确认，媒体可能尚未就绪',
      triedMethods: ['button_click', 'video_element', 'audio_element'],
      diagnostics: pauseDiagnostics(getPauseScope())
    };
  },

  startAutoPause: function() {
    if (this.stopAutoPause) return;
    var self = this;
    var retryTimer = null;
    var stopped = false;
    var current = null;
    var enabled = function() {
      var pathname = window.location.pathname || '';
      return !stopped && (/^\/web\/pages\/(feed|home)\/?$/.test(pathname) || /\/pages\/lite\/(feed|home)\/?$/.test(pathname));
    };
    var syncTarget = function() {
      var target = self.getPlaybackTarget();
      // 详情的 DOM 身份常晚于 API 就绪。复用现有观察器，不等下一次 30 秒心跳。
      if (window.__sph_mac_feed && target.workId && (!current || current.target.workId !== target.workId)) {
        self.sendClientState();
      }
      if (!current || !self.samePlaybackTarget(current.target, target)) {
        self.pauseEpoch = (self.pauseEpoch || 0) + 1;
        if (retryTimer !== null) clearTimeout(retryTimer);
        retryTimer = null;
        current = { target: target, attempts: 0, pending: null, confirmed: false, userResumed: false };
      }
      return current;
    };
    var check = function() {
      if (!enabled()) return;
      var context = syncTarget();
      var scope = context.target.scope;
      if (!scope || context.userResumed) return;
      if (!scope.querySelector('video, audio, [ml-key="flow-image"], [ml-key="flow-video-pause"], [aria-label="暂停"]')) return;
      if (context.pending) {
        // 确认期间播放器仍可能自动播放或挂载按钮，动作不等待 Promise。
        self.pausePlaybackNow(scope);
        return;
      }
      if (context.confirmed && self.readPlaybackState(scope).paused) return;
      if (retryTimer !== null || context.attempts >= 3) return;
      context.attempts++;
      context.pending = self.pauseVideo();
      context.pending.then(function(result) {
        context.pending = null;
        if (!enabled() || current !== context || context.userResumed) return;
        if (!self.samePlaybackTarget(context.target, self.getPlaybackTarget())) { check(); return; }
        context.confirmed = result.success === true;
        if (context.confirmed) context.attempts = 0;
        // 避免重复上报相同目标的成功暂停日志（仅在首次成功暂停或失败时上报）
        if (!result.success || !context.reported) {
          __api_log(result.success ? 'INF' : 'WRN', '[AutoPause]', result);
          if (result.success) context.reported = true;
        }
        if (!context.confirmed && context.attempts < 3) {
          retryTimer = setTimeout(function() {
            retryTimer = null;
            check();
          }, 1000);
        }
      });
    };
    // play 不冒泡；直接处理事件媒体，覆盖尚未成为最大可见滑块的新视频。
    var onPlay = function(event) {
      if (!enabled()) return;
      var media = event.target;
      if (!media || !media.matches || !media.matches('video, audio') || !media.isConnected) return;
      var context = syncTarget();
      var scope = media.closest('.slides-item') || media.closest('[id^="flow-feed-"], .feed-video, [ml-key="flow-image"]');
      if (!scope) {
        if (context.target.scope !== document || self.playbackVisibleArea(media) <= 0) return;
        scope = document;
      }
      if (context.userResumed && context.target.scope && context.target.scope.contains(media)) return;
      // 有限重试只限制后台确认，不能使实际播放事件失去保护。
      self.pausePlaybackNow(scope, media);
      if (!context.pending) check();
    };
    var onUserPlay = function(event) {
      if (!enabled() || !event.isTrusted || event.repeat || event.ctrlKey || event.altKey || event.metaKey) return;
      var element = event.target;
      if (!element.closest || element.closest('input, textarea, select, [contenteditable]:not([contenteditable="false"])')) return;
      if (event.type === 'keydown' && event.key !== ' ' && event.key !== 'Enter') return;
      var context = syncTarget();
      var scope = context.target.scope;
      if (!scope || !scope.contains(element)) return;
      var control = element.closest('button, [role="button"]');
      var playTarget = element.closest('[aria-label="播放"], [data-action="play"], [ml-key="flow-video-play"]') ||
        (control && control.querySelector('[ml-key="flow-video-play"]'));
      if (playTarget || (element.matches('video, audio') && element.paused)) {
        context.userResumed = true;
        self.pauseEpoch = (self.pauseEpoch || 0) + 1;
        if (retryTimer !== null) clearTimeout(retryTimer);
        retryTimer = null;
      }
    };
    var observer = new MutationObserver(check);
    observer.observe(document.documentElement, { childList: true, subtree: true, attributes: true, attributeFilter: ['class', 'style', 'id', 'src', 'aria-label', 'ml-key'] });
    var unsubscribe = window.WXE && window.WXE.onFeed ? window.WXE.onFeed(check) : null;
    document.addEventListener('play', onPlay, true);
    document.addEventListener('playing', onPlay, true);
    document.addEventListener('click', onUserPlay, true);
    document.addEventListener('keydown', onUserPlay, true);
    document.addEventListener('scroll', check, true);
    document.addEventListener('transitionend', check, true);
    window.addEventListener('pageshow', check);
    window.addEventListener('pagehide', stop);
    function stop() {
      stopped = true;
      self.pauseEpoch = (self.pauseEpoch || 0) + 1;
      if (retryTimer !== null) clearTimeout(retryTimer);
      observer.disconnect();
      if (unsubscribe) unsubscribe();
      document.removeEventListener('play', onPlay, true);
      document.removeEventListener('playing', onPlay, true);
      document.removeEventListener('click', onUserPlay, true);
      document.removeEventListener('keydown', onUserPlay, true);
      document.removeEventListener('scroll', check, true);
      document.removeEventListener('transitionend', check, true);
      window.removeEventListener('pageshow', check);
      window.removeEventListener('pagehide', stop);
      self.stopAutoPause = null;
    }
    this.stopAutoPause = stop;
    check();
  },

  // 执行 DOM Action
  executeDomAction: async function(body, requestId) {
    var self = this;
    var action = body.action || 'click_element';
    // 评论总数保留自己的 ready、实际作品身份和来源协议，由该动作内部校验。
    var entryIdentityFailure = action === 'get_comment_count' ? null : this.domIdentityFailure(body);
    if (entryIdentityFailure) return entryIdentityFailure;
    var guardedMutation = (action.indexOf('do_') === 0 || action === 'get_profile_status' || action === 'get_status') && !body.collection_id;
    // 即便旧调用方没有带完整身份，也固定本次执行开始时的页面，不能在重试中漂移。
    var actionIdentity = Object.assign({}, body);
    if (guardedMutation) {
      actionIdentity.page_instance_id = body.page_instance_id || this.commentPageInstance();
      actionIdentity.url = body.url || window.location.href;
      actionIdentity.work_id = body.work_id || this.currentWorkId();
    }
    var mutationSubmitted = false;
    function _assertActionIdentity() {
      if (!guardedMutation) return;
      var failure = self.domIdentityFailure(actionIdentity);
      if (!failure) return;
      if (mutationSubmitted) {
        failure.resultUnknown = true;
        failure.message = '动作已提交后页面变化，结果待核实';
      }
      var error = new Error(failure.message);
      error.pageIdentityResult = failure;
      throw error;
    }
    async function _checkedDelay(ms) {
      _assertActionIdentity();
      await new Promise(function(resolve) { setTimeout(resolve, ms); });
      _assertActionIdentity();
    }

    // 小窗的菜单常驻 DOM，只有悬浮展开后才可点击。mouseenter 不冒泡，容器和按钮都要通知。
    async function _openFeedMenuItem(scope, text) {
      var parsers = window.__wx_parsers__;
      var area = scope.querySelector('.bottom-area') || scope;
      var more = parsers.getFeedMoreButton(area);
      if (!more) return null;
      var item = parsers.getFeedMenuItem(more, text);
      if (!parsers.isVisibleControl(item)) {
        _assertActionIdentity();
        var container = more.parentElement;
        more.dispatchEvent(new MouseEvent('mouseover', { bubbles: true, view: window }));
        container.dispatchEvent(new MouseEvent('mouseenter', { view: window }));
        more.dispatchEvent(new MouseEvent('mouseenter', { view: window }));
        for (var i = 0; i < 10; i++) {
          await _checkedDelay(100);
          if (self.getPlaybackScope() !== scope) return null;
          item = parsers.getFeedMenuItem(parsers.getFeedMoreButton(area), text);
          if (parsers.isVisibleControl(item)) break;
        }
      }
      return parsers.isVisibleControl(item) && !item.disabled && item.getAttribute('aria-disabled') !== 'true' ? item : null;
    }
    function _unknownMutation(message) {
      return { success: false, resultUnknown: true, retryable: false, message: message || '互动已提交，状态未确认，结果待核实' };
    }
    async function _confirmMutation(readState, field, message) {
      for (var check = 0; check < 20; check++) {
        await _checkedDelay(500);
        window.__wx_parsers__.refreshAllDom();
        if (readState()) {
          var confirmed = { success: true, message: message };
          confirmed[field] = true;
          return confirmed;
        }
      }
      return Object.assign(_unknownMutation(), {
        reason: 'state_unconfirmed',
        diagnostics: { action: action, confirmation_checks: 20, work_id: actionIdentity.work_id || '' }
      });
    }
    if (action === 'pause_video') {
      // 仅显式任务请求记录开始/结束，自动暂停的高频检查不新增日志。
      var pauseRegions = function() {
        try { return self.playbackRegionDiagnostics(); } catch (_) { return null; }
      };
      var logPause = function(stage, details) {
        try { self.logSphDiagnostic('SphPause', stage, Object.assign({ request_id: requestId || '', task_id: body.task_id || '' }, details)); } catch (_) {}
      };
      logPause('requested', { regions: pauseRegions() });
      try {
        var pauseResult = await this.pauseVideo();
        if (pauseResult && !pauseResult.success) {
          pauseResult.diagnostics = Object.assign({}, pauseResult.diagnostics, { regions: pauseRegions() });
        }
        logPause('completed', { success: !!(pauseResult && pauseResult.success),
          reason: pauseResult && pauseResult.reason || '', cancelled: !!(pauseResult && pauseResult.cancelled),
          diagnostics: pauseResult && pauseResult.diagnostics || null });
        return pauseResult;
      } catch (error) {
        logPause('exception', { regions: pauseRegions(),
          error: String(error.message || error).replace(/https?:\/\/[^\s"'<>]+/g, '[url]').slice(0, 240) });
        throw error;
      }
    }
    var target = body.target || 'video';
    var content = body.content || '';
    var index = body.index || 0;
    var url = body.url || '';

    // 内部函数：去除所有空白字符（空格、换行、制表符等）
    function _normalizeText(text) {
      if (!text) return '';
      return text.replace(/[\s\n\r\t]+/g, '').trim();
    }

    // ========== 页面类型检测工具函数 ==========
    // 检测当前页面是主页还是详情页
    function _detectPageType() {
      var result = {
        isDetailPage: false,
        isProfilePage: false,
        url: window.location.href,
        feedCount: 0
      };

      // 方法1：检查 URL 特征
      // 详情页 URL 通常包含视频相关参数
      var url = window.location.href;
      if (url.includes('oid=') || url.includes('nid=') || 
          url.includes('objectId=') || url.includes('nonceId=')) {
        result.isDetailPage = true;
        return result;
      }

      // 方法2：检查 DOM 中是否有 feed 容器（主页有 feed，详情页没有）
      var feedPattern = /id="(flow-feed-\d+)"/g;
      var fullHtml = document.documentElement.outerHTML;
      var matches = [...fullHtml.matchAll(feedPattern)];
      result.feedCount = matches.length;

      if (matches.length > 0) {
        result.isProfilePage = true;
        // 如果有多个 feed，认为是主页
        if (matches.length > 1) {
          result.isDetailPage = false;
        } else {
          // 只有一个 feed，可能是详情页中的推荐视频
          result.isDetailPage = false;
        }
      }

      // 方法3：检查 DOM 中是否有视频播放区域
      var hasVideoPlayer = document.querySelector('video') !== null;
      var hasLikeArea = document.querySelector('.like-area, [class*="like"]') !== null;

      if (hasVideoPlayer && hasLikeArea && matches.length === 0) {
        result.isDetailPage = true;
      }

      console.log('[API客户端] 页面检测结果:', result);
      return result;
    }
    // ========== 页面类型检测工具函数结束 ==========

    // ========== 重试机制工具函数 ==========
    var _RETRY_CONFIG = {
      maxRetries: 3,
      retryDelay: 1000,
      domRefreshDelay: 300
    };

    async function _waitForElement(checkFn, maxWait, pollInterval) {
      maxWait = maxWait || 3000;
      pollInterval = pollInterval || 500;
      var elapsed = 0;
      while (elapsed < maxWait) {
        if (window.__wx_parsers__) window.__wx_parsers__.refreshAllDom();
        var element = checkFn();
        if (element) return element;
        await _checkedDelay(pollInterval);
        elapsed += pollInterval;
      }
      return null;
    }

    async function _executeWithRetry(actionFn, actionName, maxRetries, retryDelay) {
      maxRetries = maxRetries || _RETRY_CONFIG.maxRetries;
      retryDelay = retryDelay || _RETRY_CONFIG.retryDelay;
      for (var attempt = 1; attempt <= maxRetries; attempt++) {
        console.log('[API客户端] ' + actionName + ' 第' + attempt + '次尝试');
        if (window.__wx_parsers__) window.__wx_parsers__.refreshAllDom();
        await _checkedDelay(_RETRY_CONFIG.domRefreshDelay);
        try {
          var result = await actionFn();
          if (result && (result.resultUnknown || result.retryable === false)) return result;
          if (result && result.success) {
            console.log('[API客户端] ' + actionName + ' 第' + attempt + '次尝试成功');
            return result;
          }
          console.log('[API客户端] ' + actionName + ' 第' + attempt + '次尝试失败:', result.message || result.error);
        } catch (err) {
          if (err.pageIdentityResult) return err.pageIdentityResult;
          if (mutationSubmitted) return Object.assign(_unknownMutation('提交后状态检查异常：' + err.message), { reason: 'post_submit_error' });
          console.error('[API客户端] ' + actionName + ' 第' + attempt + '次尝试异常:', err.message);
        }
        if (attempt < maxRetries) {
          console.log('[API客户端] ' + actionName + ' 等待' + retryDelay + 'ms后重试...');
          await _checkedDelay(retryDelay);
        }
      }
      // 所有重试都失败，收集 DOM 调试信息
      console.log('[API客户端] ' + actionName + ' 所有重试失败，收集 DOM 调试信息...');
      var domDebug = _collectDomDebugInfo();
      // 保存到全局变量，可在控制台直接访问 window.__domDebug__
      window.__domDebug__ = domDebug;
      console.log('[API客户端] DOM已保存到 window.__domDebug__，可直接在控制台查看');
      return {
        success: false,
        message: actionName + ' 已重试' + maxRetries + '次，仍失败',
        domDebug: domDebug
      };
    }

    // 收集原始 DOM 用于调试
    function _collectDomDebugInfo(scope) {
      scope = scope || document.documentElement;
      try {
        return {
          url: window.location.href,
          timestamp: new Date().toISOString(),
          html: scope.outerHTML || '' // 截断避免过大
        };
      } catch (err) {
        return { error: err.message, url: window.location.href };
      }
    }
    // ========== 重试机制工具函数结束 ==========

    // 内部函数：根据 videoTitle 查找匹配的 feed
    function _findFeedByTitle(targetTitle) {
      targetTitle = _normalizeText(targetTitle);
      console.log('[API客户端] _findFeedByTitle 开始匹配, targetTitle:', targetTitle);
      console.log('[API客户端] 目标标题长度:', targetTitle.length, '内容:', targetTitle.substring(0, 50));

      // 先检测页面类型
      var pageInfo = _detectPageType();

      // 【关键】如果当前是详情页（不是主页），直接返回 null
      // 因为详情页没有 flow-feed-* 容器，点赞按钮应该直接在整个页面中查找
      if (pageInfo.isDetailPage) {
        console.log('[API客户端] 当前在详情页，不使用 feed 匹配逻辑');
        return null;
      }

      // 获取页面完整 DOM
      var fullHtml = document.documentElement.outerHTML;
      // 清理 script 和 style
      fullHtml = fullHtml.replace(/<script[\s\S]*?<\/script>/gi, '');
      fullHtml = fullHtml.replace(/<style[\s\S]*?<\/style>/gi, '');

      // 匹配所有 flow-feed- 容器
      var feedPattern = /id="(flow-feed-\d+)"/g;
      var feedMatches = [...fullHtml.matchAll(feedPattern)];
      console.log('[API客户端] 找到 ' + feedMatches.length + ' 个 feed');

      if (feedMatches.length === 0) {
        console.log('[API客户端] 未找到 flow-feed-* 容器');
        return null;
      }

      // 遍历每个 feed，查找匹配的
      for (var i = 0; i < feedMatches.length; i++) {
        var feedId = feedMatches[i][1];
        var feedStart = feedMatches[i].index;
        var feedEnd = (i + 1 < feedMatches.length) ? feedMatches[i + 1].index : fullHtml.length;
        var feedHtml = fullHtml.substring(feedStart, feedEnd);

        // 提取视频标题（多种选择器尝试）
        var videoTitle = '';
        // 尝试 compute-node 类
        var titleMatch = feedHtml.match(/<div[^>]*class="[^"]*compute-node[^"]*"[^>]*>([^<]+)/);
        if (titleMatch) {
          videoTitle = _normalizeText(titleMatch[1]);
        }
        // 尝试其他可能的标题选择器
        if (!videoTitle) {
          titleMatch = feedHtml.match(/aria-label="([^"]+)"/);
          if (titleMatch) {
            videoTitle = _normalizeText(titleMatch[1]);
          }
        }

        console.log('[API客户端] Feed#' + (i + 1) + ' (' + feedId + '): ' + videoTitle.substring(0, 50));

        // 检查是否匹配（仅匹配 videoTitle）
        var titleOk = !targetTitle || videoTitle.includes(targetTitle);
        if (titleOk && videoTitle) {
          console.log('[API客户端] ✅ 匹配到 feed: id=' + feedId + ', index=' + i + ', title=' + videoTitle);
          // 缓存到全局（feedId 使用完整的 ID，不是数组索引）
          window.__wx_current_feed = {
            videoTitle: videoTitle,
            html: feedHtml,
            feedIndex: i,
            feedId: feedId  // 完整的 feed ID，如 "flow-feed-14897893608660801591"
          };
          return window.__wx_current_feed;
        }
      }

      console.log('[API客户端] ❌ 未找到匹配的 feed');
      return null;
    }

    // 等待页面稳定
    try {
      await _checkedDelay(500);
    } catch (identityError) {
      if (identityError.pageIdentityResult) return identityError.pageIdentityResult;
      throw identityError;
    }

    // 根据 target 确定选择器
    var selector = '';
    if (target === 'profile' || target === 'video') {
      selector = window.__wx_selectors__.like.unliked;
    } else if (target === 'comment') {
      selector = window.__wx_selectors__.comment.input;
    }

    // 使用 DOM Operator 执行操作
    if (!guardedMutation && window.__wx_dom_operator__ && typeof window.__wx_dom_operator__.execute === 'function') {
      var result = await window.__wx_dom_operator__.execute(action, selector, content, index);
      return {
        success: result.success || false,
        message: result.message || '',
        action: action,
        target: target,
        result: result
      };
    }

    // 备用方案：直接 DOM 操作
    try {
      // get_url 操作 - 获取当前页面 URL
      if (action === 'get_url') {
        console.log('[API客户端] get_url 请求');
        var urlResult = { success: true, message: '获取 URL 成功', url: window.location.href };
        // 只读诊断：区分详情页已连接和工具栏已挂载，渲染状态不影响 URL 回执。
        if (window.__sph_mac_feed) {
          try {
            var tools = document.querySelectorAll('#wx-feed-comment-icon, #wx-feed-copy-link-icon, #wx-feed-dom-icon, #wx-feed-store-snapshot-icon, #wx-feed-comment-snapshot-icon, #wx-feed-comment-count-icon');
            urlResult.toolbar_count = tools.length;
            urlResult.toolbar_rendered = Array.from(tools).filter(function (el) {
              return el.getClientRects().length && window.getComputedStyle(el).visibility === 'visible';
            }).length;
          } catch (_) {}
        }
        return urlResult;
      }

      // get_video_cards 操作 - 获取视频卡片列表
      if (action === 'get_video_cards') {
        console.log('[API客户端] get_video_cards 开始执行');
        var cards = [];
        // 获取视频卡片元素
        var cardElements = window.__wx_parsers__.getCardElements();
        console.log('[API客户端] 找到卡片数量:', cardElements.length);
        for (var i = 0; i < cardElements.length; i++) {
          var el = cardElements[i];
          var feedHtml = el.outerHTML;

          // 解析视频标题（normalize 去除空格换行）
          var videoTitle = _normalizeText(window.__wx_parsers__.parseTitle(feedHtml));

          cards.push({
            index: i,
            title: el.innerText.substring(0, 100),
            html: feedHtml,
            videoTitle: videoTitle
          });
        }
        // 缓存卡片数据供 enter_video 使用
        window.__wx_cached_cards = cards;
        return {
          success: true,
          count: cards.length,
          cards: cards,
          message: '找到 ' + cards.length + ' 个视频卡片'
        };
      }

      // ========== 搜索页操作 - 行业作品意向匹配 (task_type=1) ==========

      // scroll_search_to_bottom - 滚动搜索页到尽头
      if (action === 'scroll_search_to_bottom') {
        console.log('[API客户端] scroll_search_to_bottom 开始执行');

        var scrollContainer = document.querySelector('.search-result-page');
        if (!scrollContainer) {
          console.error('[API客户端] 未找到搜索页滚动容器 .search-result-page');
          return { success: false, message: '未找到搜索页滚动容器' };
        }

        var maxScrolls = 50; // 最多滚动次数
        var scrollDelay = 1500; // 每次滚动后等待时间
        var stableThreshold = 3; // 连续几次数量不变认为已到尽头
        var lastCount = 0;
        var stableCount = 0;

        // 优先使用 collector 中的数据量
        var getVideoCount = function() {
          var collector = window.__wx_channels_search_collector;
          if (collector && collector.feeds) {
            // 只计算 media 类型
            return collector.feeds.filter(function(f) { return f && f.type === 'media'; }).length;
          }
          return 0;
        };

        // 等待 collector 有初始数据（防止页面刚加载时 feeds=[] 导致提前终止）
        var waitForInitialData = async function() {
          var maxWait = 8000;
          var pollInterval = 500;
          var elapsed = 0;
          while (elapsed < maxWait) {
            var count = getVideoCount();
            if (count > 0) {
              console.log('[API客户端] 初始数据已就绪: ' + count + ' 个 (等待 ' + elapsed + 'ms)');
              return count;
            }
            await _checkedDelay(pollInterval);
            elapsed += pollInterval;
          }
          console.log('[API客户端] 等待初始数据超时，继续执行，当前: ' + getVideoCount() + ' 个');
          return getVideoCount();
        };

        var doScroll = async function() {
          // ★★★ 关键：等待 collector 有初始数据后再开始计数判断
          await waitForInitialData();
          var lastCount = getVideoCount();

          for (var i = 0; i < maxScrolls; i++) {
            var scrollHeight = scrollContainer.scrollHeight;
            scrollContainer.scrollTop = scrollHeight + 600;
            console.log('[API客户端] 滚动 #' + (i + 1) + ', scrollHeight: ' + scrollHeight);

            await _checkedDelay(scrollDelay);

            // 检查是否还有 loading
            var loading = scrollContainer.querySelector('.loading, [class*="loading"], [class*="spinner"]');
            if (loading) {
              // 等待 loading 消失
              var waitLoading = 0;
              while (waitLoading < 10) {
                await _checkedDelay(1000);
                loading = scrollContainer.querySelector('.loading, [class*="loading"], [class*="spinner"]');
                if (!loading) break;
                waitLoading++;
              }
            }

            // 检查 disabled 属性
            var disabled = scrollContainer.getAttribute('infinite-scroll-disabled');
            if (disabled === 'true' && !loading) {
              console.log('[API客户端] 已无更多数据 (disabled=true)');
              return { success: true, reason: 'no_more_data', scrollCount: i + 1 };
            }

            // 检查 collector 中的视频数量
            var currentCount = getVideoCount();
            console.log('[API客户端] 当前视频数量 (collector): ' + currentCount);

            if (currentCount === lastCount) {
              stableCount++;
              if (stableCount >= stableThreshold) {
                console.log('[API客户端] 连续 ' + stableCount + ' 次数量不变，已到尽头');
                return { success: true, reason: 'stable', scrollCount: i + 1, totalCards: currentCount };
              }
            } else {
              stableCount = 0;
              lastCount = currentCount;
            }
          }
          return { success: true, reason: 'max_scrolls', scrollCount: maxScrolls, totalCards: lastCount };
        };

        var scrollResult = await doScroll();

        // ★★★ 滚动结束后，将 collector 中的完整数据缓存，供 fetch_search_video_cards 直接消费
        var collector = window.__wx_channels_search_collector;
        if (collector && collector.feeds && collector.feeds.length > 0) {
          var cached = [];

          collector.feeds.forEach(function(f) {
            if (!f || f.type !== 'media') return;

            // 提取作者信息
            var authorNickname = '';
            var authorUsername = '';
            var authorData = f.author || f.contact || f.authorInfo || {};
            authorNickname = authorData.nickname || authorData.name || '';
            authorUsername = authorData.username || authorData.id || '';

            cached.push({
              index: cached.length,
              title: (f.content && f.content.title) || f.title || '',
              videoTitle: (f.content && f.content.title) || f.title || '',
              nickname: authorNickname,
              username: authorUsername,
              author_name: authorNickname,
              feed_id: (f.content && f.content.id) || f.id || '',
              html: (f.content && f.content.html) ? f.content.html.substring(0, 500) : ''
            });
          });
          window.__wx_cached_cards = cached;
          console.log('[API客户端] 滚动结束，缓存 ' + cached.length + ' 个视频到 __wx_cached_cards');
        }

        return scrollResult;
      }

      // fetch_search_video_cards - 采集搜索页"动态"Tab下的视频卡片
      if (action === 'fetch_search_video_cards') {
        console.log('[API客户端] fetch_search_video_cards 开始执行');

        // 使用 scroll 阶段缓存的数据
        if (window.__wx_cached_cards && window.__wx_cached_cards.length > 0) {
          console.log('[API客户端] 使用 scroll 缓存: ' + window.__wx_cached_cards.length + ' 个视频');
          return {
            success: true,
            videos: window.__wx_cached_cards,
            count: window.__wx_cached_cards.length,
            message: '使用缓存，找到 ' + window.__wx_cached_cards.length + ' 个视频'
          };
        }

        // 无缓存时返回空（说明没有执行过滚动或滚动失败）
        console.log('[API客户端] 无缓存数据，请先执行 scroll_search_to_bottom');
        return {
          success: false,
          videos: [],
          count: 0,
          message: '无缓存数据，请先执行 scroll_search_to_bottom'
        };
      }

      // ========== 作者页操作 - 作者作品意向匹配 (task_type=2) ==========

      // scroll_author_to_bottom - 单次步进滚动，返回当前 DOM 卡片数量
      if (action === 'scroll_author_to_bottom') {
        console.log('[API客户端] scroll_author_to_bottom 开始执行');

        if (!window.location.pathname.includes('/pages/profile') && !window.location.pathname.includes('/pages/lite/profile')) {
          return { success: false, message: '当前不在作者页' };
        }

        // 确认视频 tab 处于激活状态
        var activeTab = document.querySelector('.tabs .tab--active');
        if (activeTab && !activeTab.textContent.includes('视频')) {
          var allTabs = document.querySelectorAll('.tabs .tab');
          var videoTab = null;
          for (var ti = 0; ti < allTabs.length; ti++) {
            if (allTabs[ti].textContent.includes('视频')) {
              videoTab = allTabs[ti];
              break;
            }
          }
          if (videoTab) {
            videoTab.click();
            await new Promise(function(r) { setTimeout(r, 2000); });
          }
        }

        // 多层兜底查找滚动容器
        function findScrollableContainer() {
          var candidates = [
            document.querySelector('.page-profile > .content'),
            document.querySelector('.page-profile'),
            document.querySelector('.membership-content'),
            document.querySelector('.membership-content__bd'),
            document.documentElement,
            document.body
          ];
          for (var ci = 0; ci < candidates.length; ci++) {
            var el = candidates[ci];
            if (el && el.scrollHeight > el.clientHeight) {
              return el;
            }
          }
          return document.querySelector('.page-profile > .content') || document.documentElement;
        }

        var scroller = findScrollableContainer();
        var SCROLL_STEP = Math.floor(window.innerHeight * 0.8);

        // 执行一次步进滚动
        var prevTop = scroller.scrollTop;
        var prevCards = document.querySelectorAll('.card-wrp').length;
        scroller.scrollTop = prevTop + SCROLL_STEP;
        window.scrollBy(0, SCROLL_STEP);

        console.log('[API客户端] 滚动 ' + prevTop + ' -> ' + scroller.scrollTop + ', cards before: ' + prevCards);

        // 等待加载（减少等待时间以减轻服务器压力）
        await new Promise(function(res) { setTimeout(res, 500); });

        var wc = 0;
        while (wc < 10) {
          var loading = scroller.querySelector('.loading, [class*="loading"], [class*="spinner"]');
          if (!loading) break;
          await new Promise(function(res) { setTimeout(res, 500); });
          wc++;
        }

        var currentCards = document.querySelectorAll('.card-wrp').length;
        var disabled = scroller.getAttribute('infinite-scroll-disabled');

        console.log('[API客户端] scroll_author_to_bottom 返回: cards=' + currentCards + ', disabled=' + disabled);

        return {
          success: true,
          totalCards: currentCards,
          loaded: currentCards > prevCards,
          noMore: disabled === 'true'
        };
      }

      // fetch_author_video_cards - 采集作者页视频卡片列表
      if (action === 'fetch_author_video_cards') {
        console.log('[API客户端] fetch_author_video_cards 开始执行');

        var cards = document.querySelectorAll('.card-grid .card-wrp');
        if (!cards || cards.length === 0) {
          console.log('[API客户端] 未找到作者页视频卡片');
          return { success: false, videos: [], count: 0, message: '未找到视频卡片' };
        }

        console.log('[API客户端] 找到 ' + cards.length + ' 个作者页视频卡片');

        var authorVideos = [];
        cards.forEach(function(card, idx) {
          var clickBox = card.querySelector('.click-box');

          // 提取标题
          var titleEl = card.querySelector('.title');
          var title = titleEl ? (titleEl.getAttribute('title') || titleEl.textContent || '').trim() : '';

          // 提取作者昵称
          var nicknameEl = card.querySelector('.nickname');
          var nickname = nicknameEl ? (nicknameEl.textContent || '').trim() : '';

          // 提取统计数据（点赞/评论/转发）
          var statsEl = card.querySelector('.stats, [class*="stats"]');
          var statsText = statsEl ? (statsEl.textContent || '').trim() : '';

          // 提取封面图
          var coverEl = card.querySelector('.cover, [class*="cover"] img, video');
          var coverUrl = '';
          if (coverEl) {
            coverUrl = coverEl.src || coverEl.getAttribute('data-src') || '';
          }

          authorVideos.push({
            index: idx,
            title: title,
            nickname: nickname,
            stats: statsText,
            coverUrl: coverUrl,
            clickable: !!clickBox
          });
        });

        console.log('[API客户端] 解析出 ' + authorVideos.length + ' 个视频信息');

        // 缓存供 enter_video 使用
        window.__wx_author_cached_cards = authorVideos;

        return {
          success: true,
          videos: authorVideos,
          count: authorVideos.length,
          message: '找到 ' + authorVideos.length + ' 个视频'
        };
      }

      // click_search_video_card - 点击搜索结果中的视频卡片
      // 策略：在"动态"区块内获取卡片
      if (action === 'click_search_video_card') {
        var cardIndex = body.index || 0;
        console.log('[API客户端] click_search_video_card 开始执行, index:', cardIndex);

        await _checkedDelay(800);

        var validCards = [];

        // 策略：在"动态"区块内获取卡片
        var dongtaiBlock = null;
        var resBlocks = document.querySelectorAll('.res-block');

        for (var rbi = 0; rbi < resBlocks.length; rbi++) {
          var block = resBlocks[rbi];
          var titleEl = block.querySelector('.block-title .title');
          var titleText = titleEl ? (titleEl.innerText || '').trim() : '';

          if (titleText === '动态') {
            dongtaiBlock = block;
            console.log('[API客户端] 找到"动态"区块');
            break;
          }
        }

        if (dongtaiBlock) {
          var cardGrid = dongtaiBlock.querySelector('.card-grid');
          if (cardGrid) {
            var cardWrps = cardGrid.querySelectorAll(':scope > .card-wrp');
            console.log('[API客户端] 动态区块找到 ' + cardWrps.length + ' 个卡片');

            for (var ci = 0; ci < cardWrps.length; ci++) {
              var cardWrp = cardWrps[ci];
              if (cardWrp.querySelector('.account-card, [ml-key="search-account-card"], [ml-key="search-live-card"]')) {
                continue;
              }
              var clickBox = cardWrp.querySelector('.click-box');
              if (clickBox) {
                validCards.push(clickBox);
              }
            }
            console.log('[API客户端] 有效卡片: ' + validCards.length);
          }
        }

        // 备用：直接获取所有 object-card 的 click-box
        if (validCards.length === 0) {
          var objectCards = document.querySelectorAll('.object-card');
          for (var oi = 0; oi < objectCards.length; oi++) {
            var card = objectCards[oi];
            var clickBox = card.closest('.click-box');
            if (clickBox) {
              validCards.push(clickBox);
            }
          }
          console.log('[API客户端] 备用 object-card 找到 ' + validCards.length + ' 个');
        }

        console.log('[API客户端] 最终有效卡片: ' + validCards.length);

        if (cardIndex < validCards.length) {
          var targetEl = validCards[cardIndex];
          console.log('[API客户端] 点击卡片 #' + cardIndex);

          var titleEl = targetEl.querySelector('.info-box .title, [class*="title"]');
          var title = titleEl ? (titleEl.innerText || '').trim() : '无标题';
          console.log('[API客户端] 卡片标题: ' + title.substring(0, 50));

          targetEl.scrollIntoView({ behavior: 'smooth', block: 'center' });
          await _checkedDelay(500);

          targetEl.click();
          console.log('[API客户端] 点击完成');

          return {
            success: true,
            message: '卡片已点击',
            index: cardIndex
          };
        }

        console.error('[API客户端] 未找到索引 ' + cardIndex + ' 的卡片');
        return { success: false, message: '未找到可点击的视频元素' };
      }

      // find_feed 操作 - 根据 videoTitle 查找对应的 feed DOM
      if (action === 'find_feed') {
        var targetTitle = _normalizeText(body.videoTitle);
        var feedResult = _findFeedByTitle(targetTitle);

        if (feedResult) {
          return {
            success: true,
            feedHtml: feedResult.html,
            videoTitle: feedResult.videoTitle,
            feedIndex: feedResult.feedIndex,
            feedId: feedResult.feedId,
            message: '找到匹配的 feed #' + (feedResult.feedIndex + 1) + ' (id: ' + feedResult.feedId + ')'
          };
        }
        return { success: false, message: '未找到匹配的 feed', feedHtml: '', feedIndex: -1 };
      }

      // do_like 操作 - 执行点赞（带重试机制）
      if (action === 'do_like') {
        var targetTitle = body.videoTitle ? _normalizeText(body.videoTitle) : '';
        console.log('[API客户端] do_like 开始, targetTitle:', targetTitle);

        // 【关键】先检测页面类型，确保在详情页执行操作
        var pageInfo = _detectPageType();
        console.log('[API客户端] 当前页面类型检测:', pageInfo);

        // 如果检测到是主页，报告警告但继续尝试（可能主页还没完全关闭）
        if (pageInfo.isProfilePage && !pageInfo.isDetailPage) {
          console.warn('[API客户端] ⚠️ 检测到可能仍在主页，等待页面切换...');
          // 等待页面稳定
          await _checkedDelay(2000);
          // 重新检测
          pageInfo = _detectPageType();
          console.log('[API客户端] 重新检测页面类型:', pageInfo);
        }

        var likeAttempt = async function() {
          var scope = self.getPlaybackScope();
          if (!scope) return { success: false, retryable: false, message: '当前播放区域未就绪' };
          var area = scope.querySelector('.bottom-area') || scope;
          if (window.__wx_parsers__.isLiked(area)) {
            return { success: true, isLiked: true, message: '该视频已点赞' };
          }
          var likeBtn = window.__wx_parsers__.getUnlikeBtn(area);
          var useMenu = !likeBtn;
          if (useMenu) {
            likeBtn = await _openFeedMenuItem(scope, '推荐视频');
            // 展开期间推荐状态可能已经更新，绝不能点击“取消推荐”。
            if (window.__wx_parsers__.isLiked(area)) {
              return { success: true, isLiked: true, message: '该视频已点赞' };
            }
          }
          if (!likeBtn || !area.contains(likeBtn)) return { success: false, message: '未找到当前作品点赞按钮' };
          _assertActionIdentity();
          mutationSubmitted = true;
          if (!useMenu) {
            try {
              likeBtn.dispatchEvent(new MouseEvent('pointerdown', { bubbles: true, cancelable: true, view: window }));
              _assertActionIdentity();
              likeBtn.dispatchEvent(new MouseEvent('mousedown', { bubbles: true, cancelable: true, view: window }));
              _assertActionIdentity();
              likeBtn.dispatchEvent(new MouseEvent('pointerup', { bubbles: true, cancelable: true, view: window }));
              _assertActionIdentity();
              likeBtn.dispatchEvent(new MouseEvent('mouseup', { bubbles: true, cancelable: true, view: window }));
            } catch(e) { if (e.pageIdentityResult) throw e; }
          }
          _assertActionIdentity();
          likeBtn.click();
          return await _confirmMutation(function() {
            var currentScope = self.getPlaybackScope();
            var currentArea = currentScope && currentScope.querySelector('.bottom-area');
            return !!currentScope && window.__wx_parsers__.isLiked(currentArea || currentScope);
          }, 'isLiked', '点赞状态已确认');
        };

        return await _executeWithRetry(likeAttempt, 'do_like');
      }

      // do_follow 操作 - 执行关注（带重试机制）
      if (action === 'do_follow') {
        var targetTitle = body.videoTitle ? _normalizeText(body.videoTitle) : '';
        console.log('[API客户端] do_follow 开始, targetTitle:', targetTitle);

        // 【关键】先检测页面类型，确保在详情页执行操作
        var pageInfoFollow = _detectPageType();
        console.log('[API客户端] do_follow 页面类型检测:', pageInfoFollow);

        // 如果检测到是主页，报告警告
        if (pageInfoFollow.isProfilePage && !pageInfoFollow.isDetailPage) {
          console.warn('[API客户端] ⚠️ 检测到可能仍在主页（do_follow）');
        }

        var followAttempt = async function() {
          var scope = self.getPlaybackScope();
          if (!scope) return { success: false, retryable: false, message: '当前播放区域未就绪' };
          var area = scope.querySelector('.bottom-area') || scope;
          if (window.__wx_parsers__.isFollowed(area)) {
            return { success: true, isFollowed: true, message: '该作者已关注' };
          }
          var followBtn = window.__wx_parsers__.getFollowBtn(area);
          if (!followBtn || !area.contains(followBtn)) return { success: false, message: '未找到当前作品关注按钮' };
          _assertActionIdentity();
          mutationSubmitted = true;
          followBtn.click();
          return await _confirmMutation(function() {
            var currentScope = self.getPlaybackScope();
            var currentArea = currentScope && currentScope.querySelector('.bottom-area');
            return !!currentScope && window.__wx_parsers__.isFollowed(currentArea || currentScope);
          }, 'isFollowed', '关注状态已确认');
        };

        return await _executeWithRetry(followAttempt, 'do_follow');
      }

      // do_follow_on_profile 操作 - 在主页执行关注（用于用户无视频时）
      if (action === 'do_follow_on_profile' || action === 'get_profile_status') {
        console.log('[API客户端] do_follow_on_profile 开始');

        function isProfileFollowed(text) {
          return /已关注|互相关注/.test(text || '');
        }
        function findProfileFollowButton() {
          var containers = [document.querySelector('.opr-area'), document.querySelector('.floating-avatar-area'), document];
          for (var ci = 0; ci < containers.length; ci++) {
            if (!containers[ci]) continue;
            var buttons = containers[ci].querySelectorAll('button');
            for (var bi = 0; bi < buttons.length; bi++) {
              var text = (buttons[bi].innerText || buttons[bi].textContent || '').trim();
              if (text === '关注' || isProfileFollowed(text)) return buttons[bi];
            }
          }
          return null;
        }
        var followAttempt = async function() {
          var button = findProfileFollowButton();
          if (!button) return { success: false, message: '未找到主页关注按钮' };
          var followed = isProfileFollowed(button.innerText || button.textContent);
          if (action === 'get_profile_status') return { success: true, isFollowed: followed };
          if (followed) return { success: true, isFollowed: true, message: '该作者已关注' };
          _assertActionIdentity();
          mutationSubmitted = true;
          button.click();
          return await _confirmMutation(function() {
            var current = findProfileFollowButton();
            return current && isProfileFollowed(current.innerText || current.textContent);
          }, 'isFollowed', '主页关注状态已确认');
        };

        return await _executeWithRetry(followAttempt, 'do_follow_on_profile');
      }

      // do_comment 操作 - 执行评论（带重试机制）
      if (action === 'do_comment') {
        var commentText = body.content || '';
        if (!commentText.trim()) {
          return { success: false, isCommented: false, retryable: false, reason: 'empty_comment', message: '评论内容为空，未发送' };
        }

        // 【关键】先检测页面类型，确保在详情页执行操作
        var pageInfoComment = _detectPageType();
        console.log('[API客户端] do_comment 页面类型检测:', pageInfoComment);

        // 如果检测到是主页，报告警告并清除缓存的 feedId
        if (pageInfoComment.isProfilePage && !pageInfoComment.isDetailPage) {
          console.warn('[API客户端] ⚠️ 检测到可能仍在主页（do_comment），清除缓存的 feedId');
          // 清除缓存，避免使用主页的 feedId
          window.__wx_current_feed = null;
        }

        var commentStarted = Date.now();
        var commentAttemptNumber = 0;
        var commentSubmitted = false;
        var commentClickCompleted = false;
        var commentStage = 'initial';
        var commentInput = null;
        function getCommentRestrictionResult() {
          // 每次查询实时 DOM；支持账号级风控、作者级门槛限制及通用弹窗拦截。
          var riskWarning = '操作太频繁，请稍后再试。检测到你的账号多次发布相似评论，恶意灌水可能被禁言处罚。';
          var authorWarning = '作者已设置关注7天以上才可评论';

          var candidates = Array.prototype.slice.call(document.querySelectorAll(
            '.weui-dialog, .weui-desktop-dialog, .dialog__content, [role="dialog"], [role="alertdialog"]'
          ));
          // 兼容没有语义属性的弹窗：从“我知道了”控件向上查找完整提示容器。
          var controls = document.querySelectorAll('button, a, [role="button"], .weui-dialog__btn, .weui-btn');
          for (var ci = 0; ci < controls.length; ci++) {
            if (_normalizeText(controls[ci].textContent) !== '我知道了') continue;
            var parent = controls[ci].parentElement;
            for (var depth = 0; parent && parent !== document.body && depth < 5; depth++, parent = parent.parentElement) {
              if (candidates.indexOf(parent) === -1) candidates.push(parent);
            }
          }
          for (var di = 0; di < candidates.length; di++) {
            var dialog = candidates[di];
            var btn = dialog.querySelector('.weui-dialog__btn, [role="button"], a, button');
            var btnText = btn ? _normalizeText(btn.textContent) : '';
            var text = _normalizeText(dialog.textContent);
            if (btnText !== '我知道了' && text.indexOf('我知道了') === -1) continue;
            if (!dialog.getClientRects().length) continue;

            var visible = true;
            for (var ancestor = dialog; ancestor; ancestor = ancestor.parentElement) {
              var style = window.getComputedStyle(ancestor);
              if (ancestor.hidden || style.display === 'none' || style.visibility === 'hidden' || style.visibility === 'collapse') {
                visible = false;
                break;
              }
            }
            if (visible) {
              // 提取弹窗正文（优先取 .weui-dialog__bd，兜底从完整文本中剔除按钮字样）
              var bdEl = dialog.querySelector('.weui-dialog__bd');
              var dialogText = bdEl ? _normalizeText(bdEl.textContent) : _normalizeText(dialog.textContent).replace(/我知道了/g, '').trim();

              // 【情况 1：严重账号风控】
              if (dialogText.indexOf('操作太频繁') !== -1 || dialogText.indexOf('恶意灌水') !== -1 || dialogText.indexOf('禁言处罚') !== -1) {
                logCommentStage('comment_restricted');
                return { success: false, isCommented: false, retryable: false, reason: 'comment_restricted', message: dialogText || riskWarning };
              }

              // 【情况 2：作者设置关注7天限制】
              if (dialogText.indexOf(authorWarning) !== -1) {
                logCommentStage('author_restricted');
                return { success: false, isCommented: false, retryable: false, reason: 'author_restricted', message: authorWarning };
              }

              // 【情况 3：兜底异常拦截】出现弹窗且包含“我知道了”，统一定性为发评被拦截
              logCommentStage('dialog_intercepted');
              return { success: false, isCommented: false, retryable: false, reason: 'dialog_intercepted', message: dialogText || '评论被系统弹窗拦截' };
            }
          }
          return null;
        }
        function getCommentDisabledResult() {
          // 只匹配评论面板的可见状态提示，避免把评论正文或隐藏旧面板误判为关闭评论。
          var notices = document.querySelectorAll('.comment-panel .text-center.text-fg-3');
          for (var noticeIndex = 0; noticeIndex < notices.length; noticeIndex++) {
            var notice = notices[noticeIndex];
            if ((notice.textContent || '').trim() !== '作者已关闭评论' || !notice.getClientRects().length) continue;
            var visible = true;
            for (var ancestor = notice; ancestor; ancestor = ancestor.parentElement) {
              var style = window.getComputedStyle(ancestor);
              if (ancestor.hidden || style.display === 'none' || style.visibility === 'hidden' || style.visibility === 'collapse') {
                visible = false;
                break;
              }
            }
            if (visible) {
              logCommentStage('comments_disabled');
              return { success: false, isCommented: false, retryable: false, reason: 'comments_disabled', message: '作者已关闭评论' };
            }
          }
          return null;
        }
        function logCommentStage(stage, details) {
          commentStage = stage;
          __api_log('INF', '[CommentOperation]', {
            operation_id: body.operation_id || '', request_id: requestId,
            stage: stage, attempt: commentAttemptNumber,
            elapsed_ms: Date.now() - commentStarted, page: window.location.pathname,
            details: details || {}
          });
        }
        var commentAttempt = async function() {
          // A click may have sent the comment even if a later DOM read throws.
          if (commentSubmitted) return { success: false, resultUnknown: true, message: '评论已点击发送，结果待核实' };
          commentAttemptNumber++;
          logCommentStage('attempt');
          var disabledResult = getCommentDisabledResult();
          if (disabledResult) return disabledResult;
          var scope = self.getPlaybackScope();
          if (!scope) return { success: false, retryable: false, message: '当前播放区域未就绪' };
          // 面板已展开时直接复用输入框，小窗此时可能没有独立的评论入口。
          commentInput = window.__wx_parsers__.getCommentInput();
          var commentBtn = !commentInput && window.__wx_parsers__.getCommentBtn(scope);
          if (!commentInput && !commentBtn) {
            commentBtn = await _openFeedMenuItem(scope, '评论');
            commentInput = window.__wx_parsers__.getCommentInput();
          }
          if (!commentInput) {
            if (!commentBtn || !scope.contains(commentBtn)) {
              logCommentStage('comment_button_missing');
              return { success: false, message: '未找到评论按钮' };
            }
            logCommentStage('comment_button_found', { visible: true, menu: commentBtn.getAttribute('role') === 'menuitem' });
            _assertActionIdentity();
            commentBtn.click();
            await _checkedDelay(3000);
          }

          window.__wx_parsers__.refreshAllDom();
          await _checkedDelay(1000);

          // 轮询查找输入框
          commentInput = null;
          var pollMax = 5;
          var pollDelay = 800;
          for (var pollI = 0; pollI < pollMax; pollI++) {
            disabledResult = getCommentDisabledResult();
            if (disabledResult) return disabledResult;
            commentInput = window.__wx_parsers__.getCommentInput();
            if (commentInput) {
              console.log('[API客户端] 第' + (pollI + 1) + '次轮询找到评论输入框');
              break;
            }
            window.__wx_parsers__.refreshAllDom();
            await _checkedDelay(pollDelay);
          }

          disabledResult = getCommentDisabledResult();
          if (disabledResult) return disabledResult;
          if (!commentInput) {
            var placeholders = Array.prototype.filter.call(document.querySelectorAll(window.__wx_selectors__.comment.placeholder),
              function(el) { return window.__wx_parsers__.isVisibleControl(el); });
            var placeholder = placeholders.length === 1 ? placeholders[0] : null;
            if (placeholder) {
              console.log('[API客户端] textarea 未就绪，点击占位符触发渲染');
              _assertActionIdentity();
              placeholder.click();
              await _checkedDelay(1500);
              commentInput = window.__wx_parsers__.getCommentInput();
            }
          }

          disabledResult = getCommentDisabledResult();
          if (disabledResult) return disabledResult;
          if (!commentInput) {
            logCommentStage('input_missing');
            console.log('[API客户端] 未找到评论输入框，检查页面状态...');
            await _checkedDelay(2000);
            var commentBtns = document.querySelectorAll('[aria-label^="评论"]');
            if (commentBtns.length === 0) {
              return { success: false, message: '评论输入框未找到，页面状态已变化，未发送评论' };
            }
            return { success: false, message: '未找到评论输入框' };
          }

          logCommentStage('input_found');
          console.log('[API客户端] 找到评论输入框');
          commentInput.focus();
          await _checkedDelay(200);

          _assertActionIdentity();
          var nativeInputValueSetter = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value').set;
          nativeInputValueSetter.call(commentInput, commentText);
          commentInput.dispatchEvent(new Event('input', { bubbles: true }));
          commentInput.dispatchEvent(new Event('change', { bubbles: true }));
          commentInput.dispatchEvent(new Event('keydown', { bubbles: true, cancelable: true }));
          commentInput.dispatchEvent(new Event('keyup', { bubbles: true, cancelable: true }));
          commentInput.dispatchEvent(new InputEvent('input', { bubbles: true, inputType: 'insertText', data: commentText }));

          await _checkedDelay(800);

          window.__wx_parsers__.refreshAllDom();
          await _checkedDelay(1000);

          var sendBtn = null;
          for (var pollJ = 0; pollJ < pollMax; pollJ++) {
            disabledResult = getCommentDisabledResult();
            if (disabledResult) return disabledResult;
            sendBtn = window.__wx_parsers__.getSendBtn(commentInput);
            if (sendBtn) {
              console.log('[API客户端] 第' + (pollJ + 1) + '次轮询找到发送按钮');
              break;
            }
            await _checkedDelay(pollDelay);
          }

          disabledResult = getCommentDisabledResult();
          if (disabledResult) return disabledResult;
          if (sendBtn) {
            if (!commentInput.isConnected || !window.__wx_parsers__.isVisibleControl(commentInput) ||
                commentInput.value !== commentText || !sendBtn.isConnected ||
                window.__wx_parsers__.getSendBtn(commentInput) !== sendBtn) {
              return { success: false, retryable: false, reason: 'comment_form_changed', message: '发送前评论输入框变化，未发送' };
            }
            _assertActionIdentity();
            mutationSubmitted = true;
            commentSubmitted = true;
            logCommentStage('send_click');
            _assertActionIdentity();
            sendBtn.click();
            commentClickCompleted = true;
            for (var restrictionCheck = 0; restrictionCheck < 5; restrictionCheck++) {
              await _checkedDelay(1000);
              var restrictionResult = getCommentRestrictionResult();
              if (restrictionResult) return restrictionResult;
            }
            // 按用户约定，以完成填写和发送点击作为提交成功；原输入框可能随组件关闭被销毁。
            return { success: true, isCommented: true, confirmation: 'submitted', message: '评论已填写并点击发送' };
          }


          logCommentStage('send_button_missing');
          console.log('[API客户端] 未找到发送按钮，尝试检测评论是否已发出...');
          var commentBtnsAfter = document.querySelectorAll('[aria-label^="评论"]');
          if (commentBtnsAfter.length === 0) {
            return { success: false, message: '未找到发送按钮，页面状态已变化，未发送评论' };
          }
          console.log('[API客户端] 评论浮层未关闭，评论未发出');
          return { success: false, message: '未找到发送按钮，评论未发出' };
        };

        var commentResult;
        try {
          commentResult = await _executeWithRetry(commentAttempt, 'do_comment');
        } catch (commentError) {
          if (!commentSubmitted) throw commentError;
          commentResult = commentError.pageIdentityResult || {
            success: false, resultUnknown: true, reason: 'comment_post_send_error',
            message: '评论发送后检查异常：' + commentError.message
          };
        }
        var knownInterceptions = ['comment_restricted', 'author_restricted', 'dialog_intercepted'];
        if (commentSubmitted && !commentResult.success && knownInterceptions.indexOf(commentResult.reason) === -1) {
          commentResult = Object.assign({}, commentResult, { success: false, resultUnknown: true, retryable: false });
        }
        commentResult.diagnostics = {
          stage: commentStage, attempt: commentAttemptNumber, submitted: commentSubmitted,
          click_completed: commentClickCompleted,
          input_connected: !!(commentInput && commentInput.isConnected),
          input_empty: !!(commentInput && !commentInput.value.trim()),
          work_id: actionIdentity.work_id || '', elapsed_ms: Date.now() - commentStarted
        };
        logCommentStage('finished', { success: commentResult.success, result_unknown: !!commentResult.resultUnknown });
        return commentResult;
      }

      // get_comment_count 操作 - 从 Pinia Store 获取当前视频的评论总数
      if (action === 'get_comment_count') {
        var countPage = body.page_instance_id || this.commentPageInstance();
        var countUrl = body.url || window.location.href;
        var currentWork = function() {
          var profile = window.__wx_channels_store__ && window.__wx_channels_store__.profile;
          return String((profile && profile.id) || '');
        };
        var countWork = body.work_id || currentWork();
        var countFailure = function(reason, message) {
          return {
            success: false, ready: false, reason: reason, message: message,
            work_id: currentWork(), page_instance_id: self.commentPageInstance(),
            source: 'comment_panel'
          };
        };
        var countIdentityError = function() {
          if (self.commentPageInstance() !== countPage || window.location.href !== countUrl) {
            return countFailure('page_changed', '评论总数所属页面已变化');
          }
          var work = currentWork();
          if (countWork && work !== countWork) {
            return countFailure('work_mismatch', '评论总数所属作品已变化');
          }
          if (!work) return countFailure('work_not_ready', '当前作品身份尚未就绪');
          countWork = work;
          return null;
        };
        var readCommentCount = function() {
          var identityError = countIdentityError();
          if (identityError) return identityError;
          try {
            var app = document.querySelector('[data-v-app]') || document.getElementById('app');
            var vue = app && (app.__vue__ || app.__vueParentComponent || (app._vnode && app._vnode.component));
            var appContext = vue && (vue.appContext || (vue.ctx && vue.ctx.appContext));
            var globalProperties = appContext && appContext.config && appContext.config.globalProperties;
            var pinia = globalProperties && globalProperties.$pinia;
            if (!pinia || !pinia._s) {
              return countFailure('pinia_not_ready', '评论 Store 尚未就绪');
            }

            // 只采用评论 Store 自身属于当前作品的候选，重复引用同一 Store 不算歧义。
            var candidates = [];
            pinia._s.forEach(function(store) {
              if (!store) return;
              var state = store.$state || store;
              var containers = [store, state, store.home, state.home];
              containers.forEach(function(container) {
                var flow = container && container.flowCommentList;
                if (!flow || !flow.feed || String(flow.feed.id || '') !== countWork) return;
                if (container.feed && String(container.feed.id || '') !== countWork) return;
                if (candidates.indexOf(flow) === -1) candidates.push(flow);
              });
            });
            if (candidates.length !== 1) {
              return countFailure(candidates.length ? 'ambiguous_store' : 'count_not_ready',
                candidates.length ? '当前作品存在多个评论 Store，无法确认总数' : '当前作品的评论 Store 尚未就绪');
            }
            var flow = candidates[0];
            var rawCount = flow.commentCount;
            var commentCount = typeof rawCount === 'number' ||
              (typeof rawCount === 'string' && rawCount.trim()) ? Number(rawCount) : NaN;
            var dataList = flow.dataList;
            var items = dataList && dataList.items;
            var loaded = dataList && dataList.fetching === false && Array.isArray(items) &&
              (items.length > 0 || dataList.noMore === true);
            var profile = window.__wx_channels_store__ && window.__wx_channels_store__.profile;
            var validZero = loaded && items.length === 0 && dataList.noMore === true &&
              !(Number(flow.feed.commentCount) > 0) && !(Number(profile.commentCount) > 0);
            if (!Number.isSafeInteger(commentCount) || commentCount < 0 || !loaded ||
              (commentCount === 0 && !validZero)) {
              return countFailure('count_not_ready', '评论总数缺失、无效或首批评论尚未加载完成');
            }
            identityError = countIdentityError();
            if (identityError) return identityError;
            return {
              success: true, ready: true, count: commentCount,
              work_id: countWork, page_instance_id: self.commentPageInstance(),
              source: 'comment_panel'
            };
          } catch (e) {
            console.error('[API客户端] get_comment_count 异常:', e);
            return countFailure('count_not_ready', '读取评论总数失败：' + e.message);
          }
        };

        // 总数探查只读 Store，不走全页 DOM 解析或启动滚动采集。
        var panelAttempted = false;
        var countResult;
        for (var countAttempt = 1; countAttempt <= 3; countAttempt++) {
          console.log('[API客户端] get_comment_count 第' + countAttempt + '次尝试');
          countResult = readCommentCount();
          if (countResult.success || countResult.reason === 'page_changed' ||
            countResult.reason === 'work_mismatch') return countResult;
          if (countAttempt < 3) {
            if (!panelAttempted && countResult.reason === 'count_not_ready' &&
              typeof window.__try_open_feed_comment_panel === 'function') {
              panelAttempted = true;
              try { window.__try_open_feed_comment_panel(); }
              catch (e) { console.warn('[API客户端] 打开原生评论面板失败:', e); }
            }
            await _checkedDelay(1000);
          }
        }
        return countResult;
      }

      // do_like_comment 操作 - 在评论区定位指定评论并点赞
      if (action === 'do_like_comment') {
        var targetContent = body.content || '';
        console.log('[API客户端] do_like_comment 开始, targetContent:', targetContent);

        var likeCommentAttempt = async function() {
          if (!targetContent) {
            return { success: false, message: '评论内容为空' };
          }

          // 在评论区列表中遍历查找匹配的评论行
          var selectors = [
            '.comment-list .comment-row',
            '.comment-list .comment-item',
            '[class*="comment-list"] > [class*="comment"]',
            '.comment-panel .comment-item'
          ];

          var commentRows = [];
          for (var si = 0; si < selectors.length; si++) {
            var nodes = document.querySelectorAll(selectors[si]);
            if (nodes && nodes.length > 0) {
              for (var ni = 0; ni < nodes.length; ni++) {
                commentRows.push(nodes[ni]);
              }
            }
          }

          if (commentRows.length === 0) {
            console.log('[API客户端] do_like_comment: 未找到评论行');
            return { success: false, message: '未找到评论列表' };
          }

          console.log('[API客户端] do_like_comment: 找到 ' + commentRows.length + ' 条评论');

          // 遍历每条评论，找匹配的内容
          for (var i = 0; i < commentRows.length; i++) {
            var row = commentRows[i];
            var rowText = (row.textContent || '').replace(/[\s\n\r]+/g, ' ').trim();

            // 全文匹配（包含目标内容）
            if (rowText.indexOf(targetContent) !== -1) {
              console.log('[API客户端] do_like_comment: 定位到目标评论 #' + i);

              // 在该行内查找点赞按钮（div.like-num）
              var likeBtn = row.querySelector('div.like-num');
              if (!likeBtn) {
                // 备用选择器
                var altSelectors = [
                  '[class*="like-num"]',
                  '[class*="like_num"]',
                  '[class*="like"] > span',
                  '[class*="digg"]'
                ];
                for (var ai = 0; ai < altSelectors.length; ai++) {
                  likeBtn = row.querySelector(altSelectors[ai]);
                  if (likeBtn) break;
                }
              }

              if (likeBtn) {
                console.log('[API客户端] do_like_comment: 找到点赞按钮，准备点击');
                // 滚动到可见区域
                likeBtn.scrollIntoViewIfNeeded && likeBtn.scrollIntoViewIfNeeded();
                await _checkedDelay(300);
                _assertActionIdentity();
                mutationSubmitted = true;
            likeBtn.click();
                await _checkedDelay(1000);
                return { success: true, isLiked: true, message: '评论点赞成功' };
              } else {
                console.log('[API客户端] do_like_comment: 在评论行内未找到点赞按钮');
                return { success: false, message: '未找到点赞按钮' };
              }
            }
          }

          console.log('[API客户端] do_like_comment: 未找到匹配的评论内容');
          return { success: false, message: '未找到匹配的评论' };
        };

        return await _executeWithRetry(likeCommentAttempt, 'do_like_comment');
      }

      // do_reply_comment 操作 - 在评论区定位指定评论并回复
      if (action === 'do_reply_comment') {
        var targetContent = body.content || '';
        var replyContent = body.replyContent || '';
        __api_log('INF', 'do_reply_comment 开始, targetContent:', targetContent.slice(0, 50), ', replyContent:', replyContent.slice(0, 50));

        var replyCommentAttempt = async function() {
          if (!targetContent) {
            return { success: false, message: '评论内容为空' };
          }

          // 在评论区列表中遍历查找匹配的评论行
          var selectors = [
            '.comment-list .comment-row',
            '.comment-list .comment-item',
            '[class*="comment-list"] > [class*="comment"]',
            '.comment-panel .comment-item'
          ];

          var commentRows = [];
          for (var si = 0; si < selectors.length; si++) {
            var nodes = document.querySelectorAll(selectors[si]);
            if (nodes && nodes.length > 0) {
              for (var ni = 0; ni < nodes.length; ni++) {
                commentRows.push(nodes[ni]);
              }
            }
          }

          if (commentRows.length === 0) {
            __api_log('WRN', 'do_reply_comment: 未找到评论行');
            return { success: false, message: '未找到评论列表' };
          }

          __api_log('INF', 'do_reply_comment: 找到 ' + commentRows.length + ' 条评论');

          // 遍历每条评论，找匹配的内容
          for (var i = 0; i < commentRows.length; i++) {
            var row = commentRows[i];
            var rowText = (row.textContent || '').replace(/[\s\n\r]+/g, ' ').trim();

            if (rowText.indexOf(targetContent) !== -1) {
              __api_log('INF', 'do_reply_comment: 定位到目标评论 #' + i);

              // 在该行内查找"回复"按钮（span，内容为"回复"）
              var replyBtn = null;
              var allSpans = row.querySelectorAll('span');
              for (var si2 = 0; si2 < allSpans.length; si2++) {
                var spanText = (allSpans[si2].textContent || '').replace(/[\s\n\r]+/g, '').trim();
                if (spanText === '回复') {
                  replyBtn = allSpans[si2];
                  break;
                }
              }

              if (!replyBtn) {
                // 备用：找包含"回复"文本的元素
                var altReplySelectors = [
                  '[class*="reply"]',
                  '[class*="replay"]',
                  '[class*="comment-action"]'
                ];
                for (var ai2 = 0; ai2 < altReplySelectors.length; ai2++) {
                  var altNodes = row.querySelectorAll(altReplySelectors[ai2]);
                  for (var an = 0; an < altNodes.length; an++) {
                    var altText = (altNodes[an].textContent || '').replace(/[\s\n\r]+/g, '').trim();
                    if (altText.indexOf('回复') !== -1) {
                      replyBtn = altNodes[an];
                      break;
                    }
                  }
                  if (replyBtn) break;
                }
              }

              if (!replyBtn) {
                __api_log('WRN', 'do_reply_comment: 在评论行内未找到回复按钮');
                return { success: false, message: '未找到回复按钮' };
              }

              __api_log('INF', 'do_reply_comment: 找到回复按钮，准备点击');
              replyBtn.scrollIntoViewIfNeeded && replyBtn.scrollIntoViewIfNeeded();
              await _checkedDelay(300);
              _assertActionIdentity();
              replyBtn.click();

              // 等待回复输入框出现
              var pollMax = 8;
              var pollDelay = 500;
              var replyInput = null;

              for (var pi = 0; pi < pollMax; pi++) {
                await _checkedDelay(pollDelay);

                // 查找回复输入框
                replyInput = document.querySelector('textarea[placeholder*="回复"], textarea[placeholder*="写回复"]');
                if (!replyInput) {
                  replyInput = document.querySelector('input[placeholder*="回复"], input[placeholder*="写回复"]');
                }
                if (!replyInput) {
                  var allTextareas = document.querySelectorAll('textarea');
                  for (var ti = 0; ti < allTextareas.length; ti++) {
                    var ph = allTextareas[ti].getAttribute('placeholder') || '';
                    if (ph.indexOf('回复') !== -1) {
                      replyInput = allTextareas[ti];
                      break;
                    }
                  }
                }
                if (!replyInput) {
                  var allInputs = document.querySelectorAll('input');
                  for (var ini = 0; ini < allInputs.length; ini++) {
                    var iph = allInputs[ini].getAttribute('placeholder') || '';
                    if (iph.indexOf('回复') !== -1) {
                      replyInput = allInputs[ini];
                      break;
                    }
                  }
                }

                if (replyInput) {
                  __api_log('INF', 'do_reply_comment: 第' + (pi + 1) + '次轮询找到回复输入框');
                  break;
                }
              }

              if (!replyInput) {
                __api_log('ERR', 'do_reply_comment: 未找到回复输入框');
                return { success: false, message: '未找到回复输入框' };
              }

              // 输入回复内容
              replyInput.scrollIntoViewIfNeeded && replyInput.scrollIntoViewIfNeeded();
              await _checkedDelay(200);
              replyInput.focus();

              _assertActionIdentity();
              var nativeSetter = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value').set;
              if (nativeSetter) {
                nativeSetter.call(replyInput, replyContent);
                replyInput.dispatchEvent(new Event('input', { bubbles: true }));
                replyInput.dispatchEvent(new Event('change', { bubbles: true }));
              } else {
                replyInput.value = replyContent;
                replyInput.dispatchEvent(new Event('input', { bubbles: true }));
              }

              await _checkedDelay(500);

              // 提交：优先按 Enter
              _assertActionIdentity();
              mutationSubmitted = true;
              replyInput.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', code: 'Enter', keyCode: 13, which: 13, bubbles: true, cancelable: true }));
              await _checkedDelay(2000);

              // 检查是否提交成功（输入框消失或内容清空）
              var stillOpen = document.querySelector('textarea[placeholder*="回复"], input[placeholder*="回复"]');
              if (!stillOpen) {
                __api_log('INF', 'do_reply_comment: 回复输入框已关闭，回复成功');
                return { success: true, isCommented: true, message: '回复成功' };
              }

              // 备用：点击发送按钮
              var sendBtnSelectors = [
                'button[class*="send"]',
                'button[class*="submit"]',
                'button[class*="comment"]',
                'span[class*="send"]',
                '[class*="send-btn"]'
              ];
              for (var sbi = 0; sbi < sendBtnSelectors.length; sbi++) {
                var sb = document.querySelector(sendBtnSelectors[sbi]);
                if (sb) {
                  _assertActionIdentity();
                  sb.click();
                  await _checkedDelay(1500);
                  break;
                }
              }

              return { success: true, isCommented: true, message: '回复已发送' };
            }
          }

          __api_log('WRN', 'do_reply_comment: 未找到匹配的评论内容');
          return { success: false, message: '未找到匹配的评论' };
        };

        return await _executeWithRetry(replyCommentAttempt, 'do_reply_comment');
      }

      // 查询与点击使用同一播放区域，不能读到其他 slide 的按钮或已关注徽标。
      if (action === 'get_status') {
        var statusScope = self.getPlaybackScope();
        if (!statusScope) return { success: false, retryable: false, message: '当前播放区域未就绪' };
        var statusArea = statusScope.querySelector('.bottom-area') || statusScope;
        var isLiked = window.__wx_parsers__.isLiked(statusArea);
        var isFollowed = window.__wx_parsers__.isFollowed(statusArea);
        return {
          success: true,
          page_instance_id: this.commentPageInstance(),
          url: window.location.href,
          work_id: this.currentWorkId(),
          isLiked: isLiked,
          isFollowed: isFollowed,
          followStatus: isFollowed ? '已关注' : '未关注',
          message: '已点赞:' + isLiked + ', 已关注:' + isFollowed
        };
      }

      // go_back 操作 - 返回上一页
      if (action === 'go_back') {
        window.history.back();
        await _checkedDelay(500);
        return { success: true, message: '已返回上一页' };
      }

      // close_page 操作 - 关闭当前页面
      if (action === 'close_page') {
        try { window.close(); } catch(e) {}
        return { success: true, method: 'window_close', message: '页面已关闭 (window.close)' };
      }


      // 通用点击操作
      if (action === 'click_element' || action === 'click') {
        var elements = document.querySelectorAll(selector);
        if (elements.length > index) {
          elements[index].click();
          return { success: true, message: '点击成功', action: action, target: target };
        }
        return { success: false, message: '未找到元素', action: action, target: target };
      }

      // 通用输入操作
      if (action === 'input_text' || action === 'input') {
        var inputEl = document.querySelector(selector);
        if (inputEl) {
          inputEl.value = content;
          inputEl.focus();
          return { success: true, message: '输入成功', action: action, target: target };
        }
        return { success: false, message: '未找到输入框', action: action, target: target };
      }

      return { success: false, message: '未知操作: ' + action };
    } catch (err) {
      if (err.pageIdentityResult) return err.pageIdentityResult;
      return { success: false, message: err.message, error: err.message };
    }
  },

  // 发送响应
  sendResponse: function (id, responseData) {
    var self = this;
    console.log('[API客户端] sendResponse 被调用, id:', id, 'data:', JSON.stringify(responseData).substring(0, 200));

    // 【修复】检查 WebSocket 连接状态，如果已断开则通过 HTTP 回调
    if (!this.connected || !this.ws || this.ws.readyState !== WebSocket.OPEN) {
      console.warn('[API客户端] WebSocket 未连接，通过 HTTP 回调发送响应');
      this.sendResponseViaHTTP(id, responseData);
      return;
    }

    // 构建响应消息
    // 后端期望的格式: {type: "api_response", data: {id: "xxx", data: {...}, errCode: 0, errMsg: "ok"}}
    var msg = {
      type: 'api_response',
      data: {
        id: id,
        data: responseData,  // 整个 responseData 作为 data 字段
        errCode: responseData.errCode || 0,
        errMsg: responseData.errMsg || 'ok'
      }
    };

    try {
      var msgStr = JSON.stringify(msg);
      console.log('[API客户端] 发送响应消息:', msgStr.substring(0, 200));
      this.ws.send(msgStr);
      console.log('[API客户端] 响应发送成功');
    } catch (err) {
      console.error('[API客户端] 发送响应失败:', err);
      // 【修复】WebSocket 发送失败时，尝试 HTTP 回调
      this.sendResponseViaHTTP(id, responseData);
    }
  },

  // 通过 HTTP 回调发送响应（WebSocket 断开时的备选方案）
  sendResponseViaHTTP: function (id, responseData) {
    var callbackUrl = 'http://127.0.0.1:2025/__wx_channels_api/response_callback';

    var payload = {
      id: id,
      data: {
        errCode: responseData.errCode || 0,
        errMsg: responseData.errMsg || 'ok',
        data: responseData
      }
    };

    fetch(callbackUrl, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
      keepalive: true,
      signal: AbortSignal.timeout(5000)
    }).then(function(response) {
      if (response.ok) {
        console.log('[API客户端] HTTP 回调响应发送成功');
      } else {
        console.error('[API客户端] HTTP 回调响应发送失败:', response.status);
      }
    }).catch(function(err) {
      console.error('[API客户端] HTTP 回调失败:', err.message);
    });
  },

  // 通过 HTTP 回调发送精准匹配任务完成结果
  // Node.js hubClient 通过 GET /matching_result 轮询 Go HTTP 服务获取结果，
  // 因此浏览器端必须通过 HTTP POST 将结果写入 Go 的 Hub 缓存。
  sendMatchingCallback: function (taskID, result) {
    var callbackUrl = 'http://127.0.0.1:2025/__wx_channels_api/matching_callback';
    var payload = {
      task_id: taskID,
      success: result.success !== false,
      reason: result.reason || '',
      users: result.users || [],
      total: result.total || 0,
      target_num: result.target_num || 0,
      comment_count: result.comment_count || 0
    };

    fetch(callbackUrl, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
      keepalive: true,
      signal: AbortSignal.timeout(5000)
    }).then(function(response) {
      if (response.ok) {
        console.log('[API客户端] matching_callback 发送成功: task_id=' + taskID);
      } else {
        console.error('[API客户端] matching_callback 发送失败:', response.status);
      }
    }).catch(function(err) {
      console.error('[API客户端] matching_callback 失败:', err.message);
    });
  },

  // 通过 HTTP 回调发送精准匹配任务进度更新
  sendMatchingProgress: function (taskID, progress) {
    var callbackUrl = 'http://127.0.0.1:2025/__wx_channels_api/matching_progress';
    var payload = {
      task_id: taskID,
      comment_count: progress.comment_count || 0,
      user_count: progress.user_count || 0,
      target_num: progress.target_num || 0,
      percent: progress.percent || 0
    };

    fetch(callbackUrl, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
      keepalive: true,
      signal: AbortSignal.timeout(5000)
    }).catch(function(err) {
      console.error('[API客户端] matching_progress 失败:', err.message);
    });
  },

  // 通过 HTTP 回调发送 fetch_video_comments 结果（Node.js 通过轮询 fetch_comments_result 获取）
  sendFetchCommentsCallback: function (taskID, data) {
    var callbackUrl = 'https://127.0.0.1:2025/__wx_channels_api/fetch_comments_callback';
    var result = data.result || data || {};
    var payload = {
      task_id: taskID,
      success: data.success !== false,
      message: data.message || '',
      result: {
        panel_ready: !!result.panel_ready,
        items: result.items || null,
        total: result.total || 0,
        comment_count: result.comment_count || 0,
        has_more: !!result.has_more,
        buffer: result.buffer || '',
        raw_items: result.raw_items || []
      }
    };

    fetch(callbackUrl, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
      keepalive: true,
      signal: AbortSignal.timeout(5000)
    }).then(function(response) {
      if (response.ok) {
        console.log('[API客户端] ★★★ [诊断] HTTP POST 成功: task_id=' + taskID + ', HTTP=' + response.status);
      } else {
        console.error('[API客户端] ★★★ [诊断] HTTP POST 失败: task_id=' + taskID + ', HTTP=' + response.status);
        response.text().then(function(text) {
          console.error('[API客户端] ★★★ [诊断]   响应体:', text);
        });
      }
    }).catch(function(err) {
      console.error('[API客户端] ★★★ [诊断] HTTP POST 异常: task_id=' + taskID + ', err=' + err.message);
    });
  },

  // 启动心跳
  startHeartbeat: function () {
    var self = this;

    // 清除旧的心跳定时器
    if (this.heartbeatTimer) {
      clearInterval(this.heartbeatTimer);
    }

    // 重置心跳计数
    this.missedHeartbeats = 0;
    this.lastHeartbeatTime = Date.now();

    // 每 30 秒发送一次心跳
    this.heartbeatTimer = setInterval(function () {
      self.sendHeartbeat();
    }, 30000);

    console.log('[API客户端] ✅ 心跳已启动 (30秒间隔)');
  },

  // 停止心跳
  stopHeartbeat: function () {
    if (this.heartbeatTimer) {
      clearInterval(this.heartbeatTimer);
      this.heartbeatTimer = null;
      console.log('[API客户端] ⏹️ 心跳已停止');
    }
  },

  // 发送心跳
  sendHeartbeat: function () {
    if (!this.connected || !this.ws) {
      console.warn('[API客户端] 无法发送心跳：未连接');
      this.missedHeartbeats++;

      // 连续 3 次心跳失败，触发重连
      if (this.missedHeartbeats >= 3) {
        console.error('[API客户端] 心跳连续失败，触发重连...');
        this.stopHeartbeat();

        // 关闭当前连接
        if (this.ws) {
          try {
            this.ws.close();
          } catch (e) {
            // ignore
          }
        }

        // 立即重连
        this.connected = false;
        this.connect();
      }
      return;
    }

    try {
      var heartbeat = {
        type: 'ping',
        timestamp: Date.now()
      };

      this.ws.send(JSON.stringify(heartbeat));
      this.lastHeartbeatTime = Date.now();

      // 【修复】同时发送 client_state，确保后端有最新的页面路径
      this.sendClientState();
      this.missedHeartbeats = 0;

      console.log('[API客户端] 💓 心跳已发送');
    } catch (err) {
      console.error('[API客户端] 发送心跳失败:', err);
      this.missedHeartbeats++;
    }
  }
};

// 自动初始化
window.__wx_api_client.startAutoPause();
window.addEventListener('pageshow', function() { window.__wx_api_client.startAutoPause(); });
if (document.readyState === 'loading') {
  document.addEventListener('DOMContentLoaded', function () {
    window.__wx_api_client.startAutoPause();
    window.__wx_api_client.init();
  });
} else {
  window.__wx_api_client.startAutoPause();
  window.__wx_api_client.init();
}

// 监听初始化事件，获取用户名
if (window.WXE && window.WXE.onInit) {
  window.WXE.onInit(function (data) {
    if (data && data.mainFinderUsername) {
      window.__wx_username = data.mainFinderUsername;
      console.log('[API客户端] 已获取用户名:', window.__wx_username);
    }
  });
}

if (window.WXE && window.WXE.onAPILoaded) {
  window.WXE.onAPILoaded(function () {
    if (window.__wx_api_client) {
      // 等待 WXU 初始化完成后再发送状态
      setTimeout(function() {
        window.__wx_api_client.sendClientState();
      }, 1000);
    }
  });
}

console.log('[api_client.js] API 客户端模块加载完成');


// ============================================
// 统一的选择器和解析器
// ============================================
window.__wx_selectors__ = {
  card: {
    container: 'div[ml-key="finder-profile-card"]',
    excludeLive: '.living-tag, .live-card',
  },

  // ---------- 点赞/爱心按钮 ----------
  like: {
    all: '[aria-label*="推荐"], .feed-like-icon, div[aria-label*="点赞"]',
    unliked: '[aria-label*="推荐"], .feed-like-icon, div[aria-label*="点赞"]',
  },

  // ---------- 关注按钮 ----------
  follow: {
    all: '[aria-label*="关注"], button',
  },

  // ---------- 评论 ----------
  comment: {
    btn: '[aria-label^="评论"]',
    placeholder: 'div.placeholder-desc',
    input: 'textarea.weui-textarea',
    inputContainer: '.input-box',
    sendBtn: '.weui-btn.weui-btn_primary',
    sendText: '评论',
  },

  // ---------- 视频控制 ----------
  video: {
    pause: 'button[@aria-label="暂停"]',
  },

  // ---------- 通用 ----------
  common: {
    btn: 'button',
  }
};

// ---------- 正则表达式 ----------
window.__wx_regex__ = {
  REG_AUTHOR: /data-v-e3ad9fac[^>]*>[\s\S]*?<div[^>]*class="[^"]*text-sm[^"]*font-medium[^"]*text-white[^"]*"[^>]*>([^<]+)/g,
  REG_TITLE: /<div[^>]*class="[^"]*compute-node[^"]*"[^>]*>([^<]+)/,
  REG_COMMENT_COUNT: /aria-label="评论(?:，(\d+))?"/,
  REG_CARD_TITLE: /<div[^>]*class="[^"]*profile-object-title[^"]*"[^>]*title="([^"]+)"/,
  // 点赞/爱心正则（推荐/赞为爱心图标）
  REG_LIKE_UNLIKED: /^(推荐|点赞)$/,
  REG_LIKE_UNLIKED_WITH_NUM: /^(推荐|点赞)，[\d.万\+]+$/,
  REG_LIKE_LIKED: /^(?:已点赞|已推荐)(?:\s*[，,]?\s*\d+(?:\.\d+)?万?\+?)?$/,
};

// ---------- 解析函数 ----------
window.__wx_parsers__ = {
  // 辅助函数：获取可点击容器
  _getClickTarget: function(el) {
    if (!el) return null;
    return el.closest('.click-box, [role="button"], button') || el.closest('.op-item') || el;
  },

  // 只在当前作品的互动栏匹配“更多”，排除分享菜单和播放器的“更多设置”。
  getFeedMoreButton: function(area) {
    if (!area) return null;
    var self = this;
    var buttons = Array.prototype.filter.call(area.querySelectorAll(
      '.feed-interact .feed-interact__item > [role="button"][aria-label="更多"]'
    ), function(btn) {
      return self.isVisibleControl(btn) && btn.getAttribute('aria-disabled') !== 'true';
    });
    return buttons.length === 1 ? buttons[0] : null;
  },

  getFeedMenuItem: function(more, text) {
    if (!more || !more.parentElement) return null;
    var items = more.parentElement.querySelectorAll(':scope > [role="menu"] > [role="menuitem"]');
    var matches = Array.prototype.filter.call(items, function(item) {
      return item.textContent.trim() === text;
    });
    return matches.length === 1 ? matches[0] : null;
  },

  // ========== 点赞特征函数 ==========
  // 特征函数1：判断元素是否为爱心按钮（界面中爱心图标为：feed-like-icon / aria-label="推荐" / 文字"赞"）
  isLikeBtn: function(el) {
    if (!el || el.nodeType !== 1) return false;
    var label = (el.getAttribute('aria-label') || '').trim();
    var desc = (el.getAttribute('aria-description') || '').trim();
    var text = (el.innerText || el.textContent || '').trim();

    // 1. 严格排除非点赞按钮（分享、评论）
    if (label.includes('分享') || label.includes('评论')) {
      return false;
    }

    // 2. 严格排除大拇指按钮（微信PC版中大拇指的 aria-label="喜欢"，文本为"喜欢"，绝不能点它）
    if ((label === '喜欢' || label.startsWith('喜欢，') || desc.includes('取消喜欢')) && !el.querySelector('.feed-like-icon') && !el.classList.contains('feed-like-icon')) {
      return false;
    }

    // 3. 【核心匹配：爱心图标按钮】
    // 微信视频号PC端结构：包含 .feed-like-icon 图标类名（该图标为爱心），且文本通常为 "赞" 或 数字
    if (el.classList.contains('feed-like-icon') || (el.querySelector && el.querySelector('.feed-like-icon'))) {
      return true;
    }

    // 4. 【aria-label 匹配：推荐 / 点赞】（爱心按钮的无障碍标签为“推荐”，点亮后为“点按取消推荐”）
    if (/^(推荐|点赞|取消推荐|取消点赞)(，[\d.万\+]+)?$/.test(label) || 
        label === '推荐' || label.startsWith('推荐，') || 
        label.includes('取消推荐') || desc.includes('取消推荐')) {
      return true;
    }

    // 5. 【老版兼容：点赞】
    if (/^点赞(，[\d.万\+]+)?/.test(label) || label === '点赞' || label.startsWith('点赞，') || label.includes('取消点赞')) {
      return true;
    }
    if (text === '点赞') {
      return true;
    }

    return false;
  },

  // 特征函数2：判断爱心按钮是否处于“已点赞/已点亮爱心”状态
  isLikedState: function(el) {
    if (!el || el.nodeType !== 1) return false;
    // 图标和外层按钮都可能被选中，不能把已点亮按钮里的图标当成另一个未点赞入口。
    var button = this._getClickTarget(el);
    return this._hasLikedState(el) || (button !== el && this._hasLikedState(button));
  },

  _hasLikedState: function(el) {
    var label = (el.getAttribute('aria-label') || '').trim();
    var desc = (el.getAttribute('aria-description') || '').trim();

    // 1. 无障碍描述特征（点击后变为 "点按取消推荐" 或 "点按取消点赞"）
    if (desc.includes('取消推荐') || desc.includes('取消点赞')) {
      return true;
    }

    // 2. aria-label 取消文案特征（如 "取消推荐"、"取消点赞"）
    if (label.includes('取消推荐') || label.includes('取消点赞')) {
      return true;
    }
    // 部分爱心按钮只显示“已点赞”或“已推荐”，后面可能带数量。
    var liked = window.__wx_regex__.REG_LIKE_LIKED;
    if (liked.test(label) || liked.test(desc) || liked.test((el.innerText || el.textContent || '').trim())) {
      return true;
    }

    // 3. 激活类名/高亮状态特征：.active
    if (el.classList && (el.classList.contains('active') || el.classList.contains('is-active') || el.classList.contains('liked'))) {
      return true;
    }
    if (el.querySelector && el.querySelector('.active, .is-active, .liked')) {
      return true;
    }

    return false;
  },

  // ========== 点赞操作函数 ==========
  // 统一查找候选元素（支持跨层级作用域提升到 slides-item 或 bottom-area）
  _getLikeBtns: function(rootEl) {
    var searchRoot = rootEl || document;
    if (rootEl && rootEl.id && rootEl.id.startsWith('flow-feed-')) {
      searchRoot = rootEl.closest('.slides-item') || rootEl.parentElement || rootEl;
    }
    var btns = searchRoot.querySelectorAll('.feed-like-icon, [aria-label*="推荐"], div[aria-label*="点赞"], .feed-interact .op-item, [class*="op-item"]');
    var self = this;
    return Array.prototype.filter.call(btns, function(btn) {
      return !btn.closest('[role="menu"]') && self.isVisibleControl(self._getClickTarget(btn));
    });
  },

  // 判断是否已点赞
  isLiked: function(rootEl) {
    if (this.getLikedBtn(rootEl)) return true;
    // 菜单收起时也保留推荐状态，查询和点击后的确认都不需要再展开。
    return !!this.getFeedMenuItem(this.getFeedMoreButton(rootEl), '取消推荐') && !this.getUnlikeBtn(rootEl);
  },

  // 获取已点赞按钮
  getLikedBtn: function(rootEl) {
    var btns = this._getLikeBtns(rootEl);
    for (var i = 0; i < btns.length; i++) {
      if (this.isLikeBtn(btns[i]) && this.isLikedState(btns[i])) {
        return this._getClickTarget(btns[i]);
      }
    }
    return null;
  },

  // 获取未点赞按钮
  getUnlikeBtn: function(rootEl) {
    var btns = this._getLikeBtns(rootEl);
    for (var i = 0; i < btns.length; i++) {
      if (this.isLikeBtn(btns[i]) && !this.isLikedState(btns[i])) {
        return this._getClickTarget(btns[i]);
      }
    }
    return null;
  },

  // ========== 关注 ==========
  // 未关注正则：<button class="...follow-btn...">文本</button>
  REG_FOLLOW_BTN: /<button[^>]*class=["'][^"']*follow-btn[^"']*["'][^>]*>(.*?)<\/button>/s,
  // 已关注正则：<div class="...bg-white/5...">已关注</div>
  REG_FOLLOWED: /<div[^>]*class="[^"]*bg-white\/5[^"]*"[^>]*>\s*已关注\s*<\/div>/,
  // 互相关注正则：<div class="...bg-white/5...">互相关注</div>
  REG_MUTUAL: /<div[^>]*class="[^"]*bg-white\/5[^"]*"[^>]*>\s*互相关注\s*<\/div>/,

  isFollowed: function(feedDom) {
    var root = feedDom || document.body;
    var fromHtml = typeof root === 'string';
    if (typeof root === 'string') {
      var container = document.createElement('div');
      container.innerHTML = root;
      root = container;
    } else if (root.id && root.id.startsWith('flow-feed-')) {
      root = root.closest('.slides-item') || root.parentElement || root;
    }
    // 只认关注控件的完整状态文本，兼容 button/span 替换；正文出现“已关注”不算证据。
    var controls = root.querySelectorAll('button, [role="button"], [class*="follow"], [class~="bg-white/5"]');
    for (var i = 0; i < controls.length; i++) {
      if (!fromHtml && !this.isVisibleControl(controls[i])) continue;
      var text = (controls[i].innerText || controls[i].textContent || '').replace(/\s+/g, '');
      if (/^(已关注|互相关注)$/.test(text)) return true;
    }
    return false;
  },

  getFollowBtn: function(feedHtml) {
    if (feedHtml && typeof feedHtml.querySelectorAll === 'function') {
      var candidates = feedHtml.querySelectorAll('button.follow-btn');
      var visible = [];
      for (var i = 0; i < candidates.length; i++) {
        var btn = candidates[i];
        if (this.isVisibleControl(btn) && !btn.disabled && btn.getAttribute('aria-disabled') !== 'true' &&
            /^(\+|＋)?关注$/.test((btn.innerText || btn.textContent || '').replace(/\s+/g, ''))) visible.push(btn);
      }
      return visible.length === 1 ? visible[0] : null;
    }
    // feedHtml 可以是字符串或 DOM 元素
    var html;
    var searchRoot;
    if (feedHtml && typeof feedHtml === 'object' && feedHtml.innerHTML) {
      // DOM 元素：取 bottom-area 范围
      var bottomArea = feedHtml.closest('.bottom-area') || feedHtml;
      searchRoot = bottomArea;
      html = bottomArea.innerHTML;
    } else {
      html = feedHtml || document.body.innerHTML;
      searchRoot = document;
    }
    var match = html.match(this.REG_FOLLOW_BTN);
    if (match) {
      // 通过 outerHTML 找到真实 DOM 元素
      var idx = html.indexOf(match[0]);
      var tempDiv = document.createElement('div');
      tempDiv.innerHTML = html.substring(0, idx + match[0].length);
      var btn = tempDiv.querySelector('button.follow-btn, [class*="follow-btn"]');
      if (btn) {
        // 在 searchRoot 范围内精确查找
        return searchRoot.querySelector('[class*="follow-btn"]');
      }
    }
    // 找不到 follow-btn 按钮时，说明已经是"已关注"状态，返回 null
    // 不要盲目用 document 全局查找，那样会匹配到其他 feed 的按钮
    return null;
  },

  // ========== HTML 解析 ==========
  parseAuthor: function(feedHtml) {
    if (!feedHtml) return '';
    var matches = feedHtml.match(window.__wx_regex__.REG_AUTHOR);
    if (matches && matches[0]) {
      var m = matches[0].match(/>([^<]+)$/);
      return m ? m[1].trim() : '';
    }
    return '';
  },

  parseTitle: function(feedHtml) {
    if (!feedHtml) return '';
    var m = feedHtml.match(window.__wx_regex__.REG_CARD_TITLE);
    if (m && m[1]) return m[1].trim();
    m = feedHtml.match(window.__wx_regex__.REG_TITLE);
    if (m && m[1]) return m[1].trim();
    return '';
  },

  parseCardTitle: function(feedHtml) {
    if (!feedHtml) return '';
    var m = feedHtml.match(window.__wx_regex__.REG_CARD_TITLE);
    return (m && m[1]) ? m[1].trim() : '';
  },

  parseCommentCount: function(feedHtml) {
    if (!feedHtml) return null;
    var m = feedHtml.match(window.__wx_regex__.REG_COMMENT_COUNT);
    return (m && m[1]) ? m[1] : null;
  },

  // ========== 评论 ==========
  isVisibleControl: function(el) {
    if (!el || !el.isConnected || !el.getClientRects().length) return false;
    for (var node = el; node; node = node.parentElement) {
      var style = window.getComputedStyle(node);
      if (node.hidden || node.getAttribute('aria-hidden') === 'true' || style.display === 'none' ||
          style.visibility === 'hidden' || style.visibility === 'collapse') return false;
    }
    return true;
  },

  getCommentBtn: function(scope) {
    if (!scope || typeof scope.querySelectorAll !== 'function') return null;
    var self = this;
    var btns = Array.prototype.filter.call(scope.querySelectorAll('[aria-label^="评论"]'), function(el) {
      return self.isVisibleControl(el) && !el.closest('.input-box, .comment-item');
    });
    return btns.length === 1 ? btns[0] : null;
  },

  getCommentInput: function() {
    var self = this;
    var scope = window.__wx_api_client.getPlaybackScope();
    var inputs = Array.prototype.filter.call(document.querySelectorAll('textarea.weui-textarea'), function(el) {
      var slide = el.closest('.slides-item');
      return self.isVisibleControl(el) && !el.disabled && !el.readOnly &&
        !/^回复\s*/.test(el.getAttribute('placeholder') || '') &&
        !el.closest('.comment-item') && (!slide || slide === scope);
    });
    return inputs.length === 1 ? inputs[0] : null;
  },

  getSendBtn: function(commentInput) {
    // 只在本次填写的输入框内查找，避免误点视频操作栏的评论入口。
    var container = commentInput && commentInput.closest('.input-box');
    if (!container || !commentInput.isConnected) return null;

    var btns = container.querySelectorAll('.weui-btn, button, [role="button"]');
    for (var i = 0; i < btns.length; i++) {
      var btn = btns[i];
      var text = btn.textContent.trim();
      if (text !== '评论' && text !== '发送' && text !== '发布') continue;
      if (btn.disabled || btn.getAttribute('aria-disabled') === 'true' ||
          btn.classList.contains('weui-btn_disabled') || !btn.getClientRects().length) continue;

      var visible = true;
      for (var node = btn; node; node = node.parentElement) {
        var style = window.getComputedStyle(node);
        if (node.hidden || style.display === 'none' || style.visibility === 'hidden' || style.visibility === 'collapse') {
          visible = false;
          break;
        }
      }
      if (visible) return btn;
    }

    return null;
  },

  // ========== 其他 ==========
  refreshAllDom: function() {
    window.scrollBy(0, 1);
    window.scrollBy(0, -1);
    if (typeof window.__vue__ !== 'undefined') window.__vue__.$forceUpdate();
    return { domReady: true, timestamp: Date.now() };
  },

  getCardElements: function() {
    var cards = [];

    // 搜索页：在"动态"区块内获取卡片
    var dongtaiBlock = null;
    var resBlocks = document.querySelectorAll('.res-block');

    for (var rbi = 0; rbi < resBlocks.length; rbi++) {
      var block = resBlocks[rbi];
      var titleEl = block.querySelector('.block-title .title');
      var titleText = titleEl ? (titleEl.innerText || '').trim() : '';

      if (titleText === '动态') {
        dongtaiBlock = block;
        break;
      }
    }

    if (dongtaiBlock) {
      var cardGrid = dongtaiBlock.querySelector('.card-grid');
      if (cardGrid) {
        var cardEls = cardGrid.querySelectorAll('.object-card');
        for (var i = 0; i < cardEls.length; i++) {
          if (!cardEls[i].querySelector('[class*="live"], [ml-key="search-live-card"]')) {
            cards.push(cardEls[i]);
          }
        }
        return cards;
      }
    }

    // 作者页使用 finder-profile-card
    var selectors = window.__wx_selectors__.card;
    var els = document.querySelectorAll(selectors.container);
    for (var i = 0; i < els.length; i++) {
      if (!els[i].querySelector(selectors.excludeLive)) {
        cards.push(els[i]);
      }
    }
    return cards;
  }
};
