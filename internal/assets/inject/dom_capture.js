(function () {
  'use strict';

  if (window.__wx_dom_capture_injected) {
    return;
  }
  window.__wx_dom_capture_injected = true;

  var ROOT_ID = '__wx_dom_capture_root';
  var TOAST_ID = '__wx_dom_capture_toast';
  var API_PATH = '/__wx_channels_api/save_page_dom';
  var LOCAL_API_URL = 'http://127.0.0.1:2025' + API_PATH;
  var API_ENDPOINT = (window.location.protocol === 'http:' || window.location.protocol === 'https:')
    ? API_PATH
    : LOCAL_API_URL;
  var MAX_RECORDS = 200;
  var toastTimer = null;
  var capturedRecords = [];
  var bridgeHooked = false;
  var webSearchApiHooked = false;

  function safeParseMaybeJSON(val) {
    if (typeof val === 'string') {
      try { return JSON.parse(val); } catch (e) { return val; }
    }
    return val;
  }

  function safeStringify(obj) {
    try {
      return JSON.stringify(obj);
    } catch (e) {
      return String(obj);
    }
  }

  function hasSearchPayload(data) {
    if (!data) return false;
    if (typeof data === 'string') {
      return data.length > 20 && (data.indexOf('"data"') !== -1 || data.indexOf('"Json"') !== -1 || data.indexOf('"searchID"') !== -1);
    }
    if (typeof data === 'object') {
      if (data.Json || data.json || data.searchID || data.data) return true;
      if (data.jsapi_resp && data.jsapi_resp.resp_json) return true;
    }
    return false;
  }

  function pushRecord(source, method, request, response) {
    try {
      var entry = {
        index: capturedRecords.length + 1,
        source: source,
        method: method || '',
        timestamp: Date.now(),
        url: window.location.href,
        request: request !== undefined ? safeParseMaybeJSON(request) : null,
        response: response !== undefined ? safeParseMaybeJSON(response) : null
      };
      // 如果 response 是嵌套的 { jsapi_resp: { resp_json: "{\"Json\":\"{...}\"}" } }，顺便解析出 inner_json 方便查看
      try {
        var r = entry.response;
        if (r && r.jsapi_resp && typeof r.jsapi_resp.resp_json === 'string') {
          var env = safeParseMaybeJSON(r.jsapi_resp.resp_json);
          if (env && typeof env.Json === 'string') {
            entry.inner_json = safeParseMaybeJSON(env.Json);
          } else if (env) {
            entry.inner_json = env;
          }
        } else if (r && typeof r.Json === 'string') {
          entry.inner_json = safeParseMaybeJSON(r.Json);
        } else if (r && typeof r.json === 'string') {
          entry.inner_json = safeParseMaybeJSON(r.json);
        }
      } catch (e) {}

      capturedRecords.push(entry);
      if (capturedRecords.length > MAX_RECORDS) {
        capturedRecords.shift();
      }
      updateButtonLabel();
    } catch (e) {}
  }

  function updateButtonLabel() {
    var btn = document.getElementById('__wx_dom_capture_btn');
    if (btn && !btn.disabled) {
      btn.textContent = capturedRecords.length > 0
        ? ('获取DOM (含JSON×' + capturedRecords.length + ')')
        : '获取DOM';
    }
  }

  // 1) 监听首屏 xweb.worker.port 派发的明文结果事件
  document.addEventListener('xworkerResultReady', function (ev) {
    try {
      var detail = ev && ev.detail;
      if (detail && (detail.Json || detail.json)) {
        pushRecord('xworkerResultReady', 'resultReady', null, detail.Json || detail.json);
      }
    } catch (e) {}
  });

  // 2) 旁路 Hook WeixinJSBridge.invoke 与 WeixinJSBridge.on（覆盖切 Tab、筛选、翻页、再搜）
  var SEARCH_EVENT_NAMES = {
    onSearchDataReady: 1,
    onPermanentDataReady: 1,
    onChatSearchDataReady: 1,
    onSearchWebQueryReady: 1,
    onFlutterResultReady: 1
  };

  function isInterestingInvoke(method, params, resp) {
    if (!method) return false;
    var m = String(method).toLowerCase();
    if (m === 'h5exttransfer') {
      var reqUrl = (params && typeof params === 'object' && params.url) ? String(params.url).toLowerCase() : '';
      // 仅保留搜一搜主结果接口，过滤 searchreport 埋点和 searchwebquery 杂项
      if (reqUrl.indexOf('/cgi-bin/mmsearch-bin/mmpcwebsearch') === -1 &&
          reqUrl.indexOf('/cgi-bin/mmsearch-bin/websearch') === -1) {
        return false;
      }
      return hasSearchPayload(resp);
    }
    if (m.indexOf('searchdata') !== -1) {
      return hasSearchPayload(resp);
    }
    return false;
  }

  function hookWeixinJSBridge() {
    if (bridgeHooked) return;
    var bridge = window.WeixinJSBridge;
    if (!bridge || typeof bridge.invoke !== 'function' || typeof bridge.on !== 'function') {
      return;
    }
    bridgeHooked = true;

    var origInvoke = bridge.invoke;
    try {
      bridge.invoke = function (method, params, callback) {
        if (typeof callback === 'function') {
          var wrappedCallback = function (res) {
            try {
              if (isInterestingInvoke(method, params, res)) {
                pushRecord('WeixinJSBridge.invoke', method, params, res);
              }
            } catch (e) {}
            return callback.apply(this, arguments);
          };
          return origInvoke.call(this, method, params, wrappedCallback);
        }
        return origInvoke.apply(this, arguments);
      };
    } catch (e) {}

    var origOn = bridge.on;
    try {
      bridge.on = function (eventName, handler) {
        if (SEARCH_EVENT_NAMES[eventName] && typeof handler === 'function') {
          var wrappedHandler = function (res) {
            try {
              if (hasSearchPayload(res)) {
                pushRecord('WeixinJSBridge.on', eventName, null, res);
              }
            } catch (e) {}
            return handler.apply(this, arguments);
          };
          return origOn.call(this, eventName, wrappedHandler);
        }
        return origOn.apply(this, arguments);
      };
    } catch (e) {}
  }

  function hookWebSearchJSApi() {
    if (webSearchApiHooked) return;
    var api = window.webSearchJSApi;
    if (!api || typeof api.getSearchData !== 'function') {
      return;
    }
    webSearchApiHooked = true;
    var origGet = api.getSearchData;
    try {
      api.getSearchData = function (params) {
        try {
          pushRecord('webSearchJSApi.request', 'getSearchData', params, null);
        } catch (e) {}
        return origGet.apply(this, arguments);
      };
    } catch (e) {}
  }

  document.addEventListener('WeixinJSBridgeReady', function () {
    hookWeixinJSBridge();
    hookWebSearchJSApi();
  }, false);

  hookWeixinJSBridge();
  hookWebSearchJSApi();
  // 兼容 Bridge 晚于脚本注入初始化的情况
  var hookTimer = setInterval(function () {
    hookWeixinJSBridge();
    hookWebSearchJSApi();
    if (bridgeHooked && webSearchApiHooked) {
      clearInterval(hookTimer);
    }
  }, 200);
  setTimeout(function () { clearInterval(hookTimer); }, 15000);

  function showToast(message, isError) {
    var existing = document.getElementById(TOAST_ID);
    if (existing) {
      existing.remove();
    }
    var toast = document.createElement('div');
    toast.id = TOAST_ID;
    toast.textContent = message;
    toast.style.cssText = [
      'position:fixed',
      'right:20px',
      'bottom:72px',
      'z-index:2147483647',
      'max-width:400px',
      'padding:10px 14px',
      'border-radius:8px',
      'font-size:13px',
      'line-height:1.4',
      'color:#ffffff',
      'background:' + (isError ? '#d93025' : 'rgba(25,25,25,0.92)'),
      'box-shadow:0 4px 16px rgba(0,0,0,0.25)',
      'font-family:-apple-system,BlinkMacSystemFont,"Microsoft YaHei",sans-serif',
      'word-break:break-all',
      'white-space:pre-line',
      'pointer-events:none'
    ].join(';');
    document.body.appendChild(toast);

    if (toastTimer) {
      clearTimeout(toastTimer);
    }
    toastTimer = setTimeout(function () {
      var el = document.getElementById(TOAST_ID);
      if (el) {
        el.remove();
      }
    }, 5000);
  }

  function serializeCleanDOM() {
    var clone = document.documentElement.cloneNode(true);
    var root = clone.querySelector('#' + ROOT_ID);
    if (root) {
      root.remove();
    }
    var toast = clone.querySelector('#' + TOAST_ID);
    if (toast) {
      toast.remove();
    }
    var doctype = '';
    if (document.doctype) {
      doctype = '<!DOCTYPE ' + document.doctype.name + '>\n';
    }
    return doctype + clone.outerHTML;
  }

  function formatSize(bytes) {
    if (bytes < 1024) return bytes + ' B';
    if (bytes < 1024 * 1024) return (bytes / 1024).toFixed(1) + ' KB';
    return (bytes / (1024 * 1024)).toFixed(2) + ' MB';
  }

  function fallbackDownload(content, filename, mime) {
    try {
      var blob = new Blob([content], { type: mime });
      var url = URL.createObjectURL(blob);
      var a = document.createElement('a');
      a.href = url;
      a.download = filename;
      document.body.appendChild(a);
      a.click();
      a.remove();
      setTimeout(function () { URL.revokeObjectURL(url); }, 1000);
      return true;
    } catch (e) {
      return false;
    }
  }

  function buildRawJSONString() {
    if (capturedRecords.length === 0) return '';
    return safeStringify({
      url: window.location.href,
      title: document.title || '',
      count: capturedRecords.length,
      captured_at: new Date().toISOString(),
      items: capturedRecords
    });
  }

  function captureDOM(btn) {
    btn.disabled = true;
    btn.textContent = '采集中...';

    var html = '';
    try {
      html = serializeCleanDOM();
    } catch (err) {
      btn.disabled = false;
      updateButtonLabel();
      showToast('采集 DOM 失败: ' + (err && err.message ? err.message : err), true);
      return;
    }

    var rawJSON = buildRawJSONString();
    var payload = {
      url: window.location.href,
      title: document.title || '',
      html: html,
      raw_json: rawJSON,
      timestamp: Date.now()
    };

    fetch(API_ENDPOINT, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload)
    })
      .then(function (res) {
        if (!res.ok) {
          throw new Error('HTTP ' + res.status);
        }
        return res.json();
      })
      .then(function (json) {
        var bytes = (json && json.data && json.data.bytes) ? json.data.bytes : html.length;
        var savedPath = (json && json.data && json.data.path) ? json.data.path : '';
        var jsonPath = (json && json.data && json.data.json_path) ? json.data.json_path : '';
        var msg = '已保存 DOM (' + formatSize(bytes) + ')';
        if (savedPath) {
          msg += '\n' + savedPath;
        }
        if (jsonPath) {
          msg += '\nJSON(' + capturedRecords.length + '条): ' + jsonPath;
        }
        showToast(msg, false);
      })
      .catch(function (err) {
        var ok = fallbackDownload(html, 'wx_search_dom_' + Date.now() + '.html', 'text/html;charset=utf-8');
        if (rawJSON) {
          fallbackDownload(rawJSON, 'wx_search_result_' + Date.now() + '.json', 'application/json;charset=utf-8');
        }
        if (ok) {
          showToast('本地接口不可达(' + (err && err.message ? err.message : err) + ')，已触发浏览器下载', true);
        } else {
          showToast('保存 DOM 失败: ' + (err && err.message ? err.message : err), true);
        }
      })
      .finally(function () {
        btn.disabled = false;
        updateButtonLabel();
      });
  }

  function mountButton() {
    if (!document.body || document.getElementById(ROOT_ID)) {
      return;
    }
    var container = document.createElement('div');
    container.id = ROOT_ID;
    container.style.cssText = [
      'position:fixed',
      'right:20px',
      'bottom:24px',
      'z-index:2147483646',
      'display:flex',
      'align-items:center'
    ].join(';');

    var btn = document.createElement('button');
    btn.id = '__wx_dom_capture_btn';
    btn.type = 'button';
    btn.textContent = capturedRecords.length > 0
      ? ('获取DOM (含JSON×' + capturedRecords.length + ')')
      : '获取DOM';
    btn.title = '采集当前页面完整 DOM 及全部捕获到的搜一搜原始 JSON（含首屏、切 Tab、翻页）';
    btn.style.cssText = [
      'padding:9px 16px',
      'border:none',
      'border-radius:20px',
      'background:#07c160',
      'color:#ffffff',
      'font-size:13px',
      'font-weight:600',
      'cursor:pointer',
      'box-shadow:0 4px 12px rgba(7,193,96,0.38)',
      'font-family:-apple-system,BlinkMacSystemFont,"Microsoft YaHei",sans-serif',
      'transition:background 0.15s,transform 0.1s',
      'user-select:none'
    ].join(';');

    btn.addEventListener('mouseenter', function () {
      btn.style.background = '#06ad56';
    });
    btn.addEventListener('mouseleave', function () {
      btn.style.background = '#07c160';
    });
    btn.addEventListener('mousedown', function () {
      btn.style.transform = 'scale(0.96)';
    });
    btn.addEventListener('mouseup', function () {
      btn.style.transform = 'scale(1)';
    });
    btn.addEventListener('click', function (e) {
      e.preventDefault();
      e.stopPropagation();
      captureDOM(btn);
    });

    container.appendChild(btn);
    document.body.appendChild(container);
  }

  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', mountButton);
  } else {
    mountButton();
  }

  setInterval(function () {
    if (document.body && !document.getElementById(ROOT_ID)) {
      mountButton();
    }
  }, 1500);
})();
