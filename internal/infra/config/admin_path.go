package config

import (
	"crypto/rand"
	"errors"
	"math/big"
	"regexp"
)

var adminPathPattern = regexp.MustCompile(`^[A-Za-z0-9]{16}$`)

func ValidAdminPath(value string) bool { return adminPathPattern.MatchString(value) }

func GenerateAdminPath() (string, error) {
	const alphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	out := make([]byte, 16)
	for i := range out {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
		if err != nil {
			return "", err
		}
		out[i] = alphabet[n.Int64()]
	}
	return string(out), nil
}

// EnsureAdminPathTracked 确保 config.json 中存在合法 admin_path，并返回是否为新生成。
func EnsureAdminPathTracked() (string, bool, error) {
	value := Load().AdminPath
	if value != "" {
		if !ValidAdminPath(value) {
			return "", false, errors.New("admin_path 必须为 16 位英文字母或数字")
		}
		return value, false, nil
	}
	value, err := GenerateAdminPath()
	if err != nil {
		return "", false, err
	}
	if err := WriteSettings(map[string]any{"admin_path": value}); err != nil {
		return "", false, err
	}
	return value, true, nil
}

func EnsureAdminPath() error {
	_, _, err := EnsureAdminPathTracked()
	return err
}

func AdminPath(c ConfigProvider) string {
	if p, ok := c.(interface{ AdminPath() string }); ok {
		return p.AdminPath()
	}
	return ""
}

func (a configAccessor) AdminPath() string { return a.load().AdminPath }
