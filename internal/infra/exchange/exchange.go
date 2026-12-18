package exchange

import (
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

const Endpoint = "https://www.ecb.europa.eu/stats/eurofxref/eurofxref-daily.xml"

var refreshMu sync.Mutex

func Parse(r io.Reader) (float64, string, error) {
	decoder := xml.NewDecoder(io.LimitReader(r, 1<<20))
	var usd, cny float64
	var date string
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return 0, "", err
		}
		if node, ok := token.(xml.StartElement); ok && node.Name.Local == "Cube" {
			currency, value := "", ""
			for _, attr := range node.Attr {
				switch attr.Name.Local {
				case "time":
					date = attr.Value
				case "currency":
					currency = attr.Value
				case "rate":
					value = attr.Value
				}
			}
			if currency == "USD" || currency == "CNY" {
				rate, err := strconv.ParseFloat(value, 64)
				if err != nil || rate <= 0 || math.IsInf(rate, 0) || math.IsNaN(rate) {
					return 0, "", fmt.Errorf("invalid ECB rate")
				}
				if currency == "USD" {
					usd = rate
				} else {
					cny = rate
				}
			}
		}
	}
	if _, err := time.Parse("2006-01-02", date); err != nil || usd <= 0 || cny <= 0 {
		return 0, "", fmt.Errorf("ECB response missing USD/CNY or rate date")
	}
	result := cny / usd
	if result <= 0 || math.IsInf(result, 0) || math.IsNaN(result) {
		return 0, "", fmt.Errorf("invalid USD/CNY conversion")
	}
	return result, date, nil
}

func Refresh(ctx context.Context) (config.ExchangeSettings, error) {
	if !refreshMu.TryLock() {
		return config.ExchangeSettings{}, fmt.Errorf("汇率正在更新，请稍后重试")
	}
	defer refreshMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, Endpoint, nil)
	if err != nil {
		return config.ExchangeSettings{}, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return config.ExchangeSettings{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return config.ExchangeSettings{}, fmt.Errorf("ECB returned HTTP %d", resp.StatusCode)
	}
	rate, date, err := Parse(resp.Body)
	if err != nil {
		return config.ExchangeSettings{}, err
	}
	now := time.Now().Unix()
	if err := config.WriteSettings(map[string]any{"usd_to_cny": rate, "exchange_rate_date": date, "exchange_rate_updated_at": now, "exchange_rate_source": "ECB"}); err != nil {
		return config.ExchangeSettings{}, err
	}
	return config.Exchange(config.GetProvider()), nil
}

// Start 启动后台汇率自动更新协程：开启时每 6 小时刷新一次，失败后退避 30 分钟重试。
func Start(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		var lastAttempt time.Time
		check := func() {
			cfg := config.Load()
			if !cfg.ExchangeRateAutoUpdate || time.Since(lastAttempt) < 30*time.Minute {
				return
			}
			if cfg.USDToCNY != nil && time.Since(time.Unix(cfg.ExchangeRateUpdatedAt, 0)) < 6*time.Hour {
				return
			}
			lastAttempt = time.Now()
			if _, err := Refresh(ctx); err != nil && ctx.Err() == nil {
				log.Printf("[ExchangeRate] 自动更新汇率失败，保留当前汇率: %v", err)
			}
		}
		check()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				check()
			}
		}
	}()
}
