package config

import (
	"reflect"
	"testing"
)

func TestExpressLocationsNormalizeAndLegacyCompatibility(t *testing.T) {
	for _, tc := range []struct {
		settings ExpressSettings
		want     []string
	}{
		{ExpressSettings{}, []string{"global"}},
		{ExpressSettings{Location: " US "}, []string{"us"}},
		{ExpressSettings{Location: "global, US; europe-west1\nglobal"}, []string{"global", "us", "europe-west1"}},
		{ExpressSettings{Location: "old", Locations: []string{" US ", "global", "us", "europe-west1"}}, []string{"us", "global", "europe-west1"}},
	} {
		normalized := NormalizeExpressSettings(tc.settings)
		if !reflect.DeepEqual(normalized.Locations, tc.want) || normalized.Location != tc.want[0] {
			t.Fatalf("got location=%s list=%v, want %v", normalized.Location, normalized.Locations, tc.want)
		}
		normalized.Locations[0] = "changed"
		if !reflect.DeepEqual(tc.settings.LocationList(), tc.want) {
			t.Fatal("normalized settings aliased the input list")
		}
	}
	for _, invalid := range []string{"https://example.test", "global/other", "us?key=secret", "us_central1"} {
		if _, err := ParseExpressLocations([]string{invalid}); err == nil {
			t.Fatalf("accepted invalid region %q", invalid)
		}
	}
}
