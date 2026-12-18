package config

type ExchangeSettings struct {
	USDToCNY   *float64 `json:"usd_to_cny"`
	AutoUpdate bool     `json:"exchange_rate_auto_update"`
	Date       string   `json:"exchange_rate_date"`
	UpdatedAt  int64    `json:"exchange_rate_updated_at"`
	Source     string   `json:"exchange_rate_source"`
}

func Exchange(c ConfigProvider) ExchangeSettings {
	if p, ok := c.(interface{ ExchangeSettings() ExchangeSettings }); ok {
		return p.ExchangeSettings()
	}
	return ExchangeSettings{}
}
func exchangeSettings(c *AppConfig) ExchangeSettings {
	return ExchangeSettings{c.USDToCNY, c.ExchangeRateAutoUpdate, c.ExchangeRateDate, c.ExchangeRateUpdatedAt, c.ExchangeRateSource}
}
func (a configAccessor) ExchangeSettings() ExchangeSettings {
	return exchangeSettings(a.load())
}
