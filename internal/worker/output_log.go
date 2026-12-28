package worker

import (
	"os"
	"path/filepath"
	"sync"
)

const outputLogLimit = 64 << 20

// outputLog 并发安全写入器：支持 ACP 流式写入与主执行循环同步刷盘。
type outputLog struct {
	mu          sync.Mutex
	file        *os.File
	size, limit int64
}

func openOutputLog(dir string, limit int64) (*outputLog, error) {
	if limit <= 0 {
		limit = outputLogLimit
	}
	f, err := os.OpenFile(filepath.Join(dir, "output.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	return &outputLog{file: f, size: info.Size(), limit: limit}, nil
}

func (l *outputLog) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return nil
	}
	return l.file.Close()
}

func (l *outputLog) Sync() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return nil
	}
	return l.file.Sync()
}

func (l *outputLog) rotateLocked() error {
	path := l.file.Name()
	if err := l.file.Close(); err != nil {
		return err
	}
	if err := os.Rename(path, path+".1"); err != nil {
		return err
	}
	fresh, err := openOutputLog(filepath.Dir(path), l.limit)
	if err != nil {
		return err
	}
	l.file = fresh.file
	l.size = fresh.size
	return nil
}

func (l *outputLog) Write(data []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	written := 0
	for len(data) > 0 {
		if l.size >= l.limit {
			if err := l.rotateLocked(); err != nil {
				return written, err
			}
		}
		n, err := l.file.Write(data[:min(int64(len(data)), l.limit-l.size)])
		l.size += int64(n)
		written += n
		if err != nil {
			return written, err
		}
		data = data[n:]
	}
	if l.size >= l.limit {
		return written, l.rotateLocked()
	}
	return written, nil
}
