package config

import (
	"strings"
	"testing"

	"github.com/spf13/viper"
)

// TestDshCliDefaults guards the shipped DeepSeek Harness engine defaults:
// `dsh --profile acp`. Load wires these through applyAgentCLIDefaults, so a
// viper holding only those defaults must unmarshal to the exact command/args.
func TestDshCliDefaults(t *testing.T) {
	v := viper.New()
	applyAgentCLIDefaults(v)

	var cfg Config
	if err := v.Unmarshal(&cfg); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if cfg.Agent.DshCli.Command != "dsh" {
		t.Fatalf("command = %q, want dsh", cfg.Agent.DshCli.Command)
	}
	if got := strings.Join(cfg.Agent.DshCli.Args, " "); got != "--profile acp" {
		t.Fatalf("args = %q, want %q", got, "--profile acp")
	}
}

// TestDshCliDefaults_Override proves a user override loaded from config lands
// on the same mapstructure keys the defaults use (agent.dsh_cli.*).
func TestDshCliDefaults_Override(t *testing.T) {
	v := viper.New()
	applyAgentCLIDefaults(v)
	v.Set("agent.dsh_cli.command", "/opt/dsh/bin/dsh")
	v.Set("agent.dsh_cli.args", []string{"--profile", "acp", "--verbose"})

	var cfg Config
	if err := v.Unmarshal(&cfg); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if cfg.Agent.DshCli.Command != "/opt/dsh/bin/dsh" {
		t.Fatalf("command = %q, want override", cfg.Agent.DshCli.Command)
	}
	if got := strings.Join(cfg.Agent.DshCli.Args, " "); got != "--profile acp --verbose" {
		t.Fatalf("args = %q, want override", got)
	}
}
