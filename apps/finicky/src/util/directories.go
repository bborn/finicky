package util

/*
#include <stdlib.h>
#include "info.h"
*/
import "C"
import (
	"fmt"
	"os"
	"strings"
	"sync"
	"unsafe"
)

var (
	homeCacheMu   sync.RWMutex
	cachedHomeKey string
	cachedHomeVal string

	cacheDirMu       sync.RWMutex
	cachedCacheKey   string
	cachedCacheDir   string
)

func envHomeKey() string {
	return os.Getenv("HOME") + "\x00" + os.Getenv("CFFIXED_USER_HOME")
}

// UserHomeDir returns the user's home directory using NSHomeDirectory
func UserHomeDir() (string, error) {
	key := envHomeKey()
	homeCacheMu.RLock()
	if cachedHomeVal != "" && cachedHomeKey == key {
		val := cachedHomeVal
		homeCacheMu.RUnlock()
		return val, nil
	}
	homeCacheMu.RUnlock()

	cDir := C.getNSHomeDirectory()
	defer C.free(unsafe.Pointer(cDir))
	dir := C.GoString(cDir)
	if dir == "" {
		return "", fmt.Errorf("failed to get user home directory")
	}

	homeCacheMu.Lock()
	cachedHomeKey = key
	cachedHomeVal = dir
	homeCacheMu.Unlock()
	return dir, nil
}

// ShortenPath replaces the user's home directory prefix with ~.
func ShortenPath(path string) string {
	home, err := UserHomeDir()
	if err != nil || home == "" {
		return path
	}
	if path == home || strings.HasPrefix(path, home+"/") {
		return "~" + path[len(home):]
	}
	return path
}

// UserCacheDir returns the user's cache directory using NSSearchPathForDirectoriesInDomains
func UserCacheDir() (string, error) {
	key := envHomeKey()
	cacheDirMu.RLock()
	if cachedCacheDir != "" && cachedCacheKey == key {
		val := cachedCacheDir
		cacheDirMu.RUnlock()
		return val, nil
	}
	cacheDirMu.RUnlock()

	cDir := C.getNSCacheDirectory()
	if cDir == nil {
		return "", fmt.Errorf("failed to get user cache directory")
	}
	defer C.free(unsafe.Pointer(cDir))
	dir := C.GoString(cDir)
	if dir == "" {
		return "", fmt.Errorf("failed to get user cache directory")
	}

	cacheDirMu.Lock()
	cachedCacheKey = key
	cachedCacheDir = dir
	cacheDirMu.Unlock()
	return dir, nil
}
