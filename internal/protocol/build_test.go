package protocol

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"sync"
	"testing"
	"time"
)

func TestBinaryInfoUsesExecutableFingerprintAndModificationTime(t *testing.T) {
	name, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(name)
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		t.Fatal(err)
	}
	wantHash := hex.EncodeToString(h.Sum(nil))[:8]
	wantTime := info.ModTime().UTC().Format(time.RFC3339)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			hash, stamp := BinaryInfo()
			if hash != wantHash || stamp != wantTime {
				t.Errorf("BinaryInfo = (%q, %q), want (%q, %q)", hash, stamp, wantHash, wantTime)
			}
		}()
	}
	wg.Wait()
}
