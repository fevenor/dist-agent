package worker

import (
	"os"
	"path/filepath"
)

const outputLogLimit = 64 << 20

// outputLog 由单个执行器或持有 dispatchMu 的 Hook 写入。exec 对相同的 stdout/stderr Writer 串行写入。
type outputLog struct {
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
func (l *outputLog) Close() error { return l.file.Close() }
func (l *outputLog) rotate() error {
	path := l.file.Name()
	if err := l.Close(); err != nil {
		return err
	}
	if err := os.Rename(path, path+".1"); err != nil {
		return err
	}
	fresh, err := openOutputLog(filepath.Dir(path), l.limit)
	if err != nil {
		return err
	}
	*l = *fresh
	return nil
}
func (l *outputLog) Write(data []byte) (int, error) {
	written := 0
	for len(data) > 0 {
		if l.size >= l.limit {
			if err := l.rotate(); err != nil {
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
		return written, l.rotate()
	}
	return written, nil
}
