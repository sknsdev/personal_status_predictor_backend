package source

import (
	_ "embed"
	"strings"
)

// The public-domain IANA tzdb 2026f zone.tab associates each listed zone
// with a single country, including country-specific links.
//
//go:embed weatherkit_zone.tab
var weatherKitZoneTable string

var weatherKitCountries = func() map[string]string {
	countries := make(map[string]string)
	for line := range strings.SplitSeq(weatherKitZoneTable, "\n") {
		if line == "" || line[0] == '#' {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) >= 3 {
			countries[fields[2]] = fields[0]
		}
	}
	return countries
}()
