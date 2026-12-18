package exitpool

type Node struct {
	Type     string `json:"type"`
	Name     string `json:"name"`
	RawURI   string `json:"raw_uri"`
	Disabled bool   `json:"disabled"`
	Locked   bool   `json:"locked"`
}

type NodeHealth struct {
	ProbeTotal           int     `json:"probe_total,omitempty"`
	ProbeFailures        int     `json:"probe_failures,omitempty"`
	ProbeConsecutive     int     `json:"probe_consecutive,omitempty"`
	probeRevision        uint64
	NetworkFailureStreak int     `json:"network_failure_streak"`
	SuccessCount         int     `json:"success_count"`
	FailCount            int     `json:"fail_count"`
	ConsecutiveFailures  int     `json:"consecutive_failures"`
	LastTestMs           float64 `json:"last_test_ms"`
	LastTestError        string  `json:"last_test_error"`
	LastSuccessAt        int64   `json:"last_success_at"`
	LastFailAt           int64   `json:"last_fail_at"`
	CooldownUntil        int64   `json:"cooldown_until"`
	DisabledByHealth     bool    `json:"disabled_by_health"`
}

type TestProgress struct {
	Error       string `json:"error,omitempty"`
	Running     bool   `json:"running"`
	Paused      bool   `json:"paused"`
	Terminated  bool   `json:"terminated"`
	Total       int    `json:"total"`
	Done        int    `json:"done"`
	OkCount     int    `json:"ok_count"`
	FailCount   int    `json:"fail_count"`
	SkipCount   int    `json:"skip_count,omitempty"`
	CurrentNode string `json:"current_node"`
}

func (m *Manager) AllRawURIs() []string {
	m.mu.RLock()
	if m.loaded && !m.loadDirty {
		uris := make([]string, 0, len(m.nodeList))
		for _, n := range m.nodeList {
			uris = append(uris, n.RawURI)
		}
		m.mu.RUnlock()
		return uris
	}
	m.mu.RUnlock()

	m.mu.Lock()
	m.ensureLoaded()
	uris := make([]string, 0, len(m.nodeList))
	for _, n := range m.nodeList {
		uris = append(uris, n.RawURI)
	}
	m.mu.Unlock()
	return uris
}

func (m *Manager) GetTestProgress() TestProgress {
	m.progressMu.RLock()
	defer m.progressMu.RUnlock()
	return m.progress
}

func (m *Manager) IsTestRunning() bool {
	m.progressMu.RLock()
	defer m.progressMu.RUnlock()
	return m.progress.Running
}

func (m *Manager) StartTestProgress(total int) bool {
	m.progressMu.Lock()
	defer m.progressMu.Unlock()
	if m.progress.Running {
		return false
	}
	m.progress = TestProgress{
		Running:     true,
		Paused:      false,
		Terminated:  false,
		Total:       total,
		Done:        0,
		OkCount:     0,
		FailCount:   0,
		CurrentNode: "准备中...",
	}
	return true
}

func (m *Manager) UpdateTestProgress(nodeName string, ok bool) {
	m.progressMu.Lock()
	defer m.progressMu.Unlock()
	if !m.progress.Running || m.progress.Terminated {
		return
	}
	m.progress.Done++
	if ok {
		m.progress.OkCount++
	} else {
		m.progress.FailCount++
	}
	m.progress.CurrentNode = nodeName
}

func (m *Manager) SkipTestProgress(nodeName string) {
	m.progressMu.Lock()
	defer m.progressMu.Unlock()
	if m.progress.Running && !m.progress.Terminated {
		m.progress.Done++
		m.progress.SkipCount++
		m.progress.CurrentNode = nodeName
	}
}

func (m *Manager) FinishTestProgress() {
	m.progressMu.Lock()
	defer m.progressMu.Unlock()
	m.progress.Running = false
	m.progress.Paused = false
	m.progress.CurrentNode = "测试完成"
	if m.progress.Error != "" {
		m.progress.CurrentNode = "测速异常停止"
		m.progress.Terminated = true
	}
	m.testControl.Broadcast()
}

func (m *Manager) SetTestError(message string) {
	m.progressMu.Lock()
	defer m.progressMu.Unlock()
	if m.progress.Running {
		m.progress.Error = message
	}
}

func (m *Manager) PauseTestProgress() {
	m.progressMu.Lock()
	defer m.progressMu.Unlock()
	if m.progress.Running && !m.progress.Terminated {
		m.progress.Paused = true
		m.progress.CurrentNode = "已暂停..."
	}
}

func (m *Manager) ResumeTestProgress() {
	m.progressMu.Lock()
	defer m.progressMu.Unlock()
	if m.progress.Running && m.progress.Paused {
		m.progress.Paused = false
		m.progress.CurrentNode = "恢复测试中..."
		m.testControl.Broadcast()
	}
}

func (m *Manager) TerminateTestProgress() {
	m.progressMu.Lock()
	defer m.progressMu.Unlock()
	if m.progress.Running {
		m.progress.Terminated = true
		m.progress.Paused = false
		m.progress.CurrentNode = "正在终止..."
		m.testControl.Broadcast()
	}
}

func (m *Manager) CheckTestControl() bool {
	m.progressMu.Lock()
	defer m.progressMu.Unlock()
	for m.progress.Running && m.progress.Paused && !m.progress.Terminated {
		m.testControl.Wait()
	}
	return !m.progress.Running || m.progress.Terminated
}

func (m *Manager) rebuildNodeNameMapUnsafe() {
	m.subscriptionIdentities = nil
	names := make(map[string]string, len(m.nodeList))
	m.nodePositions = make(map[string]int, len(m.nodeList))
	for i, n := range m.nodeList {
		if m.googleBlockedUnsafe(n.RawURI) {
			m.nodeList[i].Disabled = true
			if h := m.healthMap[n.RawURI]; h != nil && h.DisabledByHealth {
				h.DisabledByHealth = false
				h.probeRevision++
			}
		} else if m.expressQuarantinedUnsafe(n.RawURI) && !n.Disabled {
			m.nodeList[i].Disabled = true
			h := m.healthMap[n.RawURI]
			if h == nil {
				h = &NodeHealth{}
				m.healthMap[n.RawURI] = h
			}
			h.DisabledByHealth = true
			h.probeRevision++
		}
		m.nodePositions[n.RawURI] = i
		names[n.RawURI] = n.Name
	}
	m.nodeNameMap = names
}

func (m *Manager) NodeName(uri string) string {
	m.mu.RLock()
	if m.loaded && !m.loadDirty {
		name, ok := m.nodeNameMap[uri]
		m.mu.RUnlock()
		if ok {
			return name
		}
		return "Unknown"
	}
	m.mu.RUnlock()

	m.mu.Lock()
	m.ensureLoaded()
	name, ok := m.nodeNameMap[uri]
	m.mu.Unlock()
	if ok {
		return name
	}
	return "Unknown"
}

func (m *Manager) URIForName(name string) string {
	if name == "" {
		return ""
	}
	m.mu.RLock()
	if m.loaded && !m.loadDirty {
		uri := m.uriForNameUnsafe(name)
		m.mu.RUnlock()
		return uri
	}
	m.mu.RUnlock()

	m.mu.Lock()
	m.ensureLoaded()
	uri := m.uriForNameUnsafe(name)
	m.mu.Unlock()
	return uri
}

func (m *Manager) uriForNameUnsafe(name string) string {
	for _, n := range m.nodeList {
		if n.Name == name {
			return n.RawURI
		}
	}
	return name
}

func (m *Manager) nodePositionUnsafe(uri string) (int, bool) {
	if m.nodePositions == nil {
		m.nodePositions = make(map[string]int, len(m.nodeList))
		for i, n := range m.nodeList {
			m.nodePositions[n.RawURI] = i
		}
	}
	i, ok := m.nodePositions[uri]
	return i, ok
}

func (m *Manager) SetTestProgressTotal(total int) {
	m.progressMu.Lock()
	defer m.progressMu.Unlock()
	if m.progress.Running {
		m.progress.Total = total
		m.progress.CurrentNode = "准备测速..."
	}
}
