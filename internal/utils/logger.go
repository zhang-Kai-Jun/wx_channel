package utils

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

// LogLevel 日志级别
type LogLevel int

const (
	DEBUG LogLevel = iota
	INFO
	WARN
	ERROR
)

var (
	// 保持对外的 Logger 结构，但内部换成 zerolog
	defaultLogger *Logger
	once          sync.Once
)

// Logger 封装 zerolog
type Logger struct {
	mu         sync.Mutex
	zLogger    zerolog.Logger
	fileLogger zerolog.Logger
	file       *os.File
	minLevel   LogLevel

	// 异步 stdout 写入器，解决 Windows 控制台缓冲区满时 WriteFile 阻塞导致 goroutine 卡死的问题
	asyncStdout *asyncStdoutWriter
}

// asyncStdoutWriter 使用有界队列隔离控制台背压。
// 队列已满或关闭时丢弃控制台副本，完整日志仍由独立的文件输出保存。
// 控制台 I/O 只能在后台 writeLoop 中执行。
type asyncStdoutWriter struct {
	out  *os.File
	ch   chan []byte
	done chan struct{}
}

func newAsyncStdoutWriter(bufSize int) *asyncStdoutWriter {
	w := &asyncStdoutWriter{
		out:  os.Stdout,
		ch:   make(chan []byte, bufSize),
		done: make(chan struct{}),
	}
	go w.writeLoop()
	return w
}

// Write 复制 ConsoleWriter 的可复用缓冲区后入队，不等待控制台输出。
func (w *asyncStdoutWriter) Write(p []byte) (n int, err error) {
	select {
	case <-w.done:
		return len(p), nil
	default:
	}
	queued := append([]byte(nil), p...)
	select {
	case <-w.done:
	case w.ch <- queued:
	default:
		// 文件日志已由 MultiLevelWriter 写出，不在此回退到同步控制台 I/O。
	}
	return len(p), nil
}

func (w *asyncStdoutWriter) writeLoop() {
	for {
		select {
		case p := <-w.ch:
			if len(p) > 0 {
				w.out.Write(p)
			}
		case <-w.done:
			for len(w.ch) > 0 {
				p := <-w.ch
				if len(p) > 0 {
					w.out.Write(p)
				}
			}
			return
		}
	}
}

func (w *asyncStdoutWriter) Close() {
	close(w.done)
}

// InitLoggerWithRotation 初始化带日志轮转的日志系统
func InitLoggerWithRotation(level LogLevel, logFile string, maxSizeMB int) error {
	// 创建日志目录
	logDir := filepath.Dir(logFile)
	if err := os.MkdirAll(logDir, 0755); err != nil {
		return err
	}

	// 检查文件大小，如果超过限制则轮转 (保持原有的简单启动时轮转逻辑)
	if info, err := os.Stat(logFile); err == nil {
		sizeMB := info.Size() / (1024 * 1024)
		if int(sizeMB) >= maxSizeMB {
			timestamp := time.Now().Format("20060102_150405")
			backupFile := fmt.Sprintf("%s.%s", logFile, timestamp)
			_ = os.Rename(logFile, backupFile)
		}
	}

	// 打开日志文件
	file, err := os.OpenFile(logFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return err
	}

	// 配置 zerolog
	// 主 logger 只写文件（同步），stdout 走异步 writer（不阻塞主 goroutine）
	fileOutput := zerolog.ConsoleWriter{Out: file, TimeFormat: "2006-01-02 15:04:05", NoColor: true}

	// 设置日志级别
	var zLevel zerolog.Level
	switch level {
	case DEBUG:
		zLevel = zerolog.DebugLevel
	case INFO:
		zLevel = zerolog.InfoLevel
	case WARN:
		zLevel = zerolog.WarnLevel
	case ERROR:
		zLevel = zerolog.ErrorLevel
	default:
		zLevel = zerolog.InfoLevel
	}
	zerolog.SetGlobalLevel(zLevel)

	// stdout 通过异步 channel 写出，解决 Windows 控制台缓冲区满时 WriteFile 阻塞问题
	asyncOut := newAsyncStdoutWriter(2048)
	stdoutWriter := zerolog.ConsoleWriter{Out: asyncOut, TimeFormat: "2006-01-02 15:04:05"}
	// 主 logger 同时写文件和异步 stdout
	zLog := zerolog.New(zerolog.MultiLevelWriter(fileOutput, stdoutWriter)).With().Timestamp().Logger()
	fLog := zerolog.New(fileOutput).With().Timestamp().Logger()

	defaultLogger = &Logger{
		file:        file,
		zLogger:     zLog,
		fileLogger:  fLog,
		minLevel:    level,
		asyncStdout: asyncOut,
	}

	// 同时替换全局 log，以防甚至第三方库用 log.Print
	log.Logger = zLog

	return nil
}

// GetLogger 获取默认日志记录器
func GetLogger() *Logger {
	if defaultLogger == nil {
		// 默认初始化
		_ = InitLoggerWithRotation(INFO, "logs/wx_channel.log", 5)
	}
	return defaultLogger
}

// SetLevel 设置最小日志级别
func (l *Logger) SetLevel(level LogLevel) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.minLevel = level

	var zLevel zerolog.Level
	switch level {
	case DEBUG:
		zLevel = zerolog.DebugLevel
	case INFO:
		zLevel = zerolog.InfoLevel
	case WARN:
		zLevel = zerolog.WarnLevel
	case ERROR:
		zLevel = zerolog.ErrorLevel
	default:
		zLevel = zerolog.InfoLevel
	}
	zerolog.SetGlobalLevel(zLevel)
}

// Debug 调试日志
func (l *Logger) Debug(format string, args ...interface{}) {
	l.zLogger.Debug().Msgf(format, args...)
}

// Info 信息日志
func (l *Logger) Info(format string, args ...interface{}) {
	l.zLogger.Info().Msgf(format, args...)
}

// Warn 警告日志
func (l *Logger) Warn(format string, args ...interface{}) {
	l.zLogger.Warn().Msgf(format, args...)
}

// Error 错误日志
func (l *Logger) Error(format string, args ...interface{}) {
	l.zLogger.Error().Msgf(format, args...)
}

// Close 关闭日志文件
func (l *Logger) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.asyncStdout != nil {
		l.asyncStdout.Close()
	}
	if l.file != nil {
		return l.file.Close()
	}
	return nil
}

// Info 信息日志
func Info(format string, args ...interface{}) {
	GetLogger().Info(format, args...)
}

// Warn 警告日志
func Warn(format string, args ...interface{}) {
	GetLogger().Warn(format, args...)
}

// Error 错误日志
func Error(format string, args ...interface{}) {
	GetLogger().Error(format, args...)
}

// LogDebug 全局便捷函数
func LogDebug(format string, args ...interface{}) {
	GetLogger().Debug(format, args...)
}

func LogInfo(format string, args ...interface{}) {
	GetLogger().Info(format, args...)
}

func LogWarn(format string, args ...interface{}) {
	GetLogger().Warn(format, args...)
}

func LogError(format string, args ...interface{}) {
	GetLogger().Error(format, args...)
}

// LogComment 记录评论采集操作
func LogComment(videoID, title string, commentCount int, success bool) {
	event := GetLogger().zLogger.Info()
	if !success {
		event = GetLogger().zLogger.Warn()
	}
	status := "成功"
	if !success {
		status = "失败"
	}
	event.Str("type", "评论采集").
		Str("status", status).
		Str("id", videoID).
		Str("title", title).
		Int("count", commentCount).
		Msgf("[评论] %s | %d条", title, commentCount)
}

// LogAPI 记录API调用
func LogAPI(method, path string, statusCode int, duration time.Duration) {
	GetLogger().zLogger.Info().
		Str("type", "API").
		Str("method", method).
		Str("path", path).
		Int("status", statusCode).
		Dur("duration", duration).
		Msgf("%s %s %d", method, path, statusCode)
}

// LogSystemStart 记录系统启动
func LogSystemStart(port int, proxyMode string) {
	GetLogger().zLogger.Info().
		Str("type", "系统启动").
		Int("port", port).
		Str("proxy_mode", proxyMode).
		Msg("服务已启动")
}

// LogSystemShutdown 记录系统关闭
func LogSystemShutdown(reason string) {
	GetLogger().zLogger.Info().
		Str("type", "系统关闭").
		Str("reason", reason).
		Msg("服务正在关闭")
}

// LogConfigLoad 记录配置加载
func LogConfigLoad(configPath string, success bool) {
	status := "成功"
	if !success {
		status = "失败"
	}
	GetLogger().zLogger.Info().
		Str("type", "配置加载").
		Str("path", configPath).
		Str("status", status).
		Msgf("加载配置 %s", status)
}

// LogAuthFailed 记录认证失败
func LogAuthFailed(endpoint, clientIP string) {
	GetLogger().zLogger.Warn().
		Str("type", "认证失败").
		Str("endpoint", endpoint).
		Str("ip", clientIP).
		Msg("访问被拒绝")
}

// LogCORSBlocked 记录CORS拦截
func LogCORSBlocked(origin, endpoint string) {
	GetLogger().zLogger.Warn().
		Str("type", "CORS拦截").
		Str("origin", origin).
		Str("endpoint", endpoint).
		Msg("跨域请求被拦截")
}

// LogDiskSpace 记录磁盘空间检查
func LogDiskSpace(path string, availableGB, totalGB float64) {
	usagePercent := (totalGB - availableGB) / totalGB * 100
	event := GetLogger().zLogger.Debug()
	if usagePercent > 90 {
		event = GetLogger().zLogger.Warn()
	}
	event.Str("type", "磁盘检查").
		Str("path", path).
		Float64("available_gb", availableGB).
		Float64("total_gb", totalGB).
		Float64("usage_percent", usagePercent).
		Msgf("磁盘使用率 %.1f%%", usagePercent)
}

// LogConcurrency 记录并发状态
func LogConcurrency(operation string, active, max int) {
	GetLogger().zLogger.Debug().
		Str("type", "并发控制").
		Str("operation", operation).
		Int("active", active).
		Int("max", max).
		Msg("并发状态更新")
}

// LogRetry 记录重试操作
func LogRetry(operation string, attempt, maxAttempts int, err error) {
	GetLogger().zLogger.Warn().
		Str("type", "重试").
		Str("operation", operation).
		Int("attempt", attempt).
		Int("max_attempts", maxAttempts).
		Err(err).
		Msg("操作重试")
}

// LogCleanup 记录清理操作
func LogCleanup(operation string, itemsRemoved int, success bool) {
	status := "成功"
	if !success {
		status = "失败"
	}
	GetLogger().zLogger.Info().
		Str("type", "清理").
		Str("operation", operation).
		Int("removed", itemsRemoved).
		Str("status", status).
		Msgf("清理完成 %s", status)
}

// FileInfo 仅记录到文件的信息日志
func (l *Logger) FileInfo(format string, args ...interface{}) {
	l.fileLogger.Info().Msgf(format, args...)
}

// LogFileInfo 仅记录到文件的信息日志(全局)
func LogFileInfo(format string, args ...interface{}) {
	GetLogger().FileInfo(format, args...)
}

// LogNetworkWarning 只写服务日志，独立于控制台及普通请求的输出开关。
func LogNetworkWarning(line string) {
	if logger := GetLogger(); logger != nil {
		logger.fileLogger.Warn().Msg(line)
	}
}

// LogFileError 记录已通过 CLI 输出到标准错误的服务错误。
func LogFileError(err error) {
	GetLogger().fileLogger.Error().Err(err).Msg("服务退出")
}
