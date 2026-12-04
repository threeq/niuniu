package adapter

// DshAdapter is the marker adapter for DeepSeek Harness (DSH) workspaces. dsh
// does not use the parse-the-stdout model the other adapters serve: the
// agentproxy session layer routes TypeDSH workspaces to the bidirectional
// agentbackend.dsh.Backend (ACP over `dsh --profile acp`) before the standard
// ProcessMode dispatch. This adapter exists so adapter.For("dsh") and
// cli_type==="dsh" stay symmetric with the other engines and the marker Type is
// visible to the session layer.
type DshAdapter struct{}

// Type returns TypeDSH.
func (DshAdapter) Type() Type { return TypeDSH }

// ProcessMode is declared long-running for symmetry; the Send bridge intercepts
// TypeDSH before this is consulted.
func (DshAdapter) ProcessMode() ProcessMode { return ProcessLongRunning }

// DisplayName returns the CLI base name, defaulting to "dsh".
func (DshAdapter) DisplayName(command string) string {
	return cliBaseName(command, "dsh")
}

// ParseLine is unused for dsh (ACP frame handling lives in agentbackend.dsh).
func (DshAdapter) ParseLine(string) ([]ParsedEvent, error) {
	return nil, nil
}

// BuildSpawn returns the dsh ACP invocation. niuniu injects the trimmed env,
// provider keys and model selection via the backend's Options, not here.
func (DshAdapter) BuildSpawn(opts SpawnOptions) (string, []string) {
	command := opts.Command
	if command == "" {
		command = "dsh"
	}
	args := append([]string{"--profile", "acp"}, opts.ExtraArgs...)
	return command, args
}

// InjectEnv passes the base env through; dsh's env surface (DSH_HOME, provider
// keys) is handled by agentbackend.dsh.
func (DshAdapter) InjectEnv(base []string, _ EnvOptions) []string {
	return base
}

// PermissionArgs returns nil: dsh's permission surface is the ACP
// session/request_permission sub-protocol, not CLI flags.
func (DshAdapter) PermissionArgs(PermissionOptions) []string {
	return nil
}
