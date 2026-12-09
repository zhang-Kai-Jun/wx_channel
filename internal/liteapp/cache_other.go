//go:build !darwin && !windows

package liteapp

import "context"

func StartCacheCleanup(ctx context.Context, fallbackVersion string) {}
