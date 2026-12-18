package config

const DefaultBatchTestConcurrency = 16

// BatchTestSettings 保存单次批量测速的并发数与超时配置。
type BatchTestSettings struct {
	Concurrency           int
	ConnectTimeoutSeconds int
	TimeoutSeconds        int
}

func (c AppConfig) BatchTestSettings() BatchTestSettings {
	s := BatchTestSettings{c.BatchTestConcurrency, c.BatchTestConnectTimeoutSeconds, c.BatchTestTimeoutSeconds}
	if s.Concurrency <= 0 {
		s.Concurrency = DefaultBatchTestConcurrency
	}
	if s.ConnectTimeoutSeconds <= 0 {
		s.ConnectTimeoutSeconds = 5
	}
	if s.TimeoutSeconds <= 0 {
		s.TimeoutSeconds = 15
	}
	return s
}

func (a configAccessor) BatchTestSettings() BatchTestSettings { return a.load().BatchTestSettings() }
