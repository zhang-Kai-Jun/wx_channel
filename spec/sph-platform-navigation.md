# 视频号 Windows / macOS 跳转兼容

## 问题和范围

对照服务 `develop`（`fe5a9dd`）与 `9cd37ed`，兼容提交 `2e14ae1` 移除了 Windows 的 Web 跳转保护。启动器仍传入 `skipLiteApp=1`，但点击搜索卡片后可能转入未完成注入的 LiteApp。现场日志只确认收到了打开回执，没有记录实际目标 URL。

服务用运行平台选择处理方式。保留共用的搜索、详情实例确认和评论采集流程。原生组件的选择见技能仓库 spec 0007。

| 行为 | Windows | macOS |
| --- | --- | --- |
| 请求拦截器 | 保留 develop 的四个公共拦截器 | 增加 LiteApp 与 CDN 拦截器 |
| 作品跳转 | 桥接、JS 作品链接和 HTTP 重定向补齐 Web 参数 | 保留 Web 和 LiteApp 路径 |
| Web 资源 | 恢复 finder 脚本范围、HTML 与 JS 依赖版本刷新 | Web 核心模块使用 import map，LiteApp 注入 SDK |
| 脚本缓存 | 仅编译空入口，不访问微信缓存和注册表 | 备份匹配的缓存，取消后停止移动文件 |
| 复制作品链接 | 强制保留一个 `skipLiteApp=1` | 将 LiteApp 域名和路径转成 Web 详情链接 |
| 私有 API 与 CORS | 保留原域名与配置来源，预检允许 POST、OPTIONS | 支持 res.wx.qq.com 和 LiteApp 来源 |

Windows 保护只修改指向 `channels.weixin.qq.com` 的 HTTP(S) 链接，保留作品参数、编码和片段。同一脚本内各链接独立处理，重复处理的结果不变。桥接支持延迟初始化和重新初始化，保留原调用上下文、回调和额外参数。

Mac CDN 缓存按有效资源 URL 区分，只去掉核心模块的刷新参数。未注册 API 的模块不复用，Range 请求透传。Windows 不启用此代理。

## 验证记录

2026-12-15 在 macOS 上执行 `go test -count=1 ./...`、`go vet ./...` 和 293 项注入脚本测试，均通过。新增 Windows 编译文件检查先检测到旧的缓存逻辑，清理后仅保留空入口。Windows amd64 的 liteapp 包单独编译通过。测试还覆盖缓存取消、桥接执行、重复参数、模块缓存及复制链接。

Windows 进程驱动和绝对路径测试在 Mac 按平台跳过。此前完整 Windows 交叉编译受 SunnyNet 与本机 MinGW 头文件的重复定义阻断。仍需在 Windows 微信搜索「旅游」，读取首条作品或评论并继续处理第二条，在 Mac 微信验证详情采集和链接打开。

本轮源码清理未重新发布。已在 TOS 发布的 Mac 服务 1.0.27 为清理前的构建。

## 评论快照启动回执

携带 collection_id 的 trigger_comment_snapshot 必须区分明确拒绝和未收到有效回执。页面明确拒绝启动时，记录 start_rejected、保留拒绝原因并返回 HTTP 409，success 和 accepted 均为 false。同一任务重复请求不得再次派发或改报成功。无法确认回执时保留任务归属，允许按原任务号查询或停止，不把它当作已确认拒绝。无 collection_id 的旧接口保持原行为。
