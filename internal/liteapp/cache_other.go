//go:build !darwin

package liteapp

import "context"

func StartCacheCleanup(context.Context) error { return nil }
