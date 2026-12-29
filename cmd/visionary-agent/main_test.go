package main

import (
	"strings"
	"testing"
)

func TestEnvironmentRequired(t *testing.T) {
	t.Setenv("VISIONARY_URL", "https://visionary.example.com")
	t.Setenv("VISIONARY_KEY", "k1")
	t.Setenv("VISIONARY_AGENT_LOCATION", "")
	for _, bad := range []string{"", "not valid", "-stage"} {
		t.Setenv("VISIONARY_ENVIRONMENT", bad)
		_, err := loadConfig(nil)
		if err == nil || !strings.Contains(err.Error(), "VISIONARY_ENVIRONMENT") || !strings.Contains(err.Error(), "--environment") {
			t.Fatalf("%q: %v", bad, err)
		}
	}
	t.Setenv("VISIONARY_ENVIRONMENT", " Production ")
	if c, err := loadConfig(nil); err != nil || c.environment != "production" {
		t.Fatalf("from the variable: %q %v", c.environment, err)
	}
	if c, err := loadConfig([]string{"-environment", "stage"}); err != nil || c.environment != "stage" {
		t.Fatalf("the flag wins: %q %v", c.environment, err)
	}
	// a location runs uptime checks only and reports no host
	t.Setenv("VISIONARY_ENVIRONMENT", "")
	if _, err := loadConfig([]string{"-location", "eu-west"}); err != nil {
		t.Fatal(err)
	}
}
