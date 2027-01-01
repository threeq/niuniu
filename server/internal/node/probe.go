package node

import (
	"context"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

var cliCandidates = []string{"claude", "codex", "qwen", "qwen-code"}

var toolchainCandidates = []string{
	"git", "go", "node", "pnpm", "npm", "python3", "docker", "gh", "make", "cargo", "curl",
}

// ProbeCapabilities collects OS/arch, installed CLIs, toolchains and GPUs.
// Every sub-probe is best-effort and bounded by a short timeout: failures are
// ignored and never block node startup.
func ProbeCapabilities(version string) Capabilities {
	caps := Capabilities{
		OS:         runtime.GOOS,
		Arch:       runtime.GOARCH,
		Version:    version,
		CLIs:       []CLIInfo{},
		Toolchains: []string{},
		GPUs:       []GPUInfo{},
		ProbedAt:   time.Now().UTC(),
	}
	for _, name := range cliCandidates {
		path, err := exec.LookPath(name)
		if err != nil {
			caps.CLIs = append(caps.CLIs, CLIInfo{Name: name, Available: false})
			continue
		}
		info := CLIInfo{Name: name, Available: true, Path: path}
		info.Version = probeVersion(path)
		caps.CLIs = append(caps.CLIs, info)
	}
	for _, name := range toolchainCandidates {
		if _, err := exec.LookPath(name); err == nil {
			caps.Toolchains = append(caps.Toolchains, name)
		}
	}
	caps.GPUs = probeGPUs()
	return caps
}

func probeVersion(path string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 800*time.Millisecond)
	defer cancel()
	out, err := exec.CommandContext(ctx, path, "--version").Output()
	if err != nil {
		return ""
	}
	line := strings.TrimSpace(string(out))
	if idx := strings.IndexByte(line, '\n'); idx >= 0 {
		line = strings.TrimSpace(line[:idx])
	}
	if len(line) > 120 {
		line = line[:120]
	}
	return line
}

func probeGPUs() []GPUInfo {
	gpus := []GPUInfo{}
	// NVIDIA (linux/windows): nvidia-smi --query-gpu=name,memory.total --format=csv,noheader,nounits
	if path, err := exec.LookPath("nvidia-smi"); err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
		out, err := exec.CommandContext(ctx, path, "--query-gpu=name,memory.total", "--format=csv,noheader,nounits").Output()
		cancel()
		if err == nil {
			for _, line := range strings.Split(string(out), "\n") {
				line = strings.TrimSpace(line)
				if line == "" {
					continue
				}
				parts := strings.SplitN(line, ",", 2)
				gpu := GPUInfo{Vendor: "nvidia", Name: strings.TrimSpace(parts[0])}
				if len(parts) == 2 {
					gpu.MemoryMB = parseInt(strings.TrimSpace(parts[1]))
				}
				gpus = append(gpus, gpu)
			}
			if len(gpus) > 0 {
				return gpus
			}
		}
	}
	if runtime.GOOS == "darwin" {
		if path, err := exec.LookPath("system_profiler"); err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			out, err := exec.CommandContext(ctx, path, "SPDisplaysDataType").Output()
			cancel()
			if err == nil {
				var current *GPUInfo
				for _, raw := range strings.Split(string(out), "\n") {
					line := strings.TrimSpace(raw)
					if strings.HasPrefix(line, "Chipset Model:") {
						name := strings.TrimSpace(strings.TrimPrefix(line, "Chipset Model:"))
						gpus = append(gpus, GPUInfo{Vendor: "apple", Name: name})
						current = &gpus[len(gpus)-1]
						continue
					}
					if current != nil && strings.HasPrefix(line, "VRAM (Dynamic, Max):") {
						current.MemoryMB = parseMemoryMB(strings.TrimSpace(strings.TrimPrefix(line, "VRAM (Dynamic, Max):")))
					}
					if current != nil && line == "" {
						current = nil
					}
				}
			}
		}
	}
	return gpus
}

func parseInt(s string) int {
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			break
		}
		n = n*10 + int(r-'0')
	}
	return n
}

func parseMemoryMB(s string) int {
	upper := strings.ToUpper(s)
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return 0
	}
	n := parseInt(fields[0])
	switch {
	case strings.Contains(upper, "GB"):
		return n * 1024
	case strings.Contains(upper, "MB"):
		return n
	default:
		return 0
	}
}
