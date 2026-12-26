//go:build !darwin

package tray

// EnsureDarwinAppIcon 在非 macOS 平台上为空实现。
func EnsureDarwinAppIcon(string) (bool, error) {
	return false, nil
}
