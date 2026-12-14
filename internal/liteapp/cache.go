package liteapp

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"wx_channel/internal/domainpolicy"
	"wx_channel/internal/utils"
)

var cacheFilePattern = regexp.MustCompile(`^[0-9a-f]{16}_0$`)

const cacheVersionFilename = ".wxchannels-liteapp-sdk-version"

type cacheCleanupResult struct {
	matched    int
	deferred   bool
	backupDirs []string
}

func startCacheCleanup(
	ctx context.Context,
	version string,
	profilesRootPath func() (string, error),
	cacheInUse func(context.Context) (bool, error),
	prepareForPlatform func(string, func() (bool, error)) (cacheCleanupResult, error),
) {
	profilesRoot, err := profilesRootPath()
	if err != nil {
		utils.Warn("无法检查微信 LiteApp SDK 缓存：%v", err)
		return
	}
	isRunning := func() (bool, error) { return cacheInUse(ctx) }
	prepare := func() (cacheCleanupResult, error) {
		return prepareSDKCacheForVersion(profilesRoot, version, func() (cacheCleanupResult, error) {
			return prepareForPlatform(profilesRoot, isRunning)
		})
	}
	report := func(result cacheCleanupResult, err error) {
		for _, backupDir := range result.backupDirs {
			utils.Info("✓ 已移走微信 LiteApp SDK 缓存，备份：%s", backupDir)
		}
		if err != nil && ctx.Err() == nil {
			utils.Warn("微信 LiteApp SDK 缓存处理未完成：%v", err)
		}
	}

	result, err := prepare()
	report(result, err)
	if !result.deferred {
		return
	}
	utils.Warn("微信仍在运行。请完全退出微信，应用会自动检查并备份移走 LiteApp SDK 缓存（缓存目录：%s），看到完成提示后再重新打开微信。", profilesRoot)
	go func() {
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				running, err := isRunning()
				if err != nil {
					report(cacheCleanupResult{}, err)
					return
				}
				if running {
					continue
				}
				res, err := prepare()
				report(res, err)
				if !res.deferred {
					if err == nil {
						utils.Info("✓ 微信 LiteApp SDK 缓存检查完成，可以重新打开微信。")
					}
					return
				}
			}
		}
	}()
}

func prepareSDKCacheForVersion(profilesRoot, version string, prepare func() (cacheCleanupResult, error)) (cacheCleanupResult, error) {
	version = strings.TrimSpace(version)
	if version == "" {
		return cacheCleanupResult{}, errors.New("empty version for LiteApp SDK cache cleanup")
	}
	valid, err := isValidCacheDirectory(profilesRoot)
	if err != nil || !valid {
		return cacheCleanupResult{}, err
	}
	versionPath := filepath.Join(profilesRoot, cacheVersionFilename)
	file, err := openCacheFile(versionPath)
	if err != nil && !os.IsNotExist(err) {
		return cacheCleanupResult{}, err
	}
	if err == nil {
		data, readErr := io.ReadAll(io.LimitReader(file, 4096))
		closeErr := file.Close()
		if err := errors.Join(readErr, closeErr); err != nil {
			return cacheCleanupResult{}, err
		}
		if strings.TrimSpace(string(data)) == version {
			return cacheCleanupResult{}, nil
		}
	}
	result, err := prepare()
	if err != nil || result.deferred {
		return result, err
	}
	return result, writeCacheVersion(versionPath, version)
}

func writeCacheVersion(path, version string) error {
	file, err := os.CreateTemp(filepath.Dir(path), cacheVersionFilename+"-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err := io.WriteString(file, version+"\n"); err != nil {
		_ = file.Close()
		return err
	}
	syncErr := file.Sync()
	closeErr := file.Close()
	if err := errors.Join(syncErr, closeErr); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

func prepareSDKCacheWhenIdle(profilesRoot string, isRunning func() (bool, error)) (cacheCleanupResult, error) {
	valid, err := isValidCacheDirectory(profilesRoot)
	if err != nil || !valid {
		return cacheCleanupResult{}, err
	}
	running, err := isRunning()
	if err != nil || running {
		return cacheCleanupResult{deferred: running}, err
	}
	return prepareBrowserCache(profilesRoot, isRunning, sdkCacheKeyMatches)
}

func prepareBrowserCache(profilesRoot string, isRunning func() (bool, error), matchesSimpleKey func([]byte) bool) (cacheCleanupResult, error) {
	result := cacheCleanupResult{}
	profiles, err := os.ReadDir(profilesRoot)
	if os.IsNotExist(err) {
		return result, nil
	}
	if err != nil {
		return result, err
	}
	type candidate struct {
		path      string
		blockfile bool
	}
	var candidates []candidate
	var scanErrors []error
	for _, profile := range profiles {
		if !profile.IsDir() {
			continue
		}
		validProfile, err := isValidCacheDirectory(filepath.Join(profilesRoot, profile.Name()))
		if err != nil {
			scanErrors = append(scanErrors, err)
		}
		if !validProfile {
			continue
		}
		cacheRoot := filepath.Join(profilesRoot, profile.Name(), "Cache")
		cacheDir := filepath.Join(cacheRoot, "Cache_Data")
		validCacheDir := true
		for _, dir := range []string{cacheRoot, cacheDir} {
			valid, err := isValidCacheDirectory(dir)
			if err != nil {
				scanErrors = append(scanErrors, err)
			}
			if !valid {
				validCacheDir = false
				break
			}
		}
		if !validCacheDir {
			continue
		}
		blockfileMatches, err := blockfileCacheMatches(cacheDir)
		if err != nil {
			scanErrors = append(scanErrors, fmt.Errorf("read %s: %w", cacheDir, err))
			continue
		}
		if blockfileMatches {
			candidates = append(candidates, candidate{path: cacheDir, blockfile: true})
			continue
		}
		files, err := os.ReadDir(cacheDir)
		if err != nil {
			scanErrors = append(scanErrors, err)
			continue
		}
		for _, file := range files {
			if !cacheFilePattern.MatchString(file.Name()) || !file.Type().IsRegular() {
				continue
			}
			cachePath := filepath.Join(cacheDir, file.Name())
			matches, err := simpleCacheMatches(cachePath, matchesSimpleKey)
			if err != nil {
				scanErrors = append(scanErrors, fmt.Errorf("read %s: %w", cachePath, err))
			} else if matches {
				candidates = append(candidates, candidate{path: cachePath})
			}
		}
	}
	result.matched = len(candidates)
	for _, c := range candidates {
		running, err := isRunning()
		if err != nil {
			return result, errors.Join(append(scanErrors, err)...)
		}
		if running {
			result.deferred = true
			break
		}
		var backupDir string
		if c.blockfile {
			backupDir, err = moveBlockfileCache(c.path)
		} else {
			backupDir, err = moveSimpleCache(c.path, matchesSimpleKey)
		}
		if err != nil {
			scanErrors = append(scanErrors, err)
		} else if backupDir != "" {
			result.backupDirs = append(result.backupDirs, backupDir)
		}
	}
	return result, errors.Join(scanErrors...)
}

func isValidCacheDirectory(path string) (bool, error) {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return info.IsDir() && info.Mode()&os.ModeSymlink == 0, nil
}

func simpleCacheMatches(path string, matchesKey func([]byte) bool) (bool, error) {
	file, err := openCacheFile(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer file.Close()
	var header [24]byte
	if _, err := io.ReadFull(file, header[:]); err != nil {
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			return false, nil
		}
		return false, err
	}
	// Chromium Simple Cache v5: magic, version, key length, key hash, padding.
	if binary.LittleEndian.Uint64(header[:8]) != 0xfcfb6d1ba7725c30 || binary.LittleEndian.Uint32(header[8:12]) != 5 {
		return false, nil
	}
	keyLength := binary.LittleEndian.Uint32(header[12:16])
	if keyLength == 0 || keyLength > 16*1024 {
		return false, nil
	}
	key := make([]byte, keyLength)
	if _, err := io.ReadFull(file, key); err != nil {
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			return false, nil
		}
		return false, err
	}
	return matchesKey(key), nil
}

func parsedCacheURL(key []byte) *url.URL {
	cacheKey := string(key)
	urlStart := strings.Index(cacheKey, "https://")
	// 分区缓存键可能以站点地址开头，实际资源 URL 位于最后一个空格之后。
	if resourceStart := strings.LastIndex(cacheKey, " https://"); resourceStart >= 0 {
		urlStart = resourceStart + 1
	}
	if urlStart < 0 {
		return nil
	}
	resourceURL, err := url.Parse(cacheKey[urlStart:])
	if err != nil || resourceURL.User != nil {
		return nil
	}
	return resourceURL
}

func sdkCacheKeyMatches(key []byte) bool {
	resourceURL := parsedCacheURL(key)
	return resourceURL != nil && domainpolicy.IsLiteAppSDKResource(resourceURL.Host, resourceURL.Path)
}

func darwinCacheKeyMatches(key []byte) bool {
	resourceURL := parsedCacheURL(key)
	if resourceURL == nil {
		return false
	}
	if domainpolicy.IsLiteAppSDKResource(resourceURL.Host, resourceURL.Path) {
		return true
	}
	// 同一个 Web 模块由 ScriptHandler 改写，并在执行时发出 APILoaded。
	const prefix = "/t/wx_fed/finder/web/web-finder/res/js/virtual_svg-icons-register."
	return domainpolicy.NormalizeHost(resourceURL.Host) == "res.wx.qq.com" &&
		strings.HasPrefix(resourceURL.Path, prefix) && strings.HasSuffix(resourceURL.Path, ".js") &&
		!strings.Contains(resourceURL.Path[len(prefix):], "/")
}

func moveSimpleCache(cachePath string, matchesKey func([]byte) bool) (string, error) {
	matches, err := simpleCacheMatches(cachePath, matchesKey)
	if err != nil || !matches {
		return "", err
	}
	var sourcePaths []string
	entryPrefix := strings.TrimSuffix(cachePath, "_0")
	for _, suffix := range []string{"_0", "_1", "_s"} {
		path := entryPrefix + suffix
		info, err := os.Lstat(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return "", err
		}
		if !info.Mode().IsRegular() {
			return "", fmt.Errorf("refusing to move non-regular cache file: %s", path)
		}
		sourcePaths = append(sourcePaths, path)
	}
	if len(sourcePaths) == 0 || sourcePaths[0] != cachePath {
		return "", nil
	}
	profileDir := filepath.Dir(filepath.Dir(filepath.Dir(cachePath)))
	backupDir, err := newCacheBackupDir(profileDir)
	if err != nil {
		return "", err
	}
	for index, path := range sourcePaths {
		if err := os.Rename(path, filepath.Join(backupDir, filepath.Base(path))); err != nil {
			moveErrors := []error{fmt.Errorf("move %s to %s: %w", path, backupDir, err)}
			for _, prevPath := range sourcePaths[:index] {
				if _, statErr := os.Lstat(prevPath); !os.IsNotExist(statErr) {
					moveErrors = append(moveErrors, fmt.Errorf("cache path reappeared; backup retained at %s", backupDir))
					continue
				}
				moveErrors = append(moveErrors, os.Rename(filepath.Join(backupDir, filepath.Base(prevPath)), prevPath))
			}
			return "", errors.Join(moveErrors...)
		}
	}
	return backupDir, nil
}

func newCacheBackupDir(profileDir string) (string, error) {
	backupRoot := filepath.Join(profileDir, "wxchannels-liteapp-sdk-backup")
	if err := os.MkdirAll(backupRoot, 0700); err != nil {
		return "", err
	}
	valid, err := isValidCacheDirectory(backupRoot)
	if err != nil {
		return "", err
	}
	if !valid {
		return "", fmt.Errorf("invalid cache backup directory: %s", backupRoot)
	}
	return os.MkdirTemp(backupRoot, time.Now().Format("20060102-150405")+"-*")
}

const blockfileIndexHeaderSize = 368

func blockfileCacheMatches(cacheDir string) (bool, error) {
	index, err := openCacheFile(filepath.Join(cacheDir, "index"))
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer index.Close()
	var header [blockfileIndexHeaderSize]byte
	if _, err := io.ReadFull(index, header[:]); err != nil {
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			return false, nil
		}
		return false, err
	}
	u32 := binary.LittleEndian.Uint32
	version := u32(header[4:8])
	if u32(header[:4]) != 0xc103cac3 || (version != 0x20000 && version != 0x20001 && version != 0x30000) {
		return false, nil
	}
	tableLen := u32(header[28:32])
	if tableLen == 0 {
		tableLen = 0x10000
	}
	if tableLen > 1<<20 {
		return false, fmt.Errorf("invalid Blockfile index table length: %d", tableLen)
	}
	table := make([]byte, int(tableLen)*4)
	if _, err := io.ReadFull(index, table); err != nil {
		return false, err
	}
	reader := blockfileReader{dir: cacheDir, files: make(map[uint32]*os.File)}
	defer reader.close()
	visited := make(map[uint32]bool)
	for offset := 0; offset < len(table); offset += 4 {
		for addr := u32(table[offset : offset+4]); addr != 0; {
			if visited[addr] {
				return false, fmt.Errorf("duplicate or cyclic Blockfile entry: %08x", addr)
			}
			if len(visited) >= 1<<20 {
				return false, errors.New("too many Blockfile entries")
			}
			visited[addr] = true
			if (addr>>28)&7 != 2 {
				return false, fmt.Errorf("invalid Blockfile entry address: %08x", addr)
			}
			entry, err := reader.read(addr, 256*int(1+(addr>>24)&3))
			if err != nil {
				return false, err
			}
			if u32(entry[20:24]) == 0 { // ENTRY_NORMAL
				keyLen := u32(entry[32:36])
				longKey := u32(entry[36:40])
				if keyLen > 0 && keyLen <= 16*1024 {
					var key []byte
					if longKey != 0 {
						key, err = reader.read(longKey, int(keyLen)+1)
						if err != nil {
							return false, err
						}
					} else if int(keyLen) < len(entry)-96 {
						key = entry[96 : 96+int(keyLen)+1]
					}
					if len(key) == int(keyLen)+1 && key[keyLen] == 0 && sdkCacheKeyMatches(key[:keyLen]) {
						return true, nil
					}
				}
			}
			addr = u32(entry[4:8])
		}
	}
	return false, nil
}

func openCacheFile(path string) (*os.File, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("refusing to read non-regular cache file: %s", path)
	}
	return os.Open(path)
}

type blockfileReader struct {
	dir   string
	files map[uint32]*os.File
}

func (r *blockfileReader) close() {
	for _, file := range r.files {
		_ = file.Close()
	}
}

func (r *blockfileReader) read(addr uint32, length int) ([]byte, error) {
	if addr&0x80000000 == 0 || ((addr>>28)&7 != 0 && addr&0x0c000000 != 0) {
		return nil, fmt.Errorf("invalid Blockfile address: %08x", addr)
	}
	fileType := (addr >> 28) & 7
	fileNumber := (addr >> 16) & 255
	name := fmt.Sprintf("data_%d", fileNumber)
	var offset int64
	var blockSize uint32
	if fileType == 0 {
		fileNumber = addr & 0x0fffffff
		name = fmt.Sprintf("f_%06x", fileNumber)
	} else {
		switch fileType {
		case 2:
			blockSize = 256
		case 3:
			blockSize = 1024
		case 4:
			blockSize = 4096
		default:
			return nil, fmt.Errorf("unsupported Blockfile address: %08x", addr)
		}
		if length > int(blockSize*(1+(addr>>24)&3)) {
			return nil, errors.New("Blockfile key exceeds allocated blocks")
		}
		offset = 8192 + int64(addr&0xffff)*int64(blockSize)
	}
	fileID := (fileType << 28) | fileNumber
	file := r.files[fileID]
	if file == nil {
		var err error
		file, err = openCacheFile(filepath.Join(r.dir, name))
		if err != nil {
			return nil, err
		}
		r.files[fileID] = file
		if fileType != 0 {
			var header [16]byte
			if _, err := file.ReadAt(header[:], 0); err != nil {
				return nil, err
			}
			u32 := binary.LittleEndian.Uint32
			if u32(header[:4]) != 0xc104cac3 || u32(header[4:8]) != 0x20000 || uint32(binary.LittleEndian.Uint16(header[8:10])) != fileNumber || u32(header[12:16]) != blockSize {
				return nil, fmt.Errorf("invalid Blockfile header: %s", name)
			}
		}
	}
	data := make([]byte, length)
	_, err := file.ReadAt(data, offset)
	return data, err
}

func moveBlockfileCache(cacheDir string) (string, error) {
	for _, dir := range []string{filepath.Dir(cacheDir), cacheDir} {
		valid, err := isValidCacheDirectory(dir)
		if err != nil {
			return "", err
		}
		if !valid {
			return "", fmt.Errorf("invalid cache directory: %s", dir)
		}
	}
	matches, err := blockfileCacheMatches(cacheDir)
	if err != nil || !matches {
		return "", err
	}
	backupDir, err := newCacheBackupDir(filepath.Dir(filepath.Dir(cacheDir)))
	if err != nil {
		return "", err
	}
	if err := os.Rename(cacheDir, filepath.Join(backupDir, "Cache_Data")); err != nil {
		return "", fmt.Errorf("move %s to %s: %w", cacheDir, backupDir, err)
	}
	return backupDir, nil
}
