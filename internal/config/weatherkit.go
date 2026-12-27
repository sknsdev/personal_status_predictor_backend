package config

import (
	"fmt"
	"strings"
	"time"
)

type WeatherKit struct {
	TeamID       string
	ServiceID    string
	KeyID        string
	KeyFile      string
	CountryCode  string
	MonthlyLimit int
	TTL          time.Duration
}

func (c WeatherKit) Enabled() bool {
	return c.TeamID != "" || c.ServiceID != "" || c.KeyID != "" || c.KeyFile != ""
}

func (c WeatherKit) Validate() error {
	if !c.Enabled() {
		return nil
	}
	if c.TeamID == "" || c.ServiceID == "" || c.KeyID == "" || c.KeyFile == "" {
		return fmt.Errorf("WeatherKit requires PSP_WEATHERKIT_TEAM_ID, SERVICE_ID, KEY_ID and KEY_FILE")
	}
	if c.MonthlyLimit < 1 || c.MonthlyLimit > 500000 || c.TTL <= 0 {
		return fmt.Errorf("WeatherKit requires monthly limit 1–500000 and a positive cache TTL")
	}
	cc := strings.ToUpper(c.CountryCode)
	if cc != "" && (len(cc) != 2 || cc[0] < 'A' || cc[0] > 'Z' || cc[1] < 'A' || cc[1] > 'Z') {
		return fmt.Errorf("PSP_WEATHERKIT_COUNTRY_CODE must be an ISO 3166-1 alpha-2 code")
	}
	return nil
}
