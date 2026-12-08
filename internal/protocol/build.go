package protocol

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"sync"
	"time"
)

var buildOnce sync.Once
var binaryHash, buildTime string

// BinaryInfo 只在进程首次读取时计算实际二进制指纹，不依赖开发版本号。
func BinaryInfo() (string, string) {
	buildOnce.Do(func() {
		if name, err := os.Executable(); err == nil {
			if info, err := os.Stat(name); err == nil {
				buildTime = info.ModTime().UTC().Format(time.RFC3339)
			}
			if f, err := os.Open(name); err == nil {
				defer f.Close()
				h := sha256.New()
				if _, err := io.Copy(h, f); err == nil {
					binaryHash = hex.EncodeToString(h.Sum(nil))[:8]
				}
			}
		}
	})
	return binaryHash, buildTime
}
