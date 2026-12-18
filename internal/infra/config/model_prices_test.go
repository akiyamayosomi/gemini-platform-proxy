package config

import (
	"encoding/json"
	"testing"
)

func TestModelPricesValidationAndUnknownVersusFree(t *testing.T) {
	var value any
	_ = json.Unmarshal([]byte(`[{"model":" model ","input_per_million":0,"output_per_million":2.5,"cached_input_per_million":null}]`), &value)
	prices, err := ParseModelPrices(value)
	if err != nil || len(prices) != 1 || prices[0].Model != "model" || prices[0].InputPerMillion == nil || *prices[0].InputPerMillion != 0 || prices[0].CachedInputPerMillion != nil {
		t.Fatal(prices, err)
	}
	for _, raw := range []string{`{}`, `[{"model":""}]`, `[{"model":"m"},{"model":"m"}]`, `[{"model":"m","input_per_million":-1}]`, `[{"model":"m","output_per_million":"bad"}]`, `[{"model":"m","currency":"CNY"}]`} {
		_ = json.Unmarshal([]byte(raw), &value)
		if _, err := ParseModelPrices(value); err == nil {
			t.Fatal("accepted invalid price", raw)
		}
	}
}
