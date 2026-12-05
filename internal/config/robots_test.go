package config

import (
	"strings"
	"testing"
)

func TestValidateRobots(t *testing.T) {
	valid := RobotsConfig{Enabled: true, DefaultTTLDays: 90, MaxTTLDays: 365, MaxPerNamespace: 20}
	for _, tc := range []struct {
		name   string
		change func(*Config)
		want   string
	}{
		{name: "valid"},
		{name: "disabled skips checks", change: func(c *Config) { c.Authorization.Robots = RobotsConfig{} }},
		{name: "default above max", change: func(c *Config) { c.Authorization.Robots.DefaultTTLDays = 400 }, want: "must not exceed maxTTLDays"},
		{name: "zero default", change: func(c *Config) { c.Authorization.Robots.DefaultTTLDays = 0 }, want: "at least 1"},
		{name: "zero max", change: func(c *Config) { c.Authorization.Robots.MaxTTLDays = 0 }, want: "at least 1"},
		{name: "max above cap", change: func(c *Config) { c.Authorization.Robots.MaxTTLDays = MaxRobotTTLDays + 1 }, want: "must not exceed 3650"},
		{name: "max at cap", change: func(c *Config) { c.Authorization.Robots.MaxTTLDays = MaxRobotTTLDays }},
		{name: "zero per namespace", change: func(c *Config) { c.Authorization.Robots.MaxPerNamespace = 0 }, want: "maxPerNamespace"},
		{name: "kubernetes mode", change: func(c *Config) { c.Authorization.Mode = AuthorizationModeKubernetes }, want: "requires authorization.mode backend-policy"},
		{name: "default mode", change: func(c *Config) { c.Authorization.Mode = "" }, want: "requires authorization.mode backend-policy"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &Config{
				Authorization: AuthorizationConfig{Mode: AuthorizationModeBackendPolicy, RestrictedBindingNamePrefixes: []string{}, Robots: valid},
				Auth:          AuthConfig{Mode: AuthModeLDAP},
				Clusters:      []ClusterConfig{{Authorization: ClusterAuthorizationConfig{PolicyNamespace: "policies"}}},
			}
			if tc.change != nil {
				tc.change(cfg)
			}
			errs := validateAuthorization(cfg)
			if tc.want == "" {
				if len(errs) != 0 {
					t.Fatalf("unexpected errors: %v", errs)
				}
				return
			}
			if len(errs) == 0 || !strings.Contains(errs[0].Error(), tc.want) {
				t.Fatalf("errors = %v, want %q", errs, tc.want)
			}
		})
	}
}

func TestLoadRobotsDefaultsAndEnvironment(t *testing.T) {
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Authorization.Robots; got != (RobotsConfig{DefaultTTLDays: 90, MaxTTLDays: 365, MaxPerNamespace: 20}) {
		t.Fatalf("defaults = %+v", got)
	}
	t.Setenv("CAPP_AUTHORIZATION_ROBOTS_ENABLED", "true")
	t.Setenv("CAPP_AUTHORIZATION_ROBOTS_MAXTTLDAYS", "30")
	t.Setenv("CAPP_AUTHORIZATION_ROBOTS_DEFAULTTTLDAYS", "7")
	t.Setenv("CAPP_AUTHORIZATION_ROBOTS_MAXPERNAMESPACE", "3")
	cfg, err = Load("")
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Authorization.Robots; got != (RobotsConfig{Enabled: true, DefaultTTLDays: 7, MaxTTLDays: 30, MaxPerNamespace: 3}) {
		t.Fatalf("environment = %+v", got)
	}
}
