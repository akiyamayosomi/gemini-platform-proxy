package transport

import "fmt"

// adoptForTest 仅供包内单元测试直接向 entryPoolManager 注入测试实例。
func (m *entryPoolManager) adoptForTest(uri string, newBox boxCloser, socksAddr string) error {
	key := normalizeURI(uri)

	m.mu.Lock()
	defer m.mu.Unlock()

	if m.stopped {
		if newBox != nil {
			_ = newBox.Close()
		}
		return fmt.Errorf("entry proxy pool已停止")
	}
	if m.instances == nil {
		m.instances = make(map[string]*entryInstance)
	}
	if old, exists := m.instances[key]; exists {
		if old.box != nil {
			_ = old.box.Close()
		}
	}
	m.instances[key] = &entryInstance{uri: uri, box: newBox, socksAddr: socksAddr}
	m.rebuildOrderLocked()
	return nil
}
