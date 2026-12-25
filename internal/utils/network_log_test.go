package utils

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

func TestNetworkWarningInServiceLog(t *testing.T) {
	old, global, level := defaultLogger, log.Logger, zerolog.GlobalLevel()
	defer func() {
		defaultLogger, log.Logger = old, global
		zerolog.SetGlobalLevel(level)
	}()
	path := filepath.Join(t.TempDir(), "wx_channel.log")
	if err := InitLoggerWithRotation(INFO, path, 5); err != nil {
		t.Fatal(err)
	}
	defer GetLogger().Close()
	const line = "[SunnyNet][network] stage=tcp reason=timeout"
	LogNetworkWarning(line)
	data, err := os.ReadFile(path)
	if err != nil || strings.Count(string(data), line) != 1 {
		t.Fatal("network warning missing", err)
	}
}
