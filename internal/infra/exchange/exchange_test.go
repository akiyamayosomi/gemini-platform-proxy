package exchange

import (
	"math"
	"strings"
	"testing"
)

func TestParseECBCrossRate(t *testing.T) {
	xml := `<gesmes:Envelope xmlns:gesmes="http://www.gesmes.org/xml/2002-08-01" xmlns="http://www.ecb.int/vocabulary/2002-08-01/eurofxref"><Cube><Cube time="2026-10-30"><Cube currency="USD" rate="1.2"/><Cube currency="CNY" rate="8.4"/></Cube></Cube></gesmes:Envelope>`
	rate, date, err := Parse(strings.NewReader(xml))
	if err != nil || math.Abs(rate-7) > 1e-12 || date != "2026-10-30" {
		t.Fatal(rate, date, err)
	}
	for _, bad := range []string{"oops", strings.Replace(xml, `currency="CNY"`, `currency="JPY"`, 1), strings.Replace(xml, `rate="1.2"`, `rate="0"`, 1), strings.Replace(xml, `rate="8.4"`, `rate="NaN"`, 1), strings.Replace(xml, `2026-10-30`, `invalid`, 1), xml[:len(xml)-10]} {
		if _, _, err := Parse(strings.NewReader(bad)); err == nil {
			t.Fatal("accepted invalid rate response", bad)
		}
	}
}
