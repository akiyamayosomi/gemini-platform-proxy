package api

import (
	"bufio"
	"crypto/subtle"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
)

// APIKeyManager 管理个人服务的服务密钥。
type APIKeyManager struct { //nolint:govet
	mu       sync.RWMutex
	keys     map[string]string // api_key -> name
	keysFile string
}

// NewAPIKeyManager 创建 API 密钥管理器。
func NewAPIKeyManager() *APIKeyManager {
	return &APIKeyManager{keys: map[string]string{}, keysFile: keysFilePath()} //nolint:exhaustruct
}

func keysFilePath() string {
	if p := os.Getenv("GPP_API_KEYS"); p != "" {
		return p
	}
	if exe, err := os.Executable(); err == nil {
		p := filepath.Join(filepath.Dir(exe), "config", "api_keys.txt")
		if _, errStat := os.Stat(p); errStat == nil { //nolint:govet
			return p
		}
	}
	return filepath.Join("config", "api_keys.txt")
}

// LoadKeys 从 config/api_keys.txt 加载密钥。
// 格式：name:api_key:description（每行一条），api_key 支持 sk- 前缀或 16 至 128 位字母、数字、下划线与短横线。
func (m *APIKeyManager) LoadKeys() bool {
	f, err := os.Open(m.keysFile)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()

	m.mu.Lock()
	defer m.mu.Unlock()
	return m.loadKeysUnlocked(f)
}

// loadKeysUnlocked 解析已打开的密钥文件并重建内存表。调用方必须已持有 m.mu。
func (m *APIKeyManager) loadKeysUnlocked(f *os.File) bool {
	m.keys = map[string]string{}

	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.SplitN(line, ":", 3)
		if len(parts) < 2 {
			continue
		}
		name := strings.TrimSpace(parts[0])
		key := strings.TrimSpace(parts[1])
		if !validManagedServiceKey(key) {
			continue
		}
		m.keys[key] = name
	}
	if errScan := sc.Err(); errScan != nil { //nolint:govet
		return false
	}
	return true
}

// Authenticate 使用单次读锁与恒定时间遍历校验密钥并返回名称，防止时序侧信道泄露。
func (m *APIKeyManager) Authenticate(key string) (string, bool) {
	if m == nil {
		return "", false
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return "", false
	}
	keyBytes := []byte(key)
	m.mu.RLock()
	defer m.mu.RUnlock()
	var matchedName string
	matched := 0
	for storedKey, name := range m.keys {
		if subtle.ConstantTimeCompare([]byte(storedKey), keyBytes) == 1 {
			matchedName = name
			matched = 1
		}
	}
	return matchedName, matched == 1
}

// ValidateKey 校验密钥是否有效。
func (m *APIKeyManager) ValidateKey(key string) bool {
	_, ok := m.Authenticate(key)
	return ok
}

// Count 返回已加载的密钥数。
func (m *APIKeyManager) Count() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.keys)
}

// extractAPIKey 从请求提取 API key：
// Bearer 头 > x-goog-api-key 头 > query 参数 key。
func extractAPIKey(r *http.Request) string {
	if auth := r.Header.Get("Authorization"); auth != "" && strings.HasPrefix(strings.ToLower(auth), "bearer ") {
		return strings.TrimSpace(auth[7:])
	}
	if g := r.Header.Get("x-goog-api-key"); g != "" {
		return strings.TrimSpace(g)
	}
	if k := r.URL.Query().Get("key"); k != "" {
		return strings.TrimSpace(k)
	}
	return ""
}

// 以下方法读写 api_keys.txt 并在修改后重新加载内存索引。

// apiKeyEntry 是密钥文件里的一行（name、key、可选描述）。
type apiKeyEntry struct {
	Name        string
	Key         string
	Description string
}

// readEntries 解析 api_keys.txt 为有序条目列表（跳过空行/注释/字段不足的行）。
func (m *APIKeyManager) readEntries() ([]apiKeyEntry, error) {
	f, err := os.Open(m.keysFile)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil // 文件不存在视为空列表
		}
		return nil, err
	}
	defer func() { _ = f.Close() }()

	var out []apiKeyEntry
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.SplitN(line, ":", 3)
		if len(parts) < 2 {
			continue
		}
		e := apiKeyEntry{Name: strings.TrimSpace(parts[0]), Key: strings.TrimSpace(parts[1])} //nolint:exhaustruct
		if len(parts) >= 3 {
			e.Description = strings.TrimSpace(parts[2])
		}
		out = append(out, e)
	}
	return out, sc.Err() //nolint:wrapcheck
}

// writeEntries 原子写回 api_keys.txt（先写 .tmp 再 rename），保留三段格式与表头。
func (m *APIKeyManager) writeEntries(entries []apiKeyEntry) error {
	if dir := filepath.Dir(m.keysFile); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	var b strings.Builder
	b.WriteString("# 格式: name:key:description （由管理面板维护）\n")
	for _, e := range entries {
		if e.Name == "" || e.Key == "" {
			continue
		}
		b.WriteString(e.Name)
		b.WriteByte(':')
		b.WriteString(e.Key)
		if e.Description != "" {
			b.WriteByte(':')
			b.WriteString(e.Description)
		}
		b.WriteByte('\n')
	}
	// 使用随机临时文件写入后再原子重命名，权限设为 0600，避免并发写互相覆盖。
	tmp, err := os.CreateTemp(filepath.Dir(m.keysFile), ".api_keys-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName) // rename 成功后此路径已不存在，Remove 报错无害
	}()
	if _, err = tmp.WriteString(b.String()); err != nil { //nolint:govet
		return err
	}
	_ = tmp.Chmod(0o600)
	if err = tmp.Close(); err != nil { //nolint:govet
		return err
	}
	if err = os.Rename(tmpName, m.keysFile); err != nil {
		return err //nolint:wrapcheck
	}
	_ = os.Chmod(m.keysFile, 0o600)
	return nil
}

// List 返回当前所有密钥条目（供 admin 列表展示；调用方负责脱敏，勿直接回明文 key）。
func (m *APIKeyManager) List() ([]apiKeyEntry, error) {
	return m.readEntries()
}

// Add 新增或按名称覆盖一个密钥，写回文件并刷新内存索引。全程持有互斥锁以避免并发写互相覆盖。
func (m *APIKeyManager) Add(name, key, description string) error {
	if containsControlChars(name) || containsControlChars(key) || containsControlChars(description) {
		return errors.New("密钥名称、内容或描述包含控制字符")
	}
	name = strings.TrimSpace(name)
	key = strings.TrimSpace(key)
	description = strings.TrimSpace(description)
	if name == "" || strings.Contains(name, ":") {
		return errors.New("密钥名称不能为空且不能包含冒号")
	}
	if key == "" || strings.Contains(key, ":") || !validManagedServiceKey(key) {
		return errors.New("服务密钥格式无效")
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	entries, err := m.readEntries()
	if err != nil {
		return err
	}
	kept := entries[:0:0] // 新切片，不复用底层数组
	for _, e := range entries {
		if e.Name != name {
			kept = append(kept, e)
		}
	}
	kept = append(kept, apiKeyEntry{Name: name, Key: key, Description: description})
	if errW := m.writeEntries(kept); errW != nil {
		return errW
	}
	m.reloadKeysUnlocked()
	return nil
}

// Delete 按 name 删除一个密钥，写回文件并重载内存。返回 false 表示未找到该名称。
// 未找到时调用方返回 404。加锁语义同 Add。
func (m *APIKeyManager) Delete(name string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	entries, err := m.readEntries()
	if err != nil {
		return false, err
	}
	kept := entries[:0:0]
	for _, e := range entries {
		if e.Name != name {
			kept = append(kept, e)
		}
	}
	if len(kept) == len(entries) {
		return false, nil // 没删掉任何条目
	}
	if errW := m.writeEntries(kept); errW != nil {
		return false, errW
	}
	m.reloadKeysUnlocked()
	return true, nil
}

// reloadKeysUnlocked 在已持有 m.mu 时重新读取密钥文件并刷新内存表。
func (m *APIKeyManager) reloadKeysUnlocked() {
	f, err := os.Open(m.keysFile)
	if err != nil {
		return
	}
	defer func() { _ = f.Close() }()
	_ = m.loadKeysUnlocked(f)
}

var opaqueServiceKeyPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{16,128}$`)

func containsControlChars(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool {
		return r < 0x20 || r == 0x7f
	}) >= 0
}

func validManagedServiceKey(key string) bool {
	if containsControlChars(key) || strings.ContainsAny(key, ": \t") {
		return false
	}
	return (strings.HasPrefix(key, "sk-") && len(key) > 3) || opaqueServiceKeyPattern.MatchString(key)
}

func maskKey(k string) string {
	k = strings.TrimSpace(k)
	if k == "" {
		return ""
	}
	dots := strings.Repeat("•", 20)
	runes := []rune(k)
	switch {
	case len(runes) >= 12:
		return string(runes[:6]) + dots + string(runes[len(runes)-4:])
	case len(runes) >= 6:
		return string(runes[:2]) + dots + string(runes[len(runes)-2:])
	default:
		return dots
	}
}
