package app

import (
	"wx_channel/internal/assets"
	"wx_channel/internal/handlers"
	"wx_channel/internal/router"
)

// Windows 使用 develop 的响应处理链，Mac 专用拦截器不进入 Windows 请求路径。
func (app *App) configurePageInterceptors(platform string) {
	app.LiteAppHandler = nil
	app.CDNProxyHandler = nil
	app.ScriptHandler.SetLiteAppRuntimeScript(nil)
	app.requestInterceptors = []router.Interceptor{app.StaticFileHandler, app.APIRouter, app.APIHandler, app.CommentHandler}
	if platform == "darwin" {
		app.ScriptHandler.SetLiteAppRuntimeScript(assets.LiteAppRuntimeJS)
		app.LiteAppHandler = handlers.NewLiteAppHandler(app.ScriptHandler)
		app.CDNProxyHandler = handlers.NewCDNProxyHandler(app.ScriptHandler)
		app.requestInterceptors = append([]router.Interceptor{app.LiteAppHandler}, app.requestInterceptors...)
		app.requestInterceptors = append(app.requestInterceptors, app.CDNProxyHandler)
	}
	app.responseInterceptors = []router.Interceptor{app.ScriptHandler}
}

func pageCompatibilityInstructions(platform string) []string {
	if platform == "darwin" {
		return []string{
			"💡 【微信 4.x LiteApp 注入说明】",
			"已启用 LiteApp 运行时注入（劫持 libpag.js + 缓存清理）。",
			"直接点击 PC 微信左侧栏「视频号」即可自动注入脚本与功能按钮。",
		}
	}
	return []string{
		"💡 【微信 4.x / 4.2+ 版本重要操作说明】",
		"微信 4.x 左侧侧边栏「视频号」默认加载本地 LiteApp 离线包，不发起网页请求。",
		"若要启用注入脚本与功能按钮，请在微信【文件传输助手】或任意聊天中发送并点击：",
		"https://channels.weixin.qq.com/web/pages/home?skipLiteApp=1",
		"https://channels.weixin.qq.com/web/pages/feed?skipLiteApp=1",
		"https://channels.weixin.qq.com/web/pages/s?q=关键词&skipLiteApp=1",
		"微信将以原生 Web 浏览器打开网页版，所有功能按钮将立即生效。",
	}
}
